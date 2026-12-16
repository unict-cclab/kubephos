package clusterbenchmark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/id"
)

// Kubectl runs kubectl against the cluster.
type Kubectl func(ctx context.Context, stdin []byte, args ...string) ([]byte, error)

// Progress receives how much of a benchmark is done, from 0 to 100, and what it measures.
type Progress func(percent int, stage string)

// A phase is a share of the progress bar, filled as its pods finish or, while they run,
// as its usual duration passes, up to 95% of the phase.
type phase struct {
	from, to int
	stage    string
	usual    time.Duration
}

var (
	preparing = phase{0, 5, "Preparing the benchmark", 0}
	machines  = phase{5, 65, "Measuring processor, memory and disk", 40 * time.Second}
	servers   = phase{65, 72, "Starting the network servers", 10 * time.Second}
	networks  = phase{72, 98, "Measuring the network between the nodes", 15 * time.Second}
)

func (p phase) report(progress Progress, done float64, started time.Time) {
	if p.usual > 0 {
		done = max(done, min(0.95, time.Since(started).Seconds()/p.usual.Seconds()))
	}
	progress(p.from+int(float64(p.to-p.from)*min(done, 1)), p.stage)
}

const (
	serverPort = 5201
	// phaseTimeout bounds each phase: pulling the image, measuring the machines, the network.
	phaseTimeout = 4 * time.Minute
	pollInterval = 2 * time.Second
	roleLabel    = "kubephos.dev/benchmark"
	// Pod waiting reasons that never get better on their own.
	stuckReasons = "ErrImagePull ImagePullBackOff InvalidImageName CreateContainerConfigError CreateContainerError"
	pullReasons  = "ErrImagePull ImagePullBackOff"
)

// failure is an error people see, without the kubectl output of its cause, which only the
// server log keeps: it may name addresses and paths of the cluster.
type failure struct {
	message string
	cause   error
}

func (f failure) Error() string { return f.message }
func (f failure) Unwrap() error { return f.cause }

// NewFailure is an error people see as message, whose cause only the server log keeps.
func NewFailure(message string, cause error) error { return failure{message, cause} }

// Cause returns what kubectl said about a failure of the benchmark, for the server log.
func Cause(err error) string {
	var known failure
	if !errors.As(err, &known) || known.cause == nil {
		return ""
	}
	if inner := Cause(known.cause); inner != "" {
		return inner
	}
	return known.cause.Error()
}

// errImagePull marks a benchmark pod whose node cannot pull the node-bench image.
var errImagePull = errors.New("the node-bench image cannot be pulled")

// explainImagePull tells why the nodes cannot pull image, which KubePhos publishes to the
// registry of the cluster before every benchmark.
func explainImagePull(err error, image string) error {
	if !errors.Is(err, errImagePull) {
		return err
	}
	if strings.Contains(strings.ToLower(Cause(err)), "not found") {
		return failure{fmt.Sprintf("The cluster registry does not have %s.", image), err}
	}
	return failure{fmt.Sprintf("The nodes cannot pull %s from the cluster registry.", image), err}
}

// NewNamespace names the namespace of one benchmark: a DNS label, as Kubernetes requires.
func NewNamespace() string {
	return strings.ReplaceAll(id.New("kubephos-benchmark"), "_", "-")
}

// Run measures nodes with image in a namespace of its own, removed afterwards, and scores
// them. The machines are measured together, one pod a node; then, with two nodes or more,
// each node sends to the next one.
func Run(ctx context.Context, kubectl Kubectl, image, namespace string, nodes []string, progress Progress) (Result, error) {
	if len(nodes) == 0 {
		return Result{}, errors.New("the cluster has no ready application node to measure")
	}
	preparing.report(progress, 0, time.Now())
	// Namespaces left by a benchmark that KubePhos stopped by restarting.
	if _, err := kubectl(ctx, nil, "delete", "namespace", "--selector", roleLabel+"=namespace", "--ignore-not-found", "--wait=false"); err != nil {
		return Result{}, failure{"earlier benchmark namespaces could not be removed", err}
	}
	if _, err := kubectl(ctx, mustJSON(list(namespaceObjects(namespace)...)), "apply", "--filename", "-"); err != nil {
		return Result{}, failure{"the benchmark namespace could not be created", err}
	}
	defer func() {
		_, _ = kubectl(context.WithoutCancel(ctx), nil, "delete", "namespace", namespace, "--ignore-not-found", "--wait=false")
	}()
	measured := make([]Node, len(nodes))
	pods := make([]map[string]any, len(nodes))
	for index, node := range nodes {
		measured[index].Name = node
		pods[index] = pod(namespace, "machine-"+strconv.Itoa(index), node, "machine", image, []string{"machine", "-scratch", "/scratch", "-seconds", "4"}, false)
	}
	outputs, err := runPods(ctx, kubectl, namespace, "machine", pods, machines, progress)
	if err != nil {
		return Result{}, explainImagePull(err, image)
	}
	for index := range nodes {
		if err := decode(outputs["machine-"+strconv.Itoa(index)], &measured[index].Machine); err != nil {
			return Result{}, fmt.Errorf("node %s: %w", nodes[index], err)
		}
	}
	if len(nodes) > 1 {
		serverPods := make([]map[string]any, len(nodes))
		for index, node := range nodes {
			serverPods[index] = pod(namespace, "server-"+strconv.Itoa(index), node, "server", image, []string{"serve", "-port", strconv.Itoa(serverPort), "-for", "3m"}, true)
		}
		addresses, err := startServers(ctx, kubectl, namespace, serverPods, progress)
		if err != nil {
			return Result{}, explainImagePull(err, image)
		}
		clients := make([]map[string]any, len(nodes))
		for index, node := range nodes {
			peer := addresses["server-"+strconv.Itoa((index+1)%len(nodes))]
			clients[index] = pod(namespace, "network-"+strconv.Itoa(index), node, "network", image, []string{"network", "-peer", net.JoinHostPort(peer, strconv.Itoa(serverPort)), "-seconds", "5"}, false)
		}
		outputs, err := runPods(ctx, kubectl, namespace, "network", clients, networks, progress)
		if err != nil {
			return Result{}, explainImagePull(err, image)
		}
		for index := range nodes {
			network := Network{Peer: nodes[(index+1)%len(nodes)]}
			if err := decode(outputs["network-"+strconv.Itoa(index)], &network); err != nil {
				return Result{}, fmt.Errorf("network from node %s: %w", nodes[index], err)
			}
			measured[index].Network = &network
		}
	}
	progress(100, "Done")
	return Summarize(measured), nil
}

func mustJSON(value any) []byte {
	raw, _ := json.Marshal(value)
	return raw
}

func list(items ...map[string]any) map[string]any {
	return map[string]any{"apiVersion": "v1", "kind": "List", "items": items}
}

// namespaceObjects isolate the benchmark: restricted pods, which reach only each other.
func namespaceObjects(namespace string) []map[string]any {
	labels := map[string]string{"app.kubernetes.io/managed-by": "kubephos", "pod-security.kubernetes.io/enforce": "restricted", roleLabel: "namespace"}
	return []map[string]any{
		{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": namespace, "labels": labels}},
		{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": map[string]any{"name": "benchmark", "namespace": namespace},
			"spec": map[string]any{"podSelector": map[string]any{}, "policyTypes": []string{"Ingress", "Egress"},
				"ingress": []any{map[string]any{"from": []any{map[string]any{"podSelector": map[string]any{}}}}},
				"egress":  []any{map[string]any{"to": []any{map[string]any{"podSelector": map[string]any{}}}}}}},
	}
}

// pod runs node-bench on node, as an unprivileged user without access to the cluster.
func pod(namespace, name, node, role, image string, args []string, server bool) map[string]any {
	container := map[string]any{
		"name": "bench", "image": image, "imagePullPolicy": "IfNotPresent", "args": args,
		"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": map[string]any{"drop": []string{"ALL"}}},
		// No CPU limit: the benchmark measures the whole node.
		"resources":    map[string]any{"requests": map[string]string{"cpu": "100m", "memory": "640Mi"}, "limits": map[string]string{"memory": "1Gi", "ephemeral-storage": "1Gi"}},
		"volumeMounts": []any{map[string]any{"name": "scratch", "mountPath": "/scratch"}},
	}
	if server {
		container["ports"] = []any{map[string]any{"containerPort": serverPort, "protocol": "TCP"}}
	}
	return map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": name, "namespace": namespace, "labels": map[string]string{roleLabel: role, "app.kubernetes.io/managed-by": "kubephos"}},
		"spec": map[string]any{
			"nodeName": node, "restartPolicy": "Never", "activeDeadlineSeconds": 300,
			"automountServiceAccountToken": false, "enableServiceLinks": false,
			"securityContext": map[string]any{"runAsNonRoot": true, "runAsUser": 65532, "runAsGroup": 65532, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
			"containers":      []any{container},
			"volumes":         []any{map[string]any{"name": "scratch", "emptyDir": map[string]string{"sizeLimit": "1Gi"}}},
		},
	}
}

type podStatus struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Status struct {
		Phase             string `json:"phase"`
		PodIP             string `json:"podIP"`
		ContainerStatuses []struct {
			Ready bool `json:"ready"`
			State struct {
				Waiting *struct {
					Reason  string `json:"reason"`
					Message string `json:"message"`
				} `json:"waiting"`
			} `json:"state"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

// watch polls the pods of role until each is where arrived says, reporting the share of
// them that arrived, and stops at once on a pod that failed or can never start.
func watch(ctx context.Context, kubectl Kubectl, namespace, role string, count int, arrived func(podStatus) bool, current phase, progress Progress) ([]podStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, phaseTimeout)
	defer cancel()
	started := time.Now()
	for {
		output, err := kubectl(ctx, nil, "get", "pods", "--namespace", namespace, "--selector", roleLabel+"="+role, "--output", "json")
		if err == nil {
			var pods struct {
				Items []podStatus `json:"items"`
			}
			if err := json.Unmarshal(output, &pods); err != nil {
				return nil, errors.New("the benchmark pods cannot be read")
			}
			for _, item := range pods.Items {
				if item.Status.Phase == "Failed" {
					return nil, fmt.Errorf("benchmark pod %s failed%s", item.Metadata.Name, failureDetail(ctx, kubectl, namespace, item.Metadata.Name))
				}
				for _, container := range item.Status.ContainerStatuses {
					waiting := container.State.Waiting
					if waiting != nil && strings.Contains(pullReasons, waiting.Reason) {
						return nil, failure{errImagePull.Error(), fmt.Errorf("%w: %s %s", errImagePull, waiting.Reason, strings.TrimSpace(waiting.Message))}
					}
					if waiting != nil && strings.Contains(stuckReasons, waiting.Reason) {
						return nil, fmt.Errorf("benchmark pod %s cannot start: %s %s", item.Metadata.Name, waiting.Reason, strings.TrimSpace(waiting.Message))
					}
				}
			}
			ready := 0
			for _, item := range pods.Items {
				if arrived(item) {
					ready++
				}
			}
			current.report(progress, float64(ready)/float64(count), started)
			if len(pods.Items) == count && ready == count {
				return pods.Items, nil
			}
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the benchmark pods did not finish in %s", phaseTimeout)
		case <-time.After(pollInterval):
		}
	}
}

func failureDetail(ctx context.Context, kubectl Kubectl, namespace, name string) string {
	output, err := kubectl(ctx, nil, "logs", "--namespace", namespace, name, "--tail", "5")
	var failure struct {
		Error string `json:"error"`
	}
	if err == nil && json.Unmarshal(bytes.TrimSpace(lastLine(output)), &failure) == nil && failure.Error != "" {
		return ": " + failure.Error
	}
	return ""
}

// runPods starts pods and returns the output of each once they all succeeded.
func runPods(ctx context.Context, kubectl Kubectl, namespace, role string, pods []map[string]any, current phase, progress Progress) (map[string][]byte, error) {
	if _, err := kubectl(ctx, mustJSON(list(pods...)), "apply", "--filename", "-"); err != nil {
		return nil, failure{"the benchmark pods could not be created", err}
	}
	finished, err := watch(ctx, kubectl, namespace, role, len(pods), func(item podStatus) bool { return item.Status.Phase == "Succeeded" }, current, progress)
	if err != nil {
		return nil, err
	}
	outputs := map[string][]byte{}
	for _, item := range finished {
		output, err := kubectl(ctx, nil, "logs", "--namespace", namespace, item.Metadata.Name)
		if err != nil {
			return nil, failure{fmt.Sprintf("the output of benchmark pod %s could not be read", item.Metadata.Name), err}
		}
		outputs[item.Metadata.Name] = lastLine(output)
	}
	return outputs, nil
}

// startServers starts the network servers and returns their addresses once they listen.
func startServers(ctx context.Context, kubectl Kubectl, namespace string, pods []map[string]any, progress Progress) (map[string]string, error) {
	if _, err := kubectl(ctx, mustJSON(list(pods...)), "apply", "--filename", "-"); err != nil {
		return nil, failure{"the network servers could not be created", err}
	}
	running, err := watch(ctx, kubectl, namespace, "server", len(pods), func(item podStatus) bool {
		return item.Status.Phase == "Running" && item.Status.PodIP != ""
	}, servers, progress)
	if err != nil {
		return nil, err
	}
	addresses := map[string]string{}
	for _, item := range running {
		addresses[item.Metadata.Name] = item.Status.PodIP
	}
	return addresses, nil
}

func lastLine(output []byte) []byte {
	lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
	return lines[len(lines)-1]
}

func decode(output []byte, target any) error {
	var failure struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(output, &failure) == nil && failure.Error != "" {
		return errors.New(failure.Error)
	}
	if err := json.Unmarshal(output, target); err != nil {
		return errors.New("node-bench returned an unreadable result")
	}
	return nil
}
