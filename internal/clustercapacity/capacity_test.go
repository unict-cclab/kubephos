package clustercapacity

import (
	"testing"
)

func TestQuantitiesAreReadAsKubernetesDoes(t *testing.T) {
	for value, want := range map[string]int64{"250m": 250, "1": 1000, "1.5": 1500, "0.1": 100, "100u": 1, "2000000n": 2} {
		if got, err := ParseCPU(value); err != nil || got != want {
			t.Errorf("CPU %s = %d %v, want %d", value, got, err, want)
		}
	}
	for value, want := range map[string]int64{"128Mi": 128 << 20, "1Gi": 1 << 30, "1G": 1e9, "500k": 500e3, "1e3": 1000, "1024": 1024, "1.5Gi": 3 << 29} {
		if got, err := ParseMemory(value); err != nil || got != want {
			t.Errorf("memory %s = %d %v, want %d", value, got, err, want)
		}
	}
	for _, value := range []string{"", "abc", "-1", "1Zi"} {
		if _, err := ParseMemory(value); err == nil {
			t.Errorf("%q was read", value)
		}
	}
}

const nodesJSON = `{"items":[
 {"metadata":{"name":"app-1","labels":{"kubephos.dev/role":"application"}},"spec":{},"status":{"allocatable":{"cpu":"2","memory":"4Gi","pods":"110"},"conditions":[{"type":"Ready","status":"True"}]}},
 {"metadata":{"name":"app-2","labels":{"kubephos.dev/role":"application"}},"spec":{},"status":{"allocatable":{"cpu":"2","memory":"4Gi","pods":"110"},"conditions":[{"type":"Ready","status":"True"}]}},
 {"metadata":{"name":"cordoned","labels":{"kubephos.dev/role":"application"}},"spec":{"unschedulable":true},"status":{"allocatable":{"cpu":"8","memory":"16Gi"},"conditions":[{"type":"Ready","status":"True"}]}},
 {"metadata":{"name":"control","labels":{"kubephos.dev/role":"control-plane"}},"spec":{"taints":[{"effect":"NoSchedule"}]},"status":{"allocatable":{"cpu":"4","memory":"8Gi"},"conditions":[{"type":"Ready","status":"True"}]}}]}`

const podsJSON = `{"items":[
 {"spec":{"nodeName":"app-1","containers":[{"resources":{"requests":{"cpu":"500m","memory":"1Gi"}}},{"resources":{"limits":{"cpu":"250m","memory":"256Mi"}}}]}},
 {"spec":{"nodeName":"app-2","initContainers":[{"resources":{"requests":{"cpu":"1","memory":"128Mi"}}}],"containers":[{"resources":{"requests":{"cpu":"100m","memory":"128Mi"}}}]}},
 {"spec":{"containers":[{"resources":{"requests":{"cpu":"4"}}}]}}]}`

func TestNodesKeepWhatTheirPodsRequest(t *testing.T) {
	nodes, err := Nodes([]byte(nodesJSON), []byte(podsJSON))
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Node{}
	for _, node := range nodes {
		byName[node.Name] = node
	}
	if first := byName["app-1"]; first.Requested != (Resources{CPU: 750, Memory: 1<<30 + 256<<20}) || first.Free.CPU != 1250 || first.Pods != 1 || first.MaxPods != 110 || !first.Usable() {
		t.Fatalf("app-1: %+v", first)
	}
	if second := byName["app-2"]; second.Requested != (Resources{CPU: 1000, Memory: 128 << 20}) {
		t.Fatalf("an init container was not counted as Kubernetes does: %+v", second)
	}
	if byName["cordoned"].Usable() || byName["control"].Usable() || byName["control"].Schedulable {
		t.Fatal("a cordoned or tainted node was counted for applications")
	}
}

const manifest = `apiVersion: apps/v1
kind: Deployment
metadata: {name: frontend}
spec:
  replicas: 2
  template:
    spec:
      containers:
      - resources: {requests: {cpu: 400m, memory: 512Mi}}
---
apiVersion: apps/v1
kind: DaemonSet
metadata: {name: agent}
spec:
  template:
    spec:
      containers:
      - resources: {requests: {cpu: 50m, memory: 64Mi}}
---
apiVersion: v1
kind: Service
metadata: {name: frontend}
---
apiVersion: apps/v1
kind: StatefulSet
metadata: {name: cache}
spec:
  template:
    spec:
      containers:
      - resources: {limits: {cpu: "1", memory: 1Gi}}
`

func TestTheApplicationIsPlacedOnTheApplicationNodesWithRoomToSpare(t *testing.T) {
	nodes, _ := Nodes([]byte(nodesJSON), []byte(podsJSON))
	workloads, err := Demand(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if len(workloads) != 3 || workloads[0].Replicas != 2 || !workloads[1].PerNode || workloads[2].Pod != (Resources{CPU: 1000, Memory: 1 << 30}) {
		t.Fatalf("workloads: %+v", workloads)
	}
	placement := Place(nodes, workloads)
	if !placement.Fits || placement.Pods != 5 || placement.Requested.CPU != 1900 || placement.Copies != 1 {
		t.Fatalf("placement: %+v", placement)
	}
	if left := placement.After["app-1"].CPU + placement.After["app-2"].CPU; left != 1250+1000-1900 {
		t.Fatalf("left after placement: %+v", placement.After)
	}
	if _, cordoned := placement.After["cordoned"]; cordoned {
		t.Fatal("the application was placed on a cordoned node")
	}
}

func TestDaemonSetsComeFirstAndFragmentationIsCounted(t *testing.T) {
	nodes, _ := Nodes([]byte(nodesJSON), []byte(podsJSON))
	// 2100m fit in the 2250m left altogether, but no node keeps room for the last pod.
	workloads := []Workload{
		{Kind: "Deployment", Name: "frontend", Replicas: 2, Pod: Resources{CPU: 500}},
		{Kind: "StatefulSet", Name: "cache", Replicas: 1, Pod: Resources{CPU: 1000}},
		{Kind: "DaemonSet", Name: "agent", PerNode: true, Replicas: 1, Pod: Resources{CPU: 50}},
	}
	if placement := Place(nodes, workloads); placement.Fits || len(placement.Unplaced) != 1 || placement.Unplaced[0].Name != "frontend" {
		t.Fatalf("placement: %+v", placement)
	}
}

func TestAnApplicationTooLargeForEveryNodeDoesNotFit(t *testing.T) {
	nodes, _ := Nodes([]byte(nodesJSON), []byte(podsJSON))
	workloads := []Workload{{Kind: "Deployment", Name: "big", Replicas: 1, Pod: Resources{CPU: 1500, Memory: 1 << 20}}}
	placement := Place(nodes, workloads)
	if placement.Fits || len(placement.Unplaced) != 1 || placement.Unplaced[0].Name != "big" || placement.Copies != 0 {
		t.Fatalf("placement: %+v", placement)
	}
	if placement := Place(nil, workloads); placement.Fits {
		t.Fatal("an application fits on a cluster without application nodes")
	}
}

func TestSmallApplicationsFitSeveralTimes(t *testing.T) {
	nodes, _ := Nodes([]byte(nodesJSON), []byte(`{"items":[]}`))
	placement := Place(nodes, []Workload{{Kind: "Deployment", Name: "tiny", Replicas: 1, Pod: Resources{CPU: 500, Memory: 1 << 30}}})
	if !placement.Fits || placement.Copies != 8 {
		t.Fatalf("copies: %d", placement.Copies)
	}
}
