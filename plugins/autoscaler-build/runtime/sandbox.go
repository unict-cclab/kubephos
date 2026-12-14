package autoscalerbuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
)

// The build runs only in gVisor: its pod asks for the runtime runsc, and Kubernetes never
// starts it without. Someone who removed gVisor from a node would leave builds waiting for
// a pod that cannot start, so a build looks for gVisor before it starts, runs only on the
// nodes that have it, and stops at once with a clear reason if its pod cannot start.

// gvisorHandler is the runtime of gVisor, as the nodes report it.
const gvisorHandler = "runsc"

// sandboxCheckInterval is how often a build looks for a pod that cannot start.
const sandboxCheckInterval = 5 * time.Second

// buildNodes are the names of the prepared management nodes whose container runtime
// offers gVisor, and of those whose runtime no longer does.
func buildNodes(ctx context.Context, cluster clusterConnection) (ready, missing []string, err error) {
	output, err := kubeconfigutil.RunKubectl(ctx, cluster.Spec.Kubeconfig, nil, "get", "nodes", "--selector", buildNodeSelector, "--output", "json")
	if err != nil {
		return nil, nil, fmt.Errorf("the nodes of the cluster cannot be read: %s", strings.TrimSpace(string(output)))
	}
	return gvisorNodes(output)
}

// runtimeHandler is a container runtime a node offers.
type runtimeHandler struct {
	Name string `json:"name"`
}

// gvisorNodes splits a node list by whether the node reports the runtime of gVisor.
func gvisorNodes(raw []byte) (ready, missing []string, err error) {
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				RuntimeHandlers []runtimeHandler `json:"runtimeHandlers"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, nil, errors.New("the nodes of the cluster cannot be read")
	}
	for _, node := range list.Items {
		if slices.Contains(node.Status.RuntimeHandlers, runtimeHandler{Name: gvisorHandler}) {
			ready = append(ready, node.Metadata.Name)
		} else {
			missing = append(missing, node.Metadata.Name)
		}
	}
	return ready, missing, nil
}

// noBuildNodes explains why no node can build.
func noBuildNodes(missing []string) error {
	if len(missing) == 0 {
		return errors.New("no management node of the cluster is prepared for image builds in gVisor. Clusters created before KubePhos built in gVisor lack it: recreate the cluster to build autoscalers from a repository")
	}
	return fmt.Errorf("gVisor is no longer installed on the management nodes %s, and builds never run without it: recreate the cluster, or install gVisor on those nodes again", strings.Join(missing, ", "))
}

// watchSandbox reports, through stop, the first pod of the namespace that cannot start in
// gVisor, until ctx ends.
func watchSandbox(ctx context.Context, cluster clusterConnection, namespace string, stop func(error)) {
	ticker := time.NewTicker(sandboxCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		output, err := kubeconfigutil.RunKubectl(ctx, cluster.Spec.Kubeconfig, nil, "get", "events", "--namespace", namespace, "--field-selector", "reason=FailedCreatePodSandBox", "--output", "json")
		if err != nil {
			continue
		}
		if failure := sandboxFailure(output); failure != nil {
			stop(failure)
			return
		}
	}
}

// sandboxFailure finds, among the events of a build, a pod that could not start because
// the runtime of gVisor is missing or broken. Other failures to start, such as a network
// not ready yet, are retried by Kubernetes and are left to it.
func sandboxFailure(raw []byte) error {
	var events struct {
		Items []struct {
			Message string `json:"message"`
			Source  struct {
				Host string `json:"host"`
			} `json:"source"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &events) != nil {
		return nil
	}
	for _, event := range events.Items {
		if !strings.Contains(event.Message, gvisorHandler) && !strings.Contains(event.Message, "failed to start shim") {
			continue
		}
		node := event.Source.Host
		if node == "" {
			node = "its node"
		}
		return fmt.Errorf("the build pod cannot start in gVisor on %s: gVisor seems removed or broken there, and builds never run without it. Recreate the cluster, or install gVisor on that node again (%s)", node, clipReason(event.Message))
	}
	return nil
}

// clipReason keeps the end of a runtime message, where the cause is.
func clipReason(message string) string {
	message = strings.TrimSpace(message)
	if len(message) > 240 {
		message = "…" + message[len(message)-240:]
	}
	return message
}
