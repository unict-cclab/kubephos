// Package controller runs a catalogued autoscaler as one controller for the whole
// application: a single pod that watches every selected workload and decides for all of
// them together, horizontally or vertically. The autoscaler is either a published image
// or the image built at the start of the run from a Git repository, whose descriptor
// chooses the permissions it gets among those an autoscaler needs. It runs in the
// application namespace and may reach nothing but the Kubernetes API, the cluster DNS and
// the KubePhos Prometheus. The environment it gets is described in
// docs/autoscaler-controller.md.
package controller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/domain"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"kubephos.dev/kubephos/internal/managedregistry"
	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/internal/strategysource"
)

const (
	pluginID      = "io.kubephos.autoscaler.kubernetes.controller"
	artifactAPI   = "artifacts.kubephos.dev/v1alpha1"
	ownershipKey  = "kubephos.dev/strategy-ownership"
	scalableTrait = "scalable"
)

type Plugin struct {
	Runner commandRunner
}

type Invocation struct {
	Input json.RawMessage `json:"input"`
}

// Settings are what the autoscaler is told besides its targets: how often to decide,
// the replica bounds to keep, if any, and its own parameters, which become environment
// variables. Bounds left out are not passed, for autoscalers with bounds of their own.
type Settings struct {
	IntervalSeconds int    `json:"intervalSeconds"`
	MinReplicas     int    `json:"minReplicas,omitempty"`
	MaxReplicas     int    `json:"maxReplicas,omitempty"`
	Parameters      string `json:"parameters"`
}

type Spec struct {
	ClusterConnectionRef     string `json:"clusterConnectionRef"`
	ApplicationDeploymentRef string `json:"applicationDeploymentRef"`
	TargetBindingRef         string `json:"targetBindingRef"`
	// Image is a published image; BuildRef is instead an image built from a repository.
	Image    string `json:"image,omitempty"`
	BuildRef string `json:"buildRef,omitempty"`
	Settings
}

type stepInput struct {
	Spec
	Name   string `json:"name"`
	Marker string `json:"marker"`
	// Permissions and Source come from the built image, when there is one.
	Permissions []string               `json:"-"`
	Source      *strategysource.Source `json:"-"`
}

type clusterConnection struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Server     string `json:"server"`
		Kubeconfig string `json:"kubeconfig"`
	} `json:"spec"`
}

type applicationDeployment struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		OwnershipMarker string `json:"ownershipMarker"`
	} `json:"metadata"`
	Spec struct {
		ClusterServer string `json:"clusterServer"`
		Namespace     string `json:"namespace"`
	} `json:"spec"`
}

type workloadTarget struct {
	ID         string   `json:"id"`
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Traits     []string `json:"traits"`
}

type targetBinding struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		RequiredTrait string           `json:"requiredTrait"`
		Targets       []workloadTarget `json:"targets"`
	} `json:"spec"`
}

type deploymentArtifact struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"metadata"`
	Spec struct {
		StrategyKind  string                 `json:"strategyKind"`
		Runtime       string                 `json:"runtime"`
		ClusterServer string                 `json:"clusterServer"`
		Namespace     string                 `json:"namespace"`
		Image         string                 `json:"image"`
		Source        *strategysource.Source `json:"source,omitempty"`
		Targets       []string               `json:"targets"`
	} `json:"spec"`
}

type result struct {
	StrategyDeployment deploymentArtifact `json:"strategyDeployment"`
}

type commandRunner interface {
	Run(context.Context, string, []byte, ...string) (string, error)
}

func (Plugin) Manifest() plugins.Manifest {
	return plugins.Manifest{
		ID: pluginID, Name: "Autoscaler controller", Version: "0.1.0",
		Description:     "Runs a catalogued autoscaler, published as an image or built from a Git repository, as one controller for every selected scalable workload, with only the permissions it asks for.",
		Schema:          json.RawMessage(`{"type":"object","additionalProperties":false,"required":["clusterConnectionRef","applicationDeploymentRef","targetBindingRef","intervalSeconds","parameters"],"properties":{"clusterConnectionRef":{"type":"string","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"ClusterConnection","x-kubephos-artifact-version":"v1alpha1"},"applicationDeploymentRef":{"type":"string","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"ApplicationDeployment","x-kubephos-artifact-version":"v1alpha1"},"targetBindingRef":{"type":"string","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"TargetBinding","x-kubephos-artifact-version":"v1alpha1"},"image":{"type":"string","format":"kubephos-strategy-image"},"buildRef":{"type":"string","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"AutoscalerImage","x-kubephos-artifact-version":"v1alpha1"},"intervalSeconds":{"type":"integer","title":"Evaluation interval in seconds","minimum":5,"maximum":3600,"default":15,"x-kubephos-order":3},"minReplicas":{"type":"integer","title":"Minimum replicas","description":"Optional: leave it out for an autoscaler with bounds of its own.","minimum":1,"maximum":1000,"x-kubephos-order":1},"maxReplicas":{"type":"integer","title":"Maximum replicas","description":"Optional: leave it out for an autoscaler with bounds of its own.","minimum":1,"maximum":1000,"x-kubephos-order":2},"parameters":{"type":"string","title":"Autoscaler parameters","description":"JSON object of names and values, each passed to the autoscaler as an environment variable.","x-kubephos-multiline":true,"minLength":2,"maxLength":131072,"default":"{}","x-kubephos-order":4}}}`),
		ArtifactInputs:  []domain.ArtifactContract{{Type: "ClusterConnection", Version: "v1alpha1"}, {Type: "ApplicationDeployment", Version: "v1alpha1"}, {Type: "TargetBinding", Version: "v1alpha1"}, {Type: autoscalersource.Kind.ArtifactType, Version: strategysource.ArtifactVersion}},
		ArtifactOutputs: []domain.ArtifactContract{{Type: "StrategyDeployment", Version: "v1alpha1"}},
		Targeting:       &plugins.Targeting{RequiredTrait: scalableTrait},
		Capabilities:    []string{"autoscaler.kubernetes.install", "autoscaler.kubernetes.preflight", "autoscaler.kubernetes.cleanup", "lifecycle.cleanup"},
		Permissions:     []string{"cluster.admin"},
	}
}

func (Plugin) Validate(ctx context.Context, invocation Invocation) domain.ValidationReport {
	report := domain.ValidationReport{Valid: true, CheckedAt: time.Now().UTC()}
	if err := ctx.Err(); err != nil {
		return invalid(report, "$", err.Error())
	}
	var spec Spec
	if json.Unmarshal(invocation.Input, &spec) != nil {
		return invalid(report, "$", "Configuration must be valid JSON.")
	}
	for path, reference := range map[string]string{"clusterConnectionRef": spec.ClusterConnectionRef, "applicationDeploymentRef": spec.ApplicationDeploymentRef, "targetBindingRef": spec.TargetBindingRef} {
		if !strings.HasPrefix(reference, "art_") {
			return invalid(report, path, "Select a verified artifact.")
		}
	}
	switch {
	case spec.BuildRef != "":
		if spec.Image != "" || !strings.HasPrefix(spec.BuildRef, "art_") {
			return invalid(report, "buildRef", "Run either a published image or the image built from a repository.")
		}
	case !managedregistry.ValidProxyImage(spec.Image):
		return invalid(report, "image", "Select a public image from a registry configured through the managed Harbor proxy.")
	}
	if err := spec.Settings.validateBounds(); err != nil {
		return invalid(report, "minReplicas", err.Error())
	}
	if _, err := parameterVariables(spec.Parameters); err != nil {
		return invalid(report, "parameters", err.Error())
	}
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "info", Message: "Cluster health, target ownership and API admission will be checked before the next step."})
	return report
}

func (plugin Plugin) Plan(ctx context.Context, raw json.RawMessage) (domain.Plan, error) {
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	var spec Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return domain.Plan{}, err
	}
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return domain.Plan{}, err
	}
	marker := hex.EncodeToString(random)
	input, _ := json.Marshal(stepInput{Spec: spec, Name: "kubephos-autoscaler-" + marker[:10], Marker: marker})
	inputs := []domain.ArtifactInput{{Name: "cluster-connection", Type: "ClusterConnection", Version: "v1alpha1", ArtifactID: spec.ClusterConnectionRef}, {Name: "application-deployment", Type: "ApplicationDeployment", Version: "v1alpha1", ArtifactID: spec.ApplicationDeploymentRef}, {Name: "target-binding", Type: "TargetBinding", Version: "v1alpha1", ArtifactID: spec.TargetBindingRef}}
	if spec.BuildRef != "" {
		inputs = append(inputs, domain.ArtifactInput{Name: autoscalersource.Kind.ArtifactName, Type: autoscalersource.Kind.ArtifactType, Version: strategysource.ArtifactVersion, ArtifactID: spec.BuildRef})
	}
	return domain.Plan{PluginID: pluginID, Steps: []domain.PlanStep{{
		ID: "install-autoscaler", Name: "Install and verify the autoscaler controller", Input: input, Mutating: true,
		ArtifactInputs: inputs,
		Outputs:        []domain.ArtifactOutput{{Name: "strategy-deployment", Type: "StrategyDeployment", Version: "v1alpha1", MediaType: "application/json", Source: "/strategyDeployment"}},
	}}}, nil
}

func (plugin Plugin) Precheck(ctx context.Context, step domain.PlanStep, log plugins.Logger) (domain.HealthReport, error) {
	input, cluster, application, binding, err := resolve(step)
	if err != nil || validateArtifacts(cluster, application, binding) != nil {
		return unhealthy("Resolved cluster, application or target artifacts are invalid", "artifacts", "invalid"), nil
	}
	runner := plugin.runner()
	if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "get", "--raw=/readyz"); err != nil {
		return unhealthy("Kubernetes API is not ready: "+err.Error(), "api", "unhealthy"), nil
	}
	if step.Cleanup {
		if err := plugin.verifyOwnership(ctx, cluster, application, input, true); err != nil {
			return unhealthy(err.Error(), "ownership", "conflict"), nil
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Owned autoscaler resources are safe to remove", Checks: map[string]string{"ownership": input.Marker}}, nil
	}
	manifest, err := plugin.manifest(ctx, cluster, input, application, binding)
	if err != nil {
		return unhealthy(err.Error(), "configuration", "invalid"), nil
	}
	if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, manifest, "apply", "--dry-run=server", "-f", "-"); err != nil {
		return unhealthy("Kubernetes rejected the generated resources: "+err.Error(), "admission", "rejected"), nil
	}
	_ = log("info", fmt.Sprintf("Validated the autoscaler controller for %d selected application targets", len(binding.Spec.Targets)))
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Autoscaler controller passed every preflight gate", Checks: map[string]string{"api": "ready", "admission": "accepted", "targets": fmt.Sprint(len(binding.Spec.Targets))}}, nil
}

func (plugin Plugin) Execute(ctx context.Context, step domain.PlanStep, log plugins.Logger) (json.RawMessage, error) {
	input, cluster, application, binding, err := resolve(step)
	if err != nil {
		return nil, err
	}
	manifest, err := plugin.manifest(ctx, cluster, input, application, binding)
	if err != nil {
		return nil, err
	}
	if _, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, manifest, "apply", "-f", "-"); err != nil {
		return nil, err
	}
	if err := plugin.rollout(ctx, cluster, application, input, "5m"); err != nil {
		plugin.logDiagnostics(ctx, cluster, application, input, log)
		return nil, fmt.Errorf("autoscaler controller rollout failed: %w", err)
	}
	_ = log("info", "autoscaler controller is ready")
	value := result{StrategyDeployment: deploymentArtifact{APIVersion: artifactAPI, Kind: "StrategyDeployment"}}
	value.StrategyDeployment.Metadata.Name = input.Name
	value.StrategyDeployment.Metadata.Version = managedregistry.ProxyImageVersion(input.Image)
	if input.Source != nil {
		value.StrategyDeployment.Metadata.Version = input.Source.Commit[:12]
		value.StrategyDeployment.Spec.Source = input.Source
	}
	value.StrategyDeployment.Spec.StrategyKind = "autoscaler"
	value.StrategyDeployment.Spec.Runtime = "controller"
	value.StrategyDeployment.Spec.ClusterServer = cluster.Spec.Server
	value.StrategyDeployment.Spec.Namespace = application.Spec.Namespace
	value.StrategyDeployment.Spec.Image = input.Image
	for _, target := range binding.Spec.Targets {
		value.StrategyDeployment.Spec.Targets = append(value.StrategyDeployment.Spec.Targets, target.ID)
	}
	return json.Marshal(value)
}

func (plugin Plugin) Verify(ctx context.Context, step domain.PlanStep, raw json.RawMessage, _ plugins.Logger) (domain.HealthReport, error) {
	input, cluster, application, _, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	if step.Cleanup {
		if err := plugin.verifyAbsent(ctx, cluster, application, input); err != nil {
			return unhealthy(err.Error(), "cleanup", "incomplete"), nil
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Autoscaler resources are absent", Checks: map[string]string{"cleanup": "verified"}}, nil
	}
	var value result
	if json.Unmarshal(raw, &value) != nil || value.StrategyDeployment.Metadata.Name != input.Name || value.StrategyDeployment.Spec.Image != input.Image || value.StrategyDeployment.Spec.StrategyKind != "autoscaler" {
		return unhealthy("Autoscaler result artifact is invalid", "artifact", "invalid"), nil
	}
	if err := plugin.verifyOwnership(ctx, cluster, application, input, false); err != nil {
		return unhealthy(err.Error(), "ownership", "conflict"), nil
	}
	if err := plugin.rollout(ctx, cluster, application, input, "60s"); err != nil {
		return unhealthy(err.Error(), "runtime", "unhealthy"), nil
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Autoscaler controller is running", Checks: map[string]string{"image": input.Image, "targets": fmt.Sprint(len(value.StrategyDeployment.Spec.Targets))}}, nil
}

// Cleanup removes what the run created. Deleting the controller first gives it its grace
// period to undo its own changes, such as autoscalers it created, before its permissions go.
func (plugin Plugin) Cleanup(ctx context.Context, step domain.PlanStep, _ json.RawMessage, _ plugins.Logger) error {
	input, cluster, application, _, err := resolve(step)
	if err != nil {
		return err
	}
	cilium, err := plugin.cilium(ctx, cluster)
	if err != nil {
		return err
	}
	for _, object := range ownedObjects(application.Spec.Namespace, input.Name, cilium) {
		// Foreground: the controller is gone, its shutdown included, before its permissions.
		if _, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, nil, "delete", object.kind, object.name, "-n", application.Spec.Namespace, "--ignore-not-found", "--wait=true", "--cascade=foreground"); err != nil {
			return err
		}
	}
	return nil
}

// manifest renders the resources of the run, with network policies made for the cluster.
func (plugin Plugin) manifest(ctx context.Context, cluster clusterConnection, input stepInput, application applicationDeployment, binding targetBinding) ([]byte, error) {
	api, err := plugin.apiEndpoints(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cilium, err := plugin.cilium(ctx, cluster)
	if err != nil {
		return nil, err
	}
	return resources(input, application, binding, network{API: api, Cilium: cilium})
}

// cilium reports whether Cilium enforces the network policies of the cluster.
func (plugin Plugin) cilium(ctx context.Context, cluster clusterConnection) (bool, error) {
	value, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, nil, "get", "customresourcedefinition", "ciliumnetworkpolicies.cilium.io", "--ignore-not-found", "-o", "name")
	return strings.TrimSpace(value) != "", err
}

func (plugin Plugin) rollout(ctx context.Context, cluster clusterConnection, application applicationDeployment, input stepInput, timeout string) error {
	_, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, nil, "rollout", "status", "deployment/"+input.Name, "-n", application.Spec.Namespace, "--timeout="+timeout)
	return err
}

// logDiagnostics records why the controller did not start: its pods, its deployment and
// the last lines it wrote.
func (plugin Plugin) logDiagnostics(ctx context.Context, cluster clusterConnection, application applicationDeployment, input stepInput, log plugins.Logger) {
	namespace := application.Spec.Namespace
	for _, args := range [][]string{
		{"get", "pods", "-n", namespace, "-l", controllerLabel + "=" + input.Name, "-o", "wide"},
		{"describe", "deployment/" + input.Name, "-n", namespace},
		{"logs", "deployment/" + input.Name, "-n", namespace, "-c", containerName, "--tail=100"},
	} {
		if value, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, nil, args...); err == nil && strings.TrimSpace(value) != "" {
			_ = log("error", strings.Join(args, " ")+"\n"+value)
		}
	}
}

// verifyOwnership checks that every resource of the run carries its marker; with
// allowMissing, absent resources are accepted too.
func (plugin Plugin) verifyOwnership(ctx context.Context, cluster clusterConnection, application applicationDeployment, input stepInput, allowMissing bool) error {
	cilium, err := plugin.cilium(ctx, cluster)
	if err != nil {
		return err
	}
	jsonPath := "jsonpath={.metadata.annotations." + strings.ReplaceAll(ownershipKey, ".", "\\.") + "}"
	for _, object := range ownedObjects(application.Spec.Namespace, input.Name, cilium) {
		value, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, nil, "get", object.kind, object.name, "-n", application.Spec.Namespace, "--ignore-not-found", "-o", jsonPath)
		if err != nil {
			return err
		}
		marker := strings.TrimSpace(value)
		if marker == "" && allowMissing {
			continue
		}
		if marker != input.Marker {
			return fmt.Errorf("%s %s is missing or not owned by this run", object.kind, object.name)
		}
	}
	return nil
}

func (plugin Plugin) verifyAbsent(ctx context.Context, cluster clusterConnection, application applicationDeployment, input stepInput) error {
	cilium, err := plugin.cilium(ctx, cluster)
	if err != nil {
		return err
	}
	for _, object := range ownedObjects(application.Spec.Namespace, input.Name, cilium) {
		value, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, nil, "get", object.kind, object.name, "-n", application.Spec.Namespace, "--ignore-not-found", "-o", "name")
		if err != nil {
			return err
		}
		if strings.TrimSpace(value) != "" {
			return fmt.Errorf("%s %s still exists", object.kind, object.name)
		}
	}
	return nil
}

// apiEndpoints returns the addresses and ports the Kubernetes API is served from, as the
// endpoints of the kubernetes service: the traffic of the controller reaches them there.
func (plugin Plugin) apiEndpoints(ctx context.Context, cluster clusterConnection) ([]endpoint, error) {
	raw, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, nil, "get", "endpointslices", "-n", "default", "-l", "kubernetes.io/service-name=kubernetes", "-o", "json")
	if err != nil {
		return nil, err
	}
	var published struct {
		Items []struct {
			Endpoints []struct {
				Addresses []string `json:"addresses"`
			} `json:"endpoints"`
			Ports []struct {
				Port int `json:"port"`
			} `json:"ports"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &published); err != nil {
		return nil, fmt.Errorf("the endpoints of the Kubernetes API are unreadable: %w", err)
	}
	var endpoints []endpoint
	for _, item := range published.Items {
		for _, address := range item.Endpoints {
			for _, ip := range address.Addresses {
				for _, port := range item.Ports {
					endpoints = append(endpoints, endpoint{IP: ip, Port: port.Port})
				}
			}
		}
	}
	if len(endpoints) == 0 {
		return nil, errors.New("the Kubernetes API publishes no endpoints")
	}
	return endpoints, nil
}

func (settings Settings) validateBounds() error {
	if settings.IntervalSeconds < 5 || settings.IntervalSeconds > 3600 {
		return errors.New("the evaluation interval must be between 5 seconds and one hour")
	}
	return autoscalersource.ValidateReplicaBounds(settings.MinReplicas, settings.MaxReplicas)
}

func resolve(step domain.PlanStep) (stepInput, clusterConnection, applicationDeployment, targetBinding, error) {
	var input stepInput
	var cluster clusterConnection
	var application applicationDeployment
	var binding targetBinding
	if json.Unmarshal(step.Input, &input) != nil {
		return input, cluster, application, binding, errors.New("autoscaler step input is invalid")
	}
	for name, value := range map[string]any{"cluster-connection": &cluster, "application-deployment": &application, "target-binding": &binding} {
		artifact, ok := step.ResolvedInputs[name]
		if !ok || json.Unmarshal(artifact.Value, value) != nil {
			return input, cluster, application, binding, fmt.Errorf("verified %s artifact is unavailable", name)
		}
	}
	input.Permissions = autoscalersource.Permissions
	if input.BuildRef == "" {
		return input, cluster, application, binding, nil
	}
	var build strategysource.Artifact
	artifact, ok := step.ResolvedInputs[autoscalersource.Kind.ArtifactName]
	if !ok || json.Unmarshal(artifact.Value, &build) != nil {
		return input, cluster, application, binding, errors.New("verified autoscaler-image artifact is unavailable")
	}
	if err := build.Validate(autoscalersource.Kind); err != nil {
		return input, cluster, application, binding, err
	}
	parameters, err := mergeParameters(build.Spec.Parameters, input.Parameters)
	if err != nil {
		return input, cluster, application, binding, err
	}
	input.Image, input.Parameters, input.Permissions, input.Source = build.Spec.Image, parameters, build.Spec.Permissions, &build.Spec.Source
	return input, cluster, application, binding, nil
}

func validateArtifacts(cluster clusterConnection, application applicationDeployment, binding targetBinding) error {
	if cluster.APIVersion != artifactAPI || cluster.Kind != "ClusterConnection" || cluster.Spec.Kubeconfig == "" ||
		application.APIVersion != artifactAPI || application.Kind != "ApplicationDeployment" || application.Spec.ClusterServer != cluster.Spec.Server || application.Spec.Namespace == "" || application.Metadata.OwnershipMarker == "" ||
		binding.APIVersion != artifactAPI || binding.Kind != "TargetBinding" || binding.Spec.RequiredTrait != scalableTrait || len(binding.Spec.Targets) == 0 {
		return errors.New("artifact contract mismatch")
	}
	for _, target := range binding.Spec.Targets {
		if target.ID == "" || target.Name == "" || !slices.Contains(target.Traits, scalableTrait) {
			return errors.New("target contract mismatch")
		}
	}
	return nil
}

func invalid(report domain.ValidationReport, path, message string) domain.ValidationReport {
	report.Valid = false
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "error", Path: path, Message: message})
	return report
}

func unhealthy(message, key, value string) domain.HealthReport {
	return domain.HealthReport{Status: domain.HealthUnhealthy, Summary: message, Checks: map[string]string{key: value}}
}

func (plugin Plugin) runner() commandRunner {
	if plugin.Runner != nil {
		return plugin.Runner
	}
	return kubectlRunner{}
}

type kubectlRunner struct{}

func (kubectlRunner) Run(ctx context.Context, kubeconfig string, stdin []byte, args ...string) (string, error) {
	output, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, stdin, args...)
	message := strings.TrimSpace(string(output))
	if err != nil {
		if message == "" {
			message = err.Error()
		}
		if len(message) > 2000 {
			message = message[:2000]
		}
		return "", fmt.Errorf("kubectl %s: %s", strings.Join(args, " "), message)
	}
	return message, nil
}
