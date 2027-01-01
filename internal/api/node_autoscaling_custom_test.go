package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/nodeautoscaling"
)

func fakeNodePolicyKubectl(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$POLICY_COMMANDS"
case "$*" in
 *'get namespace'*) printf '%s' "$POLICY_NAMESPACE" ;;
 *'create -f -'*) cat >> "$POLICY_MANIFESTS" ;;
 *'wait --for=condition=complete'*) test "$POLICY_FAIL" != 'yes' ;;
 *'logs job/'*) printf '%s' "$POLICY_DECISION" ;;
 *'delete job'*) : ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	commands := filepath.Join(dir, "commands")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("POLICY_COMMANDS", commands)
	t.Setenv("POLICY_MANIFESTS", filepath.Join(dir, "manifests"))
	t.Setenv("POLICY_NAMESPACE", `{"metadata":{"labels":{"kubephos.dev/component":"node-autoscaling"}}}`)
	t.Setenv("POLICY_DECISION", `{"desiredNodes":3,"reason":"Capacity needed"}`)
	return commands
}
func TestCustomNodePolicyDecisionAndCleanup(t *testing.T) {
	commands := fakeNodePolicyKubectl(t)
	d, err := runCustomNodePolicy(t.Context(), "fake-config", nodeautoscaling.Policy{Image: "registry.example/policy:v1"}, nodeautoscaling.Snapshot{MinNodes: 1, MaxNodes: 4})
	if err != nil || d.DesiredNodes != 3 {
		t.Fatal(d, err)
	}
	raw, _ := os.ReadFile(commands)
	if !strings.Contains(string(raw), "delete job policy-") || !strings.Contains(string(raw), "--limit-bytes=16385") {
		t.Fatal(string(raw))
	}
}
func TestCustomNodePolicyFailureStillCleansJob(t *testing.T) {
	commands := fakeNodePolicyKubectl(t)
	t.Setenv("POLICY_FAIL", "yes")
	if _, err := runCustomNodePolicy(t.Context(), "fake-config", nodeautoscaling.Policy{Image: "registry.example/policy:v1"}, nodeautoscaling.Snapshot{MinNodes: 1, MaxNodes: 4}); err == nil {
		t.Fatal("failed job accepted")
	}
	raw, _ := os.ReadFile(commands)
	if !strings.Contains(string(raw), "delete job policy-") {
		t.Fatal("failed job leaked", string(raw))
	}
}
func TestCustomNodePolicyDoesNotAdoptExistingNamespace(t *testing.T) {
	commands := fakeNodePolicyKubectl(t)
	t.Setenv("POLICY_NAMESPACE", `{"metadata":{"labels":{"owner":"someone-else"}}}`)
	if _, err := runCustomNodePolicy(t.Context(), "fake-config", nodeautoscaling.Policy{Image: "registry.example/policy:v1"}, nodeautoscaling.Snapshot{}); err == nil {
		t.Fatal("foreign namespace adopted")
	}
	raw, _ := os.ReadFile(commands)
	if strings.Contains(string(raw), "create") || strings.Contains(string(raw), "delete") {
		t.Fatal("foreign namespace modified", string(raw))
	}
}
