// Package strategybuild builds a strategy kept in a Git repository, at the start of each
// run: it resolves the latest commit of the branch, or takes the pinned one, reads the
// descriptor of the kind of the strategy from that commit, and builds the image in a
// temporary pod of the cluster of the run, which pushes it to the managed registry, unless
// an earlier run already built the same commit. KubePhos fetches the code itself, so the
// access token of a private repository never reaches the cluster. A commit whose descriptor
// asks for permissions not approved in the Catalog stops the run. The registry keeps the
// latest images of each repository. The build itself is in internal/sourcebuild.
package strategybuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/gitsource"
	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/internal/sourcebuild"
	"kubephos.dev/kubephos/internal/strategysource"
	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

// pluginID dates from when only autoscalers were built: saved runs refer to it.
const pluginID = "io.kubephos.build.autoscaler"

// kinds are the strategies that can be built from a repository. Schedulers are ready but
// not offered: see internal/schedulersource/README.md.
var kinds = []strategysource.Kind{autoscalersource.Kind}

type Plugin struct {
	Builder builder
}

type Invocation struct {
	Input   json.RawMessage            `json:"input"`
	Secrets map[string]json.RawMessage `json:"secrets"`
}

// Spec is the source of a Catalog strategy and the registry project to publish into.
type Spec struct {
	// Kind is the kind of the strategy; runs saved before it existed build autoscalers.
	Kind                            string   `json:"kind,omitempty"`
	ClusterConnectionRef            string   `json:"clusterConnectionRef"`
	RegistryEndpointRef             string   `json:"registryEndpointRef"`
	RegistryCredentialRef           string   `json:"registryCredentialRef"`
	RegistryManagementCredentialRef string   `json:"registryManagementCredentialRef"`
	RepositoryURL                   string   `json:"repositoryURL"`
	Branch                          string   `json:"branch"`
	Commit                          string   `json:"commit,omitempty"`
	TokenRef                        string   `json:"tokenRef,omitempty"`
	Permissions                     []string `json:"permissions"`
}

type result struct {
	Image strategysource.Artifact `json:"image"`
}

// builder is the cluster and registry side of a build, replaced in tests.
type builder interface {
	Ready(context.Context, domain.PlanStep) error
	Find(context.Context, domain.PlanStep, string, string) (ocibuild.Image, bool, error)
	Publish(context.Context, domain.PlanStep, string, ocibuild.Source, string, string, plugins.Logger) (ocibuild.Image, error)
	Verify(context.Context, domain.PlanStep, ocibuild.Image) error
	Retain(context.Context, domain.PlanStep, string) error
	Repository(gitsource.Repository) sourcebuild.Repository
}

func (Plugin) Manifest() plugins.Manifest {
	return plugins.Manifest{
		ID: pluginID, Name: "Strategy build from Git", Version: "0.2.0",
		Description:     "Builds the latest commit of a strategy repository, or a pinned one, as described by its descriptor, in a temporary pod of the cluster, and publishes it to the managed registry.",
		Schema:          json.RawMessage(`{"type":"object","additionalProperties":false,"required":["clusterConnectionRef","registryEndpointRef","registryCredentialRef","registryManagementCredentialRef","repositoryURL","branch","permissions"],"properties":{"kind":{"type":"string","title":"Strategy","enum":["autoscaler"],"default":"autoscaler"},"clusterConnectionRef":{"type":"string","title":"Build cluster","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"ClusterConnection","x-kubephos-artifact-version":"v1alpha1"},"registryEndpointRef":{"type":"string","title":"Target registry","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"RegistryEndpoint","x-kubephos-artifact-version":"v1alpha1"},"registryCredentialRef":{"type":"string","title":"Push credential","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"RegistryCredential","x-kubephos-artifact-version":"v1alpha1"},"registryManagementCredentialRef":{"type":"string","title":"Registry management credential","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"RegistryCredential","x-kubephos-artifact-version":"v1alpha1"},"repositoryURL":{"type":"string","title":"Git repository","pattern":"^https://[^[:space:]]+$","maxLength":2048},"branch":{"type":"string","title":"Branch","minLength":1,"maxLength":200},"commit":{"type":"string","title":"Pinned commit","pattern":"^[0-9a-f]{40}$"},"tokenRef":{"type":"string","title":"Access token","format":"kubephos-secret-ref","x-kubephos-secret-kind":"git-access-token"},"permissions":{"type":"array","title":"Approved permissions","maxItems":4,"items":{"type":"string","enum":["manage-hpas","read-metrics","resize-pods","scale-workloads"]}}}}`),
		ArtifactInputs:  []domain.ArtifactContract{{Type: "ClusterConnection", Version: "v1alpha1"}, {Type: "RegistryEndpoint", Version: "v1alpha1"}, {Type: "RegistryCredential", Version: "v1alpha1"}},
		ArtifactOutputs: artifactOutputs(),
		Capabilities:    []string{"strategy.source.build"},
		Permissions:     []string{"network.git.read", "registry.push", "registry.manage", "cluster.admin", "secrets.read:" + sourcebuild.TokenKind},
	}
}

func artifactOutputs() []domain.ArtifactContract {
	contracts := make([]domain.ArtifactContract, 0, len(kinds))
	for _, kind := range kinds {
		contracts = append(contracts, domain.ArtifactContract{Type: kind.ArtifactType, Version: strategysource.ArtifactVersion})
	}
	return contracts
}

func (Plugin) Validate(ctx context.Context, invocation Invocation) domain.ValidationReport {
	report := domain.ValidationReport{Valid: true, Issues: []domain.ValidationIssue{}, CheckedAt: time.Now().UTC()}
	if err := ctx.Err(); err != nil {
		return invalid(report, "$", err.Error())
	}
	var spec Spec
	if json.Unmarshal(invocation.Input, &spec) != nil {
		return invalid(report, "$", "Configuration must be valid JSON.")
	}
	if err := spec.validate(); err != nil {
		return invalid(report, "$", err.Error())
	}
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "info", Message: "The commit is resolved and its descriptor read when the run reaches this step."})
	return report
}

func (Plugin) Plan(ctx context.Context, raw json.RawMessage) (domain.Plan, error) {
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	var spec Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return domain.Plan{}, err
	}
	if err := spec.validate(); err != nil {
		return domain.Plan{}, err
	}
	kind, _ := spec.kind()
	input, _ := json.Marshal(spec)
	inputs := []domain.ArtifactInput{{Name: "cluster-connection", Type: "ClusterConnection", Version: "v1alpha1", ArtifactID: spec.ClusterConnectionRef}}
	inputs = append(inputs, ocibuild.TargetInputs(spec.RegistryEndpointRef, spec.RegistryCredentialRef)...)
	inputs = append(inputs, domain.ArtifactInput{Name: "registry-management-credential", Type: "RegistryCredential", Version: "v1alpha1", ArtifactID: spec.RegistryManagementCredentialRef})
	return domain.Plan{PluginID: pluginID, Steps: []domain.PlanStep{{
		ID: "build-" + kind.Name, Name: "Build the " + kind.Name + " from its repository", Input: input,
		ArtifactInputs: inputs,
		Outputs:        []domain.ArtifactOutput{{Name: kind.ArtifactName, Type: kind.ArtifactType, Version: strategysource.ArtifactVersion, MediaType: "application/json", Source: "/image"}},
	}}}, nil
}

func (plugin Plugin) Precheck(ctx context.Context, step domain.PlanStep, secrets map[string]json.RawMessage, log plugins.Logger) (domain.HealthReport, error) {
	spec, repository, err := plugin.resolve(step, secrets)
	if err != nil {
		return unhealthy(err.Error(), "source", "invalid"), nil
	}
	kind, _ := spec.kind()
	if err := plugin.builder().Ready(ctx, step); err != nil {
		return unhealthy("The cluster or the managed registry is not ready: "+err.Error(), "registry", "blocked"), nil
	}
	if spec.Commit == "" {
		if _, err := repository.Resolve(ctx, spec.Branch); err != nil {
			return unhealthy(err.Error(), "source", "unavailable"), nil
		}
	}
	_ = log("info", "The repository, the cluster and the managed registry are reachable")
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The " + kind.Name + " can be built", Checks: map[string]string{"source": spec.RepositoryURL, "builder": "cluster"}}, nil
}

func (plugin Plugin) Execute(ctx context.Context, step domain.PlanStep, secrets map[string]json.RawMessage, log plugins.Logger) (json.RawMessage, error) {
	spec, repository, err := plugin.resolve(step, secrets)
	if err != nil {
		return nil, err
	}
	kind, _ := spec.kind()
	commit := spec.Commit
	if commit == "" {
		if commit, err = repository.Resolve(ctx, spec.Branch); err != nil {
			return nil, err
		}
		_ = log("info", fmt.Sprintf("Branch %s is at commit %s", spec.Branch, commit[:12]))
	} else {
		_ = log("info", "Using the pinned commit "+commit[:12])
	}
	directory, err := os.MkdirTemp("", "kubephos-strategy-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(directory)
	if err := repository.Checkout(ctx, commit, directory); err != nil {
		return nil, err
	}
	strategy, err := kind.Read(directory)
	if err != nil {
		return nil, err
	}
	if missing := strategysource.MissingPermissions(strategy.Permissions, spec.Permissions); len(missing) > 0 {
		return nil, fmt.Errorf("commit %s asks for permissions not approved in the Catalog: %s. The person who connected the repository approves them by saving its Catalog entry again", commit[:12], strings.Join(missing, ", "))
	}
	name, tag := sourcebuild.ImageName(kind.Folder, spec.RepositoryURL), "git-"+commit[:12]
	image, found, err := plugin.builder().Find(ctx, step, name, tag)
	if err != nil {
		return nil, err
	}
	if found {
		_ = log("info", "Reusing the image built earlier from commit "+commit[:12]+": "+image.Reference)
	} else {
		image, err = plugin.builder().Publish(ctx, step, directory, ocibuild.Source{ContextPath: strategy.Build.Context, Dockerfile: strategy.Build.Dockerfile, Commit: commit}, name, tag, log)
		if err != nil {
			return nil, err
		}
	}
	// A registry that cannot be cleaned up still serves the image: the run goes on.
	if err := plugin.builder().Retain(ctx, step, kind.Folder); err != nil {
		_ = log("warning", "Older images of the repository are not removed from the registry: "+err.Error())
	} else {
		_ = log("info", fmt.Sprintf("The registry keeps the latest %d images of the repository and frees the space of older ones and of interrupted builds every Sunday", sourcebuild.KeptImages))
	}
	artifact := strategysource.NewArtifact(kind, strategy, image.Reference, strategysource.Source{RepositoryURL: spec.RepositoryURL, Branch: spec.Branch, Commit: commit}, found)
	return json.Marshal(result{Image: artifact})
}

func (plugin Plugin) Verify(ctx context.Context, step domain.PlanStep, raw json.RawMessage, log plugins.Logger) (domain.HealthReport, error) {
	var spec Spec
	var value result
	if json.Unmarshal(step.Input, &spec) != nil || json.Unmarshal(raw, &value) != nil {
		return domain.HealthReport{}, errors.New("build step or result is invalid")
	}
	kind, ok := spec.kind()
	if !ok {
		return domain.HealthReport{}, errors.New("build step or result is invalid")
	}
	image := value.Image
	if err := image.Validate(kind); err != nil {
		return unhealthy(err.Error(), "artifact", "invalid"), nil
	}
	if image.Spec.Source.RepositoryURL != spec.RepositoryURL || spec.Commit != "" && image.Spec.Source.Commit != spec.Commit || len(image.MissingPermissions(spec.Permissions)) > 0 {
		return unhealthy("The built image does not match the Catalog source", "artifact", "invalid"), nil
	}
	_, digest, _ := strings.Cut(image.Spec.Image, "@")
	if err := plugin.builder().Verify(ctx, step, ocibuild.Image{Reference: image.Spec.Image, Digest: digest}); err != nil {
		return unhealthy("The built image is unavailable: "+err.Error(), "registry", "unhealthy"), nil
	}
	_ = log("info", "The registry serves the image of commit "+image.Spec.Source.Commit[:12])
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The " + kind.Name + " image is ready", Checks: map[string]string{"commit": image.Spec.Source.Commit, "image": image.Spec.Image}}, nil
}

// Cleanup keeps the image: the next run of the same commit reuses it.
func (Plugin) Cleanup(context.Context, domain.PlanStep, json.RawMessage, plugins.Logger) error {
	return nil
}

// kind returns the kind of the strategy, when it can be built from a repository.
func (spec Spec) kind() (strategysource.Kind, bool) {
	name := spec.Kind
	if name == "" {
		name = autoscalersource.Kind.Name
	}
	index := slices.IndexFunc(kinds, func(kind strategysource.Kind) bool { return kind.Name == name })
	if index < 0 {
		return strategysource.Kind{}, false
	}
	return kinds[index], true
}

func (spec Spec) validate() error {
	kind, ok := spec.kind()
	if !ok {
		return fmt.Errorf("a %s cannot be built from a repository", spec.Kind)
	}
	if !strings.HasPrefix(spec.ClusterConnectionRef, "art_") {
		return errors.New("select the cluster that builds the image")
	}
	if !strings.HasPrefix(spec.RegistryEndpointRef, "art_") || !strings.HasPrefix(spec.RegistryCredentialRef, "art_") || spec.RegistryEndpointRef == spec.RegistryCredentialRef {
		return errors.New("select the managed registry and its push credential")
	}
	if !strings.HasPrefix(spec.RegistryManagementCredentialRef, "art_") || spec.RegistryManagementCredentialRef == spec.RegistryCredentialRef || spec.RegistryManagementCredentialRef == spec.RegistryEndpointRef {
		return errors.New("select the management credential of the managed registry")
	}
	if err := gitsource.ValidateURL(spec.RepositoryURL); err != nil {
		return err
	}
	if err := gitsource.ValidateBranch(spec.Branch); err != nil {
		return err
	}
	if spec.Commit != "" && !gitsource.ValidCommit(spec.Commit) {
		return errors.New("the pinned commit must be a full lowercase 40-character SHA")
	}
	if spec.TokenRef != "" && !strings.HasPrefix(spec.TokenRef, "cred_") {
		return errors.New("the access token reference is invalid")
	}
	for _, permission := range spec.Permissions {
		if !slices.Contains(kind.Permissions, permission) {
			return fmt.Errorf("permission %q is unknown", permission)
		}
	}
	return nil
}

// resolve reads the step and opens its repository.
func (plugin Plugin) resolve(step domain.PlanStep, secrets map[string]json.RawMessage) (Spec, sourcebuild.Repository, error) {
	var spec Spec
	if err := json.Unmarshal(step.Input, &spec); err != nil {
		return spec, nil, errors.New("build step input is invalid")
	}
	if err := spec.validate(); err != nil {
		return spec, nil, err
	}
	repository, err := sourcebuild.OpenRepository(spec.RepositoryURL, spec.TokenRef, secrets)
	if err != nil {
		return spec, nil, err
	}
	return spec, plugin.builder().Repository(repository), nil
}

func (plugin Plugin) builder() builder {
	if plugin.Builder != nil {
		return plugin.Builder
	}
	return sourcebuild.Cluster{}
}

func invalid(report domain.ValidationReport, path, message string) domain.ValidationReport {
	report.Valid = false
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "error", Path: path, Message: message})
	return report
}

func unhealthy(summary, check, value string) domain.HealthReport {
	return domain.HealthReport{Status: domain.HealthUnhealthy, Summary: summary, Checks: map[string]string{check: value}}
}
