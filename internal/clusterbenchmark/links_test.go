package clusterbenchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// memberCluster is a fake cluster of a multi cluster environment: its server listens at
// 10.0.<index>.1 on NodePort 3000<index>; its clients reach the peers in reachable.
type memberCluster struct {
	mutex     sync.Mutex
	index     int
	pods      map[string]map[string]any
	policies  []map[string]any
	services  int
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
		if items.Kind == "NetworkPolicy" {
			var policy map[string]any
			_ = json.Unmarshal(stdin, &policy)
			c.policies = append(c.policies, policy)
		}
		for _, item := range items.Items {
			switch item["kind"] {
			case "Pod":
				c.pods[item["metadata"].(map[string]any)["name"].(string)] = item
			case "Service":
				c.services++
			case "NetworkPolicy":
				c.policies = append(c.policies, item)
			}
		}
		return nil, nil
	case "get":
		switch args[1] {
		case "node":
			return []byte(fmt.Sprintf("10.0.%d.1 fd00::%d", c.index, c.index)), nil
		case "service":
			return []byte(fmt.Sprintf("3000%d", c.index)), nil
		}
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
			items = append(items, map[string]any{"metadata": map[string]string{"name": name}, "status": map[string]any{"phase": phase}})
		}
		return json.Marshal(map[string]any{"items": items})
	case "logs":
		if strings.Contains(strings.Join(args, " "), "--tail") {
			return []byte(`{"error":"could not reach 10.0.9.1:30009: i/o timeout"}`), nil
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

func TestEveryPairOfClustersIsMeasuredThroughTheNodePortOfItsNode(t *testing.T) {
	group, clusters := members(3, "10.0.1.1:30001", "10.0.2.1:30002")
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
		if !cluster.deleted || cluster.services != 1 {
			t.Fatalf("cluster %d: namespace removed %v, services %d", cluster.index, cluster.deleted, cluster.services)
		}
	}
	// The server of edge-0 lets in only the nodes of edge-1 and edge-2; its clients reach
	// only their servers.
	policy := clusters[0].policies[len(clusters[0].policies)-1]
	spec, _ := json.Marshal(policy["spec"])
	for _, part := range []string{`"cidr":"10.0.1.1/32"`, `"cidr":"10.0.2.1/32"`, `"port":30001`, `"port":30002`, `"port":5201`} {
		if !strings.Contains(string(spec), part) {
			t.Fatalf("policy %s lacks %s", spec, part)
		}
	}
	if strings.Contains(string(spec), "10.0.0.1") {
		t.Fatalf("the server lets in its own node: %s", spec)
	}
	closed, _ := json.Marshal(clusters[0].policies[0]["spec"])
	if strings.Contains(string(closed), "ingress") || strings.Contains(string(closed), "egress") {
		t.Fatalf("the namespace does not start closed: %s", closed)
	}
}

func TestAnUnreachableClusterIsReportedWithoutFailingTheOthers(t *testing.T) {
	group, _ := members(3, "10.0.1.1:30001")
	links, err := MeasureLinks(context.Background(), group, func(int, string) {})
	if err != nil {
		t.Fatal(err)
	}
	if links[0].Error != "" || links[1].Error == "" || links[2].Error == "" || links[1].LatencyMicroseconds != 0 {
		t.Fatalf("links %+v", links)
	}
}

func TestASingleClusterHasNoLinks(t *testing.T) {
	group, clusters := members(1)
	if links, err := MeasureLinks(context.Background(), group, func(int, string) {}); err != nil || links != nil || len(clusters[0].pods) != 0 {
		t.Fatalf("links %v %v", links, err)
	}
}

func TestNodeAddressesBecomeSingleHostBlocks(t *testing.T) {
	if hostCIDR("10.0.0.1") != "10.0.0.1/32" || hostCIDR("fd00::1") != "fd00::1/128" {
		t.Fatal("wrong host blocks")
	}
}

// The servers outlive the slowest measure: each server starting, then each pair.
func TestTheServersBetweenClustersListenUntilEveryPairIsMeasured(t *testing.T) {
	if got := linkLifetime(3); got != 6*phaseTimeout {
		t.Fatalf("lifetime = %s, want %s", got, 6*phaseTimeout)
	}
}
