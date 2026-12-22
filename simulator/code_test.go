package simulator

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
	write("manifests/bozza/evaluate.py", "X = 1")
	write("manifests/bozza/Dockerfile", "FROM scratch")
	write("manifests/bozza/lib/model.py", "Y = 2")
	write("secret.py", "outside the build context")
	if _, err := ReadCode(directory, "manifests/bozza"); err == nil || !strings.Contains(err.Error(), codeModule) {
		t.Fatalf("an autoscaler that cannot be simulated was accepted: %v", err)
	}
	write("manifests/bozza/"+codeModule, "def decide(): pass")
	outside := filepath.Join(t.TempDir(), "host.py")
	if err := os.WriteFile(outside, []byte("a file of the KubePhos server"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(directory, "manifests/bozza/link.py")); err != nil {
		t.Fatal(err)
	}
	files, err := ReadCode(directory, "manifests/bozza")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files["evaluate.py"] != "X = 1" || files["lib/model.py"] != "Y = 2" || files[codeModule] == "" {
		t.Fatalf("files %v", files)
	}
	// A build context that is itself a link out of the repository gives nothing.
	if err := os.RemoveAll(filepath.Join(directory, "manifests/bozza")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(directory, "manifests/bozza")); err != nil {
		t.Fatal(err)
	}
	if files, err := ReadCode(directory, "manifests/bozza"); err == nil {
		t.Fatalf("read outside the repository: %v", files)
	}
}
