package gitsource

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitIgnoresTheUserConfigurationAndAllowsOnlyHTTPS(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[credential]\n\thelper = store\n[core]\n\thooksPath = /tmp/hooks\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	ctx := context.Background()
	repository := Repository{URL: "https://github.com/example/autoscaler", Token: "token-value"}
	for key, expected := range map[string]string{
		"protocol.allow": "never", "protocol.https.allow": "always", "core.hooksPath": "/dev/null", "credential.helper": "", "submodule.recurse": "false",
	} {
		output, err := repository.git(ctx, "config", "--get", key)
		if value := strings.TrimSpace(string(output)); value != expected && !(expected == "" && err != nil) {
			t.Fatalf("%s = %q, want %q", key, value, expected)
		}
	}
	output, _ := repository.git(ctx, "config", "--get-urlmatch", "http.extraHeader", repository.URL)
	if !strings.HasPrefix(strings.TrimSpace(string(output)), "Authorization: Basic ") {
		t.Fatalf("the token header is not bound to the repository: %q", output)
	}
	if output, _ := repository.git(ctx, "config", "--get-urlmatch", "http.extraHeader", "https://github.com/other/repository"); strings.TrimSpace(string(output)) != "" {
		t.Fatal("the token header reaches another repository")
	}
	local := t.TempDir()
	if output, err := exec.Command("git", "init", "--quiet", "--bare", local).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if output, err := repository.git(ctx, "ls-remote", "file://"+local); err == nil || !strings.Contains(string(output), "not allowed") {
		t.Fatalf("a file repository was read: %v %s", err, output)
	}
}
