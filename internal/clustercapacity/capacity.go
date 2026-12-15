// Package clustercapacity tells whether an application fits on the application nodes of a
// cluster: what each node has left after the CPU and memory its pods request, what the
// pods of the application request, and where the scheduler could place them.
package clustercapacity

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
)

// ApplicationRole marks the nodes that run applications.
const ApplicationRole = "application"

// maxCopies bounds how many copies of an application the check tries to place.
const maxCopies = 100

// Resources are CPU in millicores and memory in bytes.
type Resources struct {
	CPU    int64 `json:"cpu"`
	Memory int64 `json:"memory"`
}

func (r Resources) add(other Resources) Resources {
	return Resources{CPU: r.CPU + other.CPU, Memory: r.Memory + other.Memory}
}

func (r Resources) sub(other Resources) Resources {
	return Resources{CPU: r.CPU - other.CPU, Memory: r.Memory - other.Memory}
}

func (r Resources) fits(request Resources) bool {
	return request.CPU <= r.CPU && request.Memory <= r.Memory
}

// Node is what a node can give to new pods.
type Node struct {
	Name        string    `json:"name"`
	Role        string    `json:"role"`
	Ready       bool      `json:"ready"`
	Schedulable bool      `json:"schedulable"`
	Allocatable Resources `json:"allocatable"`
	Requested   Resources `json:"requested"`
	Free        Resources `json:"free"`
	Pods        int       `json:"pods"`
	MaxPods     int       `json:"maxPods"`
}

// Usable reports whether the scheduler places application pods on the node.
func (n Node) Usable() bool {
	return n.Role == ApplicationRole && n.Ready && n.Schedulable
}

// Workload is one controller of an application and the pods it asks for.
type Workload struct {
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Replicas int       `json:"replicas"`
	PerNode  bool      `json:"perNode,omitempty"`
	Pod      Resources `json:"pod"`
}

// Placement is the outcome of placing an application.
type Placement struct {
	Pods      int        `json:"pods"`
	Requested Resources  `json:"requested"`
	Fits      bool       `json:"fits"`
	Unplaced  []Workload `json:"unplaced,omitempty"`
	// Copies is how many complete copies of the application fit at once, up to maxCopies.
	Copies int `json:"copies"`
	// After is what each application node has left once the application is placed.
	After map[string]Resources `json:"after"`
}

// Read lists the nodes of a cluster with what they have left.
func Read(ctx context.Context, kubeconfig string) ([]Node, error) {
	nodes, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "get", "nodes", "--output", "json")
	if err != nil {
		return nil, errors.New("the nodes of the cluster cannot be read")
	}
	pods, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "get", "pods", "--all-namespaces", "--field-selector", "status.phase!=Succeeded,status.phase!=Failed", "--output", "json")
	if err != nil {
		return nil, errors.New("the pods of the cluster cannot be read")
	}
	return Nodes(nodes, pods)
}

type podSpec struct {
	NodeName       string      `json:"nodeName" yaml:"nodeName"`
	Containers     []container `json:"containers" yaml:"containers"`
	InitContainers []container `json:"initContainers" yaml:"initContainers"`
	Overhead       quantities  `json:"overhead" yaml:"overhead"`
}

type container struct {
	RestartPolicy string `json:"restartPolicy" yaml:"restartPolicy"`
	Resources     struct {
		Requests quantities `json:"requests" yaml:"requests"`
		Limits   quantities `json:"limits" yaml:"limits"`
	} `json:"resources" yaml:"resources"`
}

type quantities map[string]any

func (values quantities) resources() (Resources, error) {
	var result Resources
	var err error
	if value, ok := values["cpu"]; ok {
		if result.CPU, err = ParseCPU(fmt.Sprint(value)); err != nil {
			return Resources{}, err
		}
	}
	if value, ok := values["memory"]; ok {
		if result.Memory, err = ParseMemory(fmt.Sprint(value)); err != nil {
			return Resources{}, err
		}
	}
	return result, nil
}

// requests is what a container asks the scheduler for: its requests, or its limits when
// it sets no request, as Kubernetes does.
func (c container) requests() (Resources, error) {
	requested, err := c.Resources.Requests.resources()
	if err != nil {
		return Resources{}, err
	}
	limited, err := c.Resources.Limits.resources()
	if err != nil {
		return Resources{}, err
	}
	if _, ok := c.Resources.Requests["cpu"]; !ok {
		requested.CPU = limited.CPU
	}
	if _, ok := c.Resources.Requests["memory"]; !ok {
		requested.Memory = limited.Memory
	}
	return requested, nil
}

// requests is what a pod asks the scheduler for: its containers and sidecars together, or
// its largest init container if larger, plus its overhead.
func (spec podSpec) requests() (Resources, error) {
	var running, initial Resources
	for _, item := range spec.InitContainers {
		value, err := item.requests()
		if err != nil {
			return Resources{}, err
		}
		if item.RestartPolicy == "Always" {
			running = running.add(value)
			continue
		}
		initial = Resources{CPU: max(initial.CPU, running.CPU+value.CPU), Memory: max(initial.Memory, running.Memory+value.Memory)}
	}
	for _, item := range spec.Containers {
		value, err := item.requests()
		if err != nil {
			return Resources{}, err
		}
		running = running.add(value)
	}
	overhead, err := spec.Overhead.resources()
	if err != nil {
		return Resources{}, err
	}
	return Resources{CPU: max(running.CPU, initial.CPU), Memory: max(running.Memory, initial.Memory)}.add(overhead), nil
}

// Nodes reads `kubectl get nodes` and `kubectl get pods` of the running pods, as JSON.
func Nodes(nodesJSON, podsJSON []byte) ([]Node, error) {
	var nodes struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Unschedulable bool `json:"unschedulable"`
				Taints        []struct {
					Effect string `json:"effect"`
				} `json:"taints"`
			} `json:"spec"`
			Status struct {
				Allocatable map[string]any `json:"allocatable"`
				Conditions  []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(nodesJSON, &nodes); err != nil {
		return nil, errors.New("the nodes of the cluster cannot be read")
	}
	var pods struct {
		Items []struct {
			Spec podSpec `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal(podsJSON, &pods); err != nil {
		return nil, errors.New("the pods of the cluster cannot be read")
	}
	requested, counted := map[string]Resources{}, map[string]int{}
	for _, pod := range pods.Items {
		if pod.Spec.NodeName == "" {
			continue
		}
		value, err := pod.Spec.requests()
		if err != nil {
			return nil, err
		}
		requested[pod.Spec.NodeName] = requested[pod.Spec.NodeName].add(value)
		counted[pod.Spec.NodeName]++
	}
	result := make([]Node, 0, len(nodes.Items))
	for _, item := range nodes.Items {
		allocatable, err := quantities(item.Status.Allocatable).resources()
		if err != nil {
			return nil, err
		}
		maxPods := 0
		_, _ = fmt.Sscan(fmt.Sprint(item.Status.Allocatable["pods"]), &maxPods)
		node := Node{Name: item.Metadata.Name, Role: item.Metadata.Labels["kubephos.dev/role"], Schedulable: !item.Spec.Unschedulable, Allocatable: allocatable, Requested: requested[item.Metadata.Name], Pods: counted[item.Metadata.Name], MaxPods: maxPods}
		for _, taint := range item.Spec.Taints {
			if taint.Effect == "NoSchedule" || taint.Effect == "NoExecute" {
				node.Schedulable = false
			}
		}
		for _, condition := range item.Status.Conditions {
			if condition.Type == "Ready" {
				node.Ready = condition.Status == "True"
			}
		}
		node.Free = node.Allocatable.sub(node.Requested)
		result = append(result, node)
	}
	slices.SortFunc(result, func(a, b Node) int { return cmp.Compare(a.Name, b.Name) })
	return result, nil
}

// Demand reads the workloads of a rendered application manifest.
func Demand(manifest string) ([]Workload, error) {
	decoder := yaml.NewDecoder(strings.NewReader(manifest))
	var workloads []Workload
	for {
		var document struct {
			Kind     string `yaml:"kind"`
			Metadata struct {
				Name string `yaml:"name"`
			} `yaml:"metadata"`
			Spec struct {
				Replicas    *int `yaml:"replicas"`
				Parallelism *int `yaml:"parallelism"`
				Template    struct {
					Spec podSpec `yaml:"spec"`
				} `yaml:"template"`
				podSpec `yaml:",inline"`
			} `yaml:"spec"`
		}
		err := decoder.Decode(&document)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the application manifest cannot be read: %w", err)
		}
		workload := Workload{Kind: document.Kind, Name: document.Metadata.Name, Replicas: 1}
		spec := document.Spec.Template.Spec
		switch document.Kind {
		case "Deployment", "StatefulSet", "ReplicaSet":
			if document.Spec.Replicas != nil {
				workload.Replicas = *document.Spec.Replicas
			}
		case "Job":
			if document.Spec.Parallelism != nil {
				workload.Replicas = *document.Spec.Parallelism
			}
		case "DaemonSet":
			workload.PerNode = true
		case "Pod":
			spec = document.Spec.podSpec
		default:
			continue
		}
		if workload.Pod, err = spec.requests(); err != nil {
			return nil, fmt.Errorf("%s %s: %w", document.Kind, document.Metadata.Name, err)
		}
		workloads = append(workloads, workload)
	}
	return workloads, nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// Place puts the pods of an application on the application nodes: those of DaemonSets on
// every node, then the others from the largest, each on the node with the most room; and
// counts how many complete copies fit.
func Place(nodes []Node, workloads []Workload) Placement {
	free := map[string]Resources{}
	var names []string
	for _, node := range nodes {
		if node.Usable() {
			free[node.Name] = node.Free
			names = append(names, node.Name)
		}
	}
	result := Placement{After: free}
	var pods []Workload
	for _, workload := range workloads {
		count := workload.Replicas
		if workload.PerNode {
			count = len(names)
		}
		result.Pods += count
		result.Requested = result.Requested.add(Resources{CPU: workload.Pod.CPU * int64(count), Memory: workload.Pod.Memory * int64(count)})
		if workload.PerNode {
			// One entry places a pod on every node.
			count = 1
		}
		for range count {
			pods = append(pods, workload)
		}
	}
	// A DaemonSet has a pod on every node before the scheduler places the others.
	slices.SortStableFunc(pods, func(a, b Workload) int {
		return cmp.Or(compareBool(b.PerNode, a.PerNode), cmp.Compare(b.Pod.CPU, a.Pod.CPU), cmp.Compare(b.Pod.Memory, a.Pod.Memory))
	})
	place := func(room map[string]Resources) (map[string]Resources, []Workload) {
		next := map[string]Resources{}
		for name, value := range room {
			next[name] = value
		}
		var unplaced []Workload
		for _, pod := range pods {
			if pod.PerNode {
				for _, name := range names {
					if !next[name].fits(pod.Pod) {
						unplaced = append(unplaced, pod)
						break
					}
					next[name] = next[name].sub(pod.Pod)
				}
				continue
			}
			best := ""
			for _, name := range names {
				if next[name].fits(pod.Pod) && (best == "" || next[name].CPU > next[best].CPU) {
					best = name
				}
			}
			if best == "" {
				unplaced = append(unplaced, pod)
				continue
			}
			next[best] = next[best].sub(pod.Pod)
		}
		return next, unplaced
	}
	after, unplaced := place(free)
	result.Fits = len(names) > 0 && len(unplaced) == 0
	result.Unplaced = unplaced
	if result.Fits {
		result.After = after
		room := after
		for result.Copies = 1; result.Copies < maxCopies && len(pods) > 0; result.Copies++ {
			next, failed := place(room)
			if len(failed) > 0 {
				break
			}
			room = next
		}
	}
	return result
}
