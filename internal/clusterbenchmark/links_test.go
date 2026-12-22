package clusterbenchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// memberCluster is a fake cluster of a multi cluster environment: its server pod has the
// address 10.<index>.0.9; its clients reach the peers in reachable.
type memberCluster struct {
	mutex     sync.Mutex
	index     int
	pods      map[string]map[string]any
	policies  []map[string]any
	deleted   bool
	reachable map[string]bool
}

func (c *memberCluster) kubectl(_ context.Context, stdin []byte, args ...string) ([]byte, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	switch args[0] {
	case "apply":
		var items struct {
			Items []map[string]any `json:"items"`
			Kind  string           `json:"kind"`
		}
		if err := json.Unmarshal(stdin, &items); err != nil {
			return nil, err
		}
		for _, item := range items.Items {
			switch item["kind"] {
			case "Pod":
				c.pods[item["metadata"].(map[string]any)["name"].(string)] = item
			case "NetworkPolicy":
				c.policies = append(c.policies, item)
			}
		}
		return nil, nil
	case "get":
		role := strings.TrimPrefix(args[len(args)-3], roleLabel+"=")
		var items []map[string]any
		for name, pod := range c.pods {
			if pod["metadata"].(map[string]any)["labels"].(map[string]any)[roleLabel] != role {
				continue
			}
			phase := "Succeeded"
			if role == linkRole {
				phase = "Running"
			} else if !c.reachable[peerOf(pod)] {
				phase = "Failed"
			}
			items = append(items, map[string]any{"metadata": map[string]string{"name": name}, "status": map[string]any{"phase": phase, "podIP": fmt.Sprintf("10.%d.0.9", c.index)}})
		}
		return json.Marshal(map[string]any{"items": items})
	case "logs":
		if strings.Contains(strings.Join(args, " "), "--tail") {
			return []byte(`{"error":"could not reach 10.9.0.9:5201: i/o timeout"}`), nil
		}
		return []byte(fmt.Sprintf(`{"throughputMbps":%d,"latencyMicroseconds":%d}`, 900+c.index, 400+c.index)), nil
	case "delete":
		c.deleted = true
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected kubectl %v", args)
}

func peerOf(pod map[string]any) string {
	args := pod["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["args"].([]any)
	return args[2].(string)
}

func members(count int, reachable ...string) ([]Member, []*memberCluster) {
	var result []Member
	var clusters []*memberCluster
	for index := range count {
		cluster := &memberCluster{index: index, pods: map[string]map[string]any{}, reachable: map[string]bool{}}
		for _, peer := range reachable {
			cluster.reachable[peer] = true
		}
		clusters = append(clusters, cluster)
		result = append(result, Member{Name: fmt.Sprintf("edge-%d", index), Kubectl: cluster.kubectl, Image: "registry/node-bench:v1", Node: fmt.Sprintf("node-%d", index)})
	}
	return result, clusters
}

func TestEveryPairOfClustersIsMeasuredFromPodToPodThroughTheMesh(t *testing.T) {
	group, clusters := members(3, "10.1.0.9:5201", "10.2.0.9:5201")
	var percents []int
	links, err := MeasureLinks(context.Background(), group, func(percent int, _ string) { percents = append(percents, percent) })
	if err != nil {
		t.Fatal(err)
	}
	want := []Link{{From: "edge-0", To: "edge-1", ThroughputMbps: 900, LatencyMicroseconds: 400}, {From: "edge-0", To: "edge-2", ThroughputMbps: 900, LatencyMicroseconds: 400}, {From: "edge-1", To: "edge-2", ThroughputMbps: 901, LatencyMicroseconds: 401}}
	if fmt.Sprint(links) != fmt.Sprint(want) {
		t.Fatalf("links %+v", links)
	}
	if percents[len(percents)-1] != 100 {
		t.Fatalf("progress %v", percents)
	}
	for _, cluster := range clusters {
		if !cluster.deleted || len(cluster.policies) != 1 {
			t.Fatalf("cluster %d: namespace removed %v, policies %d", cluster.index, cluster.deleted, len(cluster.policies))
		}
	}
	// The namespace exchanges the benchmark port only, in and out.
	spec, _ := json.Marshal(clusters[0].policies[0]["spec"])
	only := `[{"ports":[{"port":5201,"protocol":"TCP"}]}]`
	if string(spec) != `{"egress":`+only+`,"ingress":`+only+`,"podSelector":{},"policyTypes":["Ingress","Egress"]}` {
		t.Fatalf("policy %s", spec)
	}
}

func TestAnUnreachableClusterIsReportedWithoutFailingTheOthers(t *testing.T) {
	group, _ := members(3, "10.1.0.9:5201")
	links, err := MeasureLinks(context.Background(), group, func(int, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if links[0].Error != "" || links[1].Error == "" || links[2].Error == "" || links[1].LatencyMicroseconds != 0 {
		t.Fatalf("links %+v", links)
	}
	// The pair keeps what its client reported, not only that it failed.
	if links[1].Error != "The clusters could not reach each other: could not reach 10.9.0.9:5201: i/o timeout" {
		t.Fatalf("reason %q", links[1].Error)
	}
}

func TestASingleClusterHasNoLinks(t *testing.T) {
	group, clusters := members(1)
	if links, err := MeasureLinks(context.Background(), group, func(int, string) {}); err != nil || links != nil || len(clusters[0].pods) != 0 {
		t.Fatalf("links %v %v", links, err)
	}
}

// The servers outlive the slowest measure: each server starting, then each pair.
func TestTheServersBetweenClustersListenUntilEveryPairIsMeasured(t *testing.T) {
	if got := linkLifetime(3); got != 6*phaseTimeout {
		t.Fatalf("lifetime = %s, want %s", got, 6*phaseTimeout)
	}
}

// A pair over a slow network takes tens of seconds: with eight clusters the servers must
// not die at the deadline of an ordinary benchmark pod, or the last pairs have no route.
func TestLinkServersOutliveEveryPair(t *testing.T) {
	list, clusters := members(8, "10.1.0.9:5201", "10.2.0.9:5201", "10.3.0.9:5201", "10.4.0.9:5201", "10.5.0.9:5201", "10.6.0.9:5201", "10.7.0.9:5201")
	links, err := MeasureLinks(t.Context(), list, func(int, string) {})
	if err != nil || len(links) != 28 {
		t.Fatalf("links=%d err=%v", len(links), err)
	}
	for _, cluster := range clusters {
		deadline := cluster.pods[linkRole]["spec"].(map[string]any)["activeDeadlineSeconds"].(float64)
		if want := linkLifetime(len(list)).Seconds(); deadline != want {
			t.Fatalf("cluster %d: the server dies after %v s, want %v", cluster.index, deadline, want)
		}
	}
}
