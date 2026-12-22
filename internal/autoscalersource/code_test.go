package autoscalersource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheSimulatorGetsThePythonCodeOfTheBuildContextOnly(t *testing.T) {
	directory := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		target := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(DescriptorPath, descriptor)
	write("manifests/bozza/evaluate.py", "X = 1")
	write("manifests/bozza/Dockerfile", "FROM scratch")
	write("manifests/bozza/lib/model.py", "Y = 2")
	write("secret.py", "outside the build context")
	if _, err := readCode(directory); err == nil || !strings.Contains(err.Error(), SimulationModule) {
		t.Fatalf("an autoscaler that cannot be simulated was accepted: %v", err)
	}
	write("manifests/bozza/"+SimulationModule, "def decide(): pass")
	outside := filepath.Join(t.TempDir(), "host.py")
	if err := os.WriteFile(outside, []byte("a file of the KubePhos server"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(directory, "manifests/bozza/link.py")); err != nil {
		t.Fatal(err)
	}
	code, err := readCode(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(code.Files) != 3 || code.Files["evaluate.py"] != "X = 1" || code.Files["lib/model.py"] != "Y = 2" || code.Files[SimulationModule] == "" {
		t.Fatalf("files %v", code.Files)
	}
	if code.Descriptor.Spec.Defaults.IntervalSeconds != 30 {
		t.Fatalf("descriptor %+v", code.Descriptor)
	}
	// A build context that is itself a link out of the repository gives nothing.
	if err := os.RemoveAll(filepath.Join(directory, "manifests/bozza")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(directory, "manifests/bozza")); err != nil {
		t.Fatal(err)
	}
	if code, err := readCode(directory); err == nil {
		t.Fatalf("read outside the repository: %v", code.Files)
	}
}
