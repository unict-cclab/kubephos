package schedulersource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/strategysource"
)

const descriptor = `apiVersion: kubephos.dev/v1alpha1
kind: Scheduler
metadata:
  name: network-scheduler
spec:
  build:
    context: scheduler
  configuration: |
    apiVersion: kubescheduler.config.k8s.io/v1
    kind: KubeSchedulerConfiguration
`

func TestADescriptorSaysHowToBuildAndConfigureTheScheduler(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, DescriptorPath), []byte(descriptor), 0o600); err != nil {
		t.Fatal(err)
	}
	parsed, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Spec.Build != (strategysource.Build{Context: "scheduler", Dockerfile: "Dockerfile"}) || !strings.Contains(parsed.Spec.Configuration, "kind: KubeSchedulerConfiguration") {
		t.Fatalf("spec = %+v", parsed.Spec)
	}
}

func TestADescriptorOfAnotherKindOrOutsideTheRepositoryIsRefused(t *testing.T) {
	for name, change := range map[string][2]string{
		"autoscaler":          {"kind: Scheduler", "kind: Autoscaler"},
		"escaping context":    {"context: scheduler", "context: ../outside"},
		"unknown field":       {"  build:", "  privileged: true\n  build:"},
		"other configuration": {"KubeSchedulerConfiguration", "Deployment"},
	} {
		if _, err := Parse([]byte(strings.Replace(descriptor, change[0], change[1], 1))); err == nil {
			t.Errorf("%s: the descriptor was accepted", name)
		}
	}
}
