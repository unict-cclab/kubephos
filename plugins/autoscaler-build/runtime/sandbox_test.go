package autoscalerbuild

import (
	"slices"
	"strings"
	"testing"
)

func TestBuildsRunOnlyOnNodesWhoseRuntimeOffersGVisor(t *testing.T) {
	nodes := []byte(`{"items":[
		{"metadata":{"name":"management-1"},"status":{"runtimeHandlers":[{"name":""},{"name":"runc"},{"name":"runsc"}]}},
		{"metadata":{"name":"management-2"},"status":{"runtimeHandlers":[{"name":""},{"name":"runc"}]}}]}`)
	ready, missing, err := gvisorNodes(nodes)
	if err != nil || !slices.Equal(ready, []string{"management-1"}) || !slices.Equal(missing, []string{"management-2"}) {
		t.Fatalf("ready %v, missing %v, %v", ready, missing, err)
	}
	if message := noBuildNodes([]string{"management-2"}).Error(); !strings.Contains(message, "gVisor is no longer installed on the management nodes management-2") {
		t.Fatal(message)
	}
	if message := noBuildNodes(nil).Error(); !strings.Contains(message, "recreate the cluster") {
		t.Fatal(message)
	}
}

func TestABuildStopsAtOnceWhenGVisorCannotStartItsPod(t *testing.T) {
	// The messages K3s reports when the binaries of gVisor, or its configuration, are gone.
	for _, message := range []string{
		`Failed to create pod sandbox: rpc error: code = Unknown desc = failed to start sandbox "3b7c": failed to create containerd task: failed to start shim: start failed: : fork/exec /usr/local/bin/containerd-shim-runsc-v1: no such file or directory`,
		`Failed to create pod sandbox: rpc error: code = Unknown desc = unable to get OCI runtime for sandbox "0b95": no runtime for "runsc" is configured`,
	} {
		events := []byte(`{"items":[{"message":` + quote(message) + `,"source":{"host":"management-1"}}]}`)
		failure := sandboxFailure(events)
		if failure == nil || !strings.Contains(failure.Error(), "cannot start in gVisor on management-1") || !strings.Contains(failure.Error(), "Recreate the cluster") {
			t.Fatalf("%s: %v", message, failure)
		}
	}
	// A network not ready yet is retried by Kubernetes: the build waits.
	transient := []byte(`{"items":[{"message":"Failed to create pod sandbox: plugin type=\"flannel\" failed (add): failed to find plugin","source":{"host":"management-1"}}]}`)
	if failure := sandboxFailure(transient); failure != nil {
		t.Fatalf("a transient failure stopped the build: %v", failure)
	}
}

func quote(value string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `"`, `\"`) + `"`
}
