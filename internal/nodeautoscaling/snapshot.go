package nodeautoscaling

import (
	"encoding/json"
	"errors"
	"kubephos.dev/kubephos/internal/clustercapacity"
)

// SnapshotFromKubernetes keeps only application nodes of the selected pool, and counts
// every live non-DaemonSet pod as a workload, including unmanaged and system pods.
func SnapshotFromKubernetes(nodesRaw, podsRaw []byte, cluster, pool string) (Snapshot, error) {
	var nodes struct {
		Items []struct {
			Metadata struct {
				Name            string
				ResourceVersion string
				Annotations     map[string]string
				Labels          map[string]string
			}
			Spec   struct{ Unschedulable bool }
			Status struct {
				Conditions []struct{ Type, Status string }
			}
		}
	}
	var pods struct {
		Items []struct {
			Metadata struct {
				Name, Namespace string
				OwnerReferences []struct{ Kind string }
				Annotations     map[string]string
			}
			Spec struct {
				NodeName     string
				NodeSelector map[string]string
			}
			Status struct {
				Phase      string
				Conditions []struct{ Type, Status, Reason string }
			}
		}
	}
	if json.Unmarshal(nodesRaw, &nodes) != nil || json.Unmarshal(podsRaw, &pods) != nil {
		return Snapshot{}, errors.New("Could not read cluster node and pod data.")
	}
	result := Snapshot{APIVersion: "kubephos.dev/v1alpha1", Cluster: cluster, Pool: pool, Nodes: []Node{}, PendingPods: []PendingPod{}}
	for _, n := range nodes.Items {
		if n.Metadata.Labels["kubephos.dev/role"] != "application" || n.Metadata.Labels["kubephos.dev/pool"] != pool {
			continue
		}
		node := Node{ResourceVersion: n.Metadata.ResourceVersion, Annotations: n.Metadata.Annotations, Name: n.Metadata.Name, Labels: n.Metadata.Labels, Unschedulable: n.Spec.Unschedulable}
		for _, c := range n.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				node.Ready = true
			}
		}
		result.Nodes = append(result.Nodes, node)
	}
	for _, p := range pods.Items {
		if p.Status.Phase == "Succeeded" || p.Status.Phase == "Failed" {
			continue
		}
		if p.Spec.NodeName == "" {
			pending := PendingPod{Name: p.Metadata.Name, Namespace: p.Metadata.Namespace, NodeSelector: p.Spec.NodeSelector}
			for _, c := range p.Status.Conditions {
				if c.Type == "PodScheduled" && c.Status == "False" && c.Reason == "Unschedulable" {
					pending.Unschedulable = true
				}
			}
			if pending.Unschedulable {
				result.PendingPods = append(result.PendingPods, pending)
			}
			continue
		}
		daemon := false
		for _, owner := range p.Metadata.OwnerReferences {
			if owner.Kind == "DaemonSet" {
				daemon = true
			}
		}
		if daemon {
			continue
		}
		for i := range result.Nodes {
			if result.Nodes[i].Name == p.Spec.NodeName {
				result.Nodes[i].WorkloadPods++
			}
		}
	}
	result.CurrentNodes = len(result.Nodes)
	capacities, err := clustercapacity.Nodes(nodesRaw, podsRaw)
	if err != nil {
		return Snapshot{}, errors.New("Could not read node resource requests.")
	}
	for i := range result.Nodes {
		for _, node := range capacities {
			if result.Nodes[i].Name == node.Name {
				result.Nodes[i].Allocatable = node.Allocatable
				result.Nodes[i].Requested = node.Requested
			}
		}
	}
	return result, nil
}
