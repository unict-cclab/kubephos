package aiserver

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"kubephos.dev/kubephos/internal/modelai"
)

// A download of 4 MB, written a megabyte at a time, fills the bar from 10% to 20%; each
// report is a valid progress line, and the bar only moves forward.
func TestDownloadsReportTheirProgress(t *testing.T) {
	file := filepath.Join(t.TempDir(), "model")
	script := "set -euo pipefail\n" + strings.Replace(progressFunctions, "sleep 3;", "sleep 0.1;", 1) + "\n" +
		`( for i in 1 2 3 4; do head -c 1000000 /dev/zero >> "$1"; sleep 0.3; done ) & watch $! "$1" 4000000 10 20 "Downloading the model"`
	output, err := exec.Command("bash", "-c", script, "bash", file).CombinedOutput()
	if err != nil {
		t.Fatalf("watch: %v %s", err, output)
	}
	logged := []string{}
	report := reportProgress(func(_, message string) error { logged = append(logged, message); return nil })
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		report(line)
	}
	last := 9
	for _, message := range logged {
		percent, detail, ok := modelai.ParseProgress(message)
		if !ok || percent <= last || percent > 20 || !strings.HasPrefix(detail, "Downloading the model: ") || !strings.HasSuffix(detail, " of 4 MB") {
			t.Fatalf("progress: %q", logged)
		}
		last = percent
	}
	if len(logged) < 2 {
		t.Fatalf("too few reports: %q", output)
	}
}

// The backend is installed under umask 077; its files must still be readable, and its
// programs runnable, by the server's group, and closed to everyone else.
func TestTheServerCanReadTheBackendItRuns(t *testing.T) {
	previous := syscall.Umask(0o077)
	defer syscall.Umask(previous)
	backends := t.TempDir()
	program := filepath.Join(backends, llamaBackend, "run.sh")
	library := filepath.Join(backends, llamaBackend, "lib", "libllama.so")
	if os.MkdirAll(filepath.Dir(library), 0o777) != nil || os.WriteFile(program, []byte("#!/bin/sh\n"), 0o777) != nil || os.WriteFile(library, nil, 0o666) != nil {
		t.Fatal("could not lay out a backend")
	}
	if output, err := exec.Command("chmod", "-R", backendPermissions, backends).CombinedOutput(); err != nil {
		t.Fatalf("chmod: %v %s", err, output)
	}
	for path, want := range map[string]os.FileMode{filepath.Dir(program): 0o750, filepath.Dir(library): 0o750, program: 0o750, library: 0o640} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: %v, want %v", path, info.Mode().Perm(), want)
		}
	}
}

// The server may not install backends once it runs, so the model must name the backend
// exactly as the setup installed it: the generic "llama-cpp" is not found.
func TestTheModelUsesTheBackendTheSetupInstalls(t *testing.T) {
	for _, model := range modelai.Models {
		config := modelConfig(model)
		if !strings.Contains(config, "\nbackend: "+llamaBackend+"\n") || !strings.Contains(installCommand("marker", "192.0.2.10", model), "backends install "+llamaBackend) {
			t.Fatalf("%s: the model and the setup disagree on the backend:\n%s", model.ID, config)
		}
	}
}
