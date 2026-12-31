package autoscalersource

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/strategysource"
)

const descriptor = `apiVersion: kubephos.dev/v1alpha1
kind: Autoscaler
metadata:
  name: cb-autoscaler
spec:
  runtime: controller
  build:
    context: manifests/bozza
  defaults:
    intervalSeconds: 30
  parameters:
    CB_EXPLORATION: {title: Exploration, default: softmax, enum: [softmax, epsilon]}
    WARMUP_HPA_TARGET: {default: 70}
  permissions: [scale-workloads, read-metrics]
`

func TestADescriptorSaysHowToBuildAndRunTheAutoscaler(t *testing.T) {
	parsed, err := Parse([]byte(descriptor))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Spec.Build != (strategysource.Build{Context: "manifests/bozza", Dockerfile: "Dockerfile"}) {
		t.Fatalf("build = %+v", parsed.Spec.Build)
	}
	if parsed.Spec.Defaults != (Defaults{IntervalSeconds: 30}) {
		t.Fatalf("defaults = %+v", parsed.Spec.Defaults)
	}
	if settings := parsed.Spec.Defaults.Settings(); len(settings) != 1 || settings["intervalSeconds"] != 30 {
		t.Fatalf("the replica bounds left out were set: %v", settings)
	}
	if !slices.Equal(parsed.Spec.Permissions, []string{"read-metrics", "scale-workloads"}) {
		t.Fatalf("permissions = %v", parsed.Spec.Permissions)
	}
	if got := parsed.ParameterDefaults(); got != `{"CB_EXPLORATION":"softmax","WARMUP_HPA_TARGET":"70"}` {
		t.Fatalf("parameter defaults = %s", got)
	}
	if missing := strategysource.MissingPermissions(parsed.Spec.Permissions, []string{"scale-workloads"}); !slices.Equal(missing, []string{"read-metrics"}) {
		t.Fatalf("missing = %v", missing)
	}
}

func TestADescriptorCannotLeaveTheRepositoryOrAskForUnknownPowers(t *testing.T) {
	for name, change := range map[string][2]string{
		"escaping context": {"context: manifests/bozza", "context: ../outside"},
		"absolute file":    {"context: manifests/bozza", "dockerfile: /etc/passwd"},
		"unknown power":    {"read-metrics]", "read-secrets]"},
		"reserved name":    {"WARMUP_HPA_TARGET", "KUBEPHOS_TARGETS"},
		"other runtime":    {"runtime: controller", "runtime: cpa"},
		"unknown field":    {"runtime: controller", "runtime: controller\n  privileged: true"},
		"default off enum": {"default: softmax", "default: greedy"},
		"inverted bounds":  {"intervalSeconds: 30", "intervalSeconds: 30\n    minReplicas: 5\n    maxReplicas: 2"},
	} {
		if _, err := Parse([]byte(strings.Replace(descriptor, change[0], change[1], 1))); err == nil {
			t.Errorf("%s: the descriptor was accepted", name)
		}
	}
}

func TestTheDescriptorIsReadOnlyFromARegularFileAtTheRoot(t *testing.T) {
	root := t.TempDir()
	if _, err := Read(root); err == nil {
		t.Fatal("a commit without a descriptor was accepted")
	}
	outside := filepath.Join(t.TempDir(), "descriptor.yaml")
	if err := os.WriteFile(outside, []byte(descriptor), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, DescriptorPath)); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(root); err == nil {
		t.Fatal("a descriptor linked from outside the commit was accepted")
	}
}
