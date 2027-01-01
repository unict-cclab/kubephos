package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/id"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
)

const nodePolicyNamespace = "kubephos-node-autoscaling"

// A custom image is a bounded decision job, not an infrastructure controller.
// It receives a snapshot and cannot obtain a Kubernetes token or Proxmox credentials.
func nodePolicyJob(name string, p nodeautoscaling.Policy, snapshot nodeautoscaling.Snapshot) map[string]any {
	raw, _ := json.Marshal(snapshot)
	return map[string]any{"apiVersion": "batch/v1", "kind": "Job", "metadata": map[string]any{"name": name, "namespace": nodePolicyNamespace, "labels": map[string]string{"app.kubernetes.io/managed-by": "kubephos", "kubephos.dev/component": "node-autoscaling"}}, "spec": map[string]any{
		"backoffLimit": 0, "activeDeadlineSeconds": 90, "ttlSecondsAfterFinished": 120,
		"template": map[string]any{"spec": map[string]any{
			"restartPolicy": "Never", "automountServiceAccountToken": false, "enableServiceLinks": false,
			"nodeSelector":    map[string]string{"kubephos.dev/role": "management"},
			"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "runAsGroup": 10001, "fsGroup": 10001, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
			"containers": []any{map[string]any{"name": "policy", "image": p.Image, "imagePullPolicy": "IfNotPresent", "env": []any{map[string]string{"name": "KUBEPHOS_SCALING_INPUT", "value": string(raw)}},
				"resources":       map[string]any{"requests": map[string]string{"cpu": "100m", "memory": "64Mi"}, "limits": map[string]string{"cpu": "500m", "memory": "256Mi"}},
				"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
				"volumeMounts":    []any{map[string]string{"name": "tmp", "mountPath": "/tmp"}},
			}}, "volumes": []any{map[string]any{"name": "tmp", "emptyDir": map[string]string{"sizeLimit": "32Mi"}}},
		}},
	}}
}
func runCustomNodePolicy(ctx context.Context, kubeconfig string, p nodeautoscaling.Policy, snapshot nodeautoscaling.Snapshot) (nodeautoscaling.Decision, error) {
	empty := nodeautoscaling.Decision{}
	existing, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "get", "namespace", nodePolicyNamespace, "--ignore-not-found", "-o", "json")
	if err != nil {
		return empty, errors.New("Could not check the policy runtime namespace.")
	}
	if len(strings.TrimSpace(string(existing))) > 0 {
		var ns struct {
			Metadata struct{ Labels map[string]string }
		}
		if json.Unmarshal(existing, &ns) != nil || ns.Metadata.Labels["kubephos.dev/component"] != "node-autoscaling" {
			return empty, errors.New("The policy runtime namespace is not owned by KubePhos.")
		}
	} else {
		raw, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": nodePolicyNamespace, "labels": map[string]string{"app.kubernetes.io/managed-by": "kubephos", "kubephos.dev/component": "node-autoscaling", "pod-security.kubernetes.io/enforce": "restricted"}}})
		if _, err = kubeconfigutil.RunKubectl(ctx, kubeconfig, raw, "create", "-f", "-"); err != nil {
			return empty, errors.New("Could not create the policy runtime namespace.")
		}
	}
	input, _ := json.Marshal(snapshot)
	if len(input) > 64<<10 {
		return empty, errors.New("The custom policy snapshot exceeds 64 KiB.")
	}
	name := strings.ReplaceAll(id.New("policy"), "_", "-")
	manifest, _ := json.Marshal(nodePolicyJob(name, p, snapshot))
	if _, err = kubeconfigutil.RunKubectl(ctx, kubeconfig, manifest, "create", "-f", "-"); err != nil {
		return empty, errors.New("Could not start the custom policy job.")
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = kubeconfigutil.RunKubectl(cleanup, kubeconfig, nil, "-n", nodePolicyNamespace, "delete", "job", name, "--ignore-not-found", "--wait=false")
	}()
	if _, err = kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "-n", nodePolicyNamespace, "wait", "--for=condition=complete", "job/"+name, "--timeout=100s"); err != nil {
		return empty, customNodePolicyFailure(ctx, kubeconfig, name)
	}
	raw, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "-n", nodePolicyNamespace, "logs", "job/"+name, "--container=policy", "--limit-bytes=16385")
	if err != nil {
		return empty, errors.New("Could not read the custom policy decision.")
	}
	return nodeautoscaling.DecodeDecision(raw, snapshot)
}

// Return actionable causes without exposing arbitrary container logs or registry responses.
func customNodePolicyFailure(ctx context.Context, kubeconfig, name string) error {
	raw, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "-n", nodePolicyNamespace, "get", "pods", "-l", "job-name="+name, "-o", "json")
	if err == nil {
		var pods struct {
			Items []struct {
				Status struct {
					Conditions        []struct{ Type, Status, Reason string }
					ContainerStatuses []struct {
						State struct {
							Waiting    *struct{ Reason string }
							Terminated *struct{ ExitCode int }
						}
					}
				}
			}
		}
		if json.Unmarshal(raw, &pods) == nil {
			for _, pod := range pods.Items {
				for _, c := range pod.Status.ContainerStatuses {
					if c.State.Waiting != nil {
						switch c.State.Waiting.Reason {
						case "ImagePullBackOff", "ErrImagePull":
							return errors.New("The custom policy image could not be pulled.")
						case "CreateContainerConfigError", "CreateContainerError":
							return errors.New("The custom policy container configuration is invalid.")
						}
					}
					if c.State.Terminated != nil && c.State.Terminated.ExitCode != 0 {
						return fmt.Errorf("Custom policy exited with code %d.", c.State.Terminated.ExitCode)
					}
				}
				for _, condition := range pod.Status.Conditions {
					if condition.Type == "PodScheduled" && condition.Status == "False" {
						return errors.New("Custom policy could not be scheduled on management nodes.")
					}
				}
			}
		}
	}
	return errors.New("Custom policy failed or exceeded its 90-second limit.")
}
