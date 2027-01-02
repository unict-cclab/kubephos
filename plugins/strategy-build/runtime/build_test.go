package strategybuild

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/gitsource"
	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/internal/schedulersource"
	"kubephos.dev/kubephos/internal/sourcebuild"
	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

const (
	repositoryURL = "https://github.com/example/autoscaler"
	head          = "0123456789abcdef0123456789abcdef01234567"
	digest        = "sha256:" + "ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12"
)

const descriptor = `apiVersion: kubephos.dev/v1alpha1
kind: Autoscaler
metadata: {name: example}
spec:
  runtime: controller
  build: {context: autoscaler}
  parameters:
    TARGET: {default: "0.7"}
  permissions: [scale-workloads, read-metrics]
`

// fakeBuild stands for the registry and the repository.
type fakeBuild struct {
	published  []string
	existing   bool
	retained   int
	retainErr  error
	repository gitsource.Repository
	// descriptors are the files at the root of the repository; without any, an autoscaler.
	descriptors map[string]string
}

func (f *fakeBuild) Ready(context.Context, domain.PlanStep) error { return nil }

func (f *fakeBuild) Find(_ context.Context, _ domain.PlanStep, name, tag string) (ocibuild.Image, bool, error) {
	if !f.existing {
		return ocibuild.Image{}, false, nil
	}
	return image(name, tag), true, nil
}

func (f *fakeBuild) Publish(_ context.Context, _ domain.PlanStep, root string, source ocibuild.Source, name, tag string, _ plugins.Logger) (ocibuild.Image, error) {
	if _, err := os.Stat(filepath.Join(root, source.ContextPath, source.Dockerfile)); err != nil {
		return ocibuild.Image{}, errors.New("the build context was not checked out")
	}
	f.published = append(f.published, name+":"+tag)
	return image(name, tag), nil
}

func (f *fakeBuild) Verify(context.Context, domain.PlanStep, ocibuild.Image) error { return nil }

func (f *fakeBuild) Retain(context.Context, domain.PlanStep, string) error {
	f.retained++
	return f.retainErr
}

func (f *fakeBuild) Repository(repository gitsource.Repository) sourcebuild.Repository {
	f.repository = repository
	return f
}

func (f *fakeBuild) Resolve(_ context.Context, branch string) (string, error) {
	if branch != "main" {
		return "", errors.New("branch not found")
	}
	return head, nil
}

func (f *fakeBuild) Checkout(_ context.Context, _ string, directory string) error {
	if err := os.MkdirAll(filepath.Join(directory, "autoscaler"), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, "autoscaler", "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		return err
	}
	files := f.descriptors
	if files == nil {
		files = map[string]string{autoscalersource.DescriptorPath: descriptor}
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func image(name, tag string) ocibuild.Image {
	return ocibuild.Image{Reference: "harbor.example/development/" + name + "@" + digest, Registry: "harbor.example", Repository: "development/" + name, Tag: tag, Digest: digest}
}

func step(t *testing.T, spec Spec) domain.PlanStep {
	t.Helper()
	raw, _ := json.Marshal(spec)
	plan, err := (Plugin{}).Plan(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return plan.Steps[0]
}

func validSpec() Spec {
	return Spec{ClusterConnectionRef: "art_cluster", RegistryEndpointRef: "art_endpoint", RegistryCredentialRef: "art_credential", RegistryManagementCredentialRef: "art_management", RepositoryURL: repositoryURL, Branch: "main", Permissions: []string{"read-metrics", "scale-workloads"}}
}

func TestEachRunBuildsTheLatestCommitOnceAndReusesItAfterwards(t *testing.T) {
	fake := &fakeBuild{}
	plugin := Plugin{Builder: fake}
	raw, err := plugin.Execute(context.Background(), step(t, validSpec()), nil, func(string, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	if err := value.Image.Validate(autoscalersource.Kind); err != nil {
		t.Fatal(err)
	}
	if value.Image.Spec.Source.Commit != head || value.Image.Spec.Reused || len(fake.published) != 1 || fake.published[0] != "autoscalers/example-autoscaler:git-"+head[:12] {
		t.Fatalf("first build = %+v, published %v", value.Image.Spec, fake.published)
	}
	if value.Image.Spec.Parameters != `{"TARGET":"0.7"}` {
		t.Fatalf("parameters = %s", value.Image.Spec.Parameters)
	}
	fake.existing = true
	raw, err = plugin.Execute(context.Background(), step(t, validSpec()), nil, func(string, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(raw, &value)
	if !value.Image.Spec.Reused || len(fake.published) != 1 {
		t.Fatalf("the same commit was built again: %v", fake.published)
	}
	health, err := plugin.Verify(context.Background(), step(t, validSpec()), raw, func(string, string) error { return nil })
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify = %+v, %v", health, err)
	}
}

func TestEveryBuildKeepsTheRegistryCleanedUpWithoutStoppingTheRun(t *testing.T) {
	fake := &fakeBuild{retainErr: errors.New("Harbor is busy")}
	var warnings []string
	_, err := (Plugin{Builder: fake}).Execute(context.Background(), step(t, validSpec()), nil, func(level, message string) error {
		if level == "warning" {
			warnings = append(warnings, message)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("a registry that cannot be cleaned up stopped the run: %v", err)
	}
	if fake.retained != 1 || len(warnings) != 1 || !strings.Contains(warnings[0], "Harbor is busy") {
		t.Fatalf("retained %d times, warnings %v", fake.retained, warnings)
	}
}

func TestABuildNeedsTheManagementCredentialOfTheRegistry(t *testing.T) {
	spec := validSpec()
	spec.RegistryManagementCredentialRef = spec.RegistryCredentialRef
	raw, _ := json.Marshal(spec)
	if _, err := (Plugin{}).Plan(context.Background(), raw); err == nil {
		t.Fatal("the push credential was accepted as the management credential")
	}
	inputs := step(t, validSpec()).ArtifactInputs
	if inputs[len(inputs)-1].Name != "registry-management-credential" || inputs[len(inputs)-1].ArtifactID != "art_management" {
		t.Fatalf("inputs = %+v", inputs)
	}
}

func TestACommitAskingForUnapprovedPermissionsStopsTheRun(t *testing.T) {
	spec := validSpec()
	spec.Permissions = []string{"scale-workloads"}
	fake := &fakeBuild{}
	_, err := Plugin{Builder: fake}.Execute(context.Background(), step(t, spec), nil, func(string, string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "read-metrics") || len(fake.published) != 0 {
		t.Fatalf("err = %v, published %v", err, fake.published)
	}
}

func TestATokenIsUsedOnlyForTheRepositoryItWasSavedWith(t *testing.T) {
	spec := validSpec()
	spec.TokenRef = "cred_token"
	fake := &fakeBuild{}
	plugin := Plugin{Builder: fake}
	other, _ := json.Marshal(sourcebuild.Token{RepositoryURL: "https://github.com/example/other", Token: "secret"})
	if _, err := plugin.Execute(context.Background(), step(t, spec), map[string]json.RawMessage{"cred_token": other}, func(string, string) error { return nil }); err == nil {
		t.Fatal("a token saved for another repository was used")
	}
	own, _ := json.Marshal(sourcebuild.Token{RepositoryURL: repositoryURL, Token: "secret"})
	if _, err := plugin.Execute(context.Background(), step(t, spec), map[string]json.RawMessage{"cred_token": own}, func(string, string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if fake.repository.Token != "secret" {
		t.Fatal("the token was not used for its repository")
	}
}

func TestAPinnedCommitIsBuiltInsteadOfTheBranch(t *testing.T) {
	spec := validSpec()
	spec.Commit = "fedcba9876543210fedcba9876543210fedcba98"
	raw, err := Plugin{Builder: &fakeBuild{}}.Execute(context.Background(), step(t, spec), nil, func(string, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	var value result
	_ = json.Unmarshal(raw, &value)
	if value.Image.Spec.Source.Commit != spec.Commit {
		t.Fatalf("commit = %s", value.Image.Spec.Source.Commit)
	}
}

func TestSchedulersAreNotOfferedYet(t *testing.T) {
	spec := validSpec()
	spec.Kind, spec.Permissions = "scheduler", nil
	raw, _ := json.Marshal(spec)
	if report := (Plugin{}).Validate(context.Background(), Invocation{Input: raw}); report.Valid {
		t.Fatal("a scheduler was accepted")
	}
}

// Offering the schedulers takes only their kind in the list: the build is the same.
func TestTheSameBuildServesTheSchedulers(t *testing.T) {
	offered := kinds
	defer func() { kinds = offered }()
	kinds = append(kinds[:len(kinds):len(kinds)], schedulersource.Kind)
	spec := validSpec()
	spec.Kind, spec.Permissions = "scheduler", []string{}
	fake := &fakeBuild{descriptors: map[string]string{schedulersource.DescriptorPath: "apiVersion: kubephos.dev/v1alpha1\nkind: Scheduler\nmetadata: {name: example}\nspec:\n  build: {context: autoscaler}\n"}}
	silent := func(string, string) error { return nil }
	build := step(t, spec)
	raw, err := Plugin{Builder: fake}.Execute(context.Background(), build, nil, silent)
	if err != nil {
		t.Fatal(err)
	}
	if output := build.Outputs[0]; output.Name != "scheduler-image" || output.Type != "SchedulerImage" || fake.published[0] != "schedulers/example-autoscaler:git-"+head[:12] {
		t.Fatalf("output = %+v, published %v", output, fake.published)
	}
	if health, err := (Plugin{Builder: fake}).Verify(context.Background(), build, raw, silent); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify = %+v, %v", health, err)
	}
	spec.Kind, spec.Permissions = "autoscaler", validSpec().Permissions
	if _, err := (Plugin{Builder: fake}).Execute(context.Background(), step(t, spec), nil, silent); err == nil {
		t.Fatal("the repository of a scheduler was built as an autoscaler")
	}
}
