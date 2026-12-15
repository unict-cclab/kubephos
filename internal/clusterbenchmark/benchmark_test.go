package clusterbenchmark

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTheReferenceMachineScoresFifty(t *testing.T) {
	network := referenceNetwork
	if scores := Score(referenceMachine, &network); scores != (Scores{Overall: 50, CPU: 50, Memory: 50, Disk: 50, Network: scores.Network}) || *scores.Network != 50 {
		t.Fatalf("scores: %+v", scores)
	}
	twice := Machine{CPUSingleMBps: 3000, CPUMultiMBps: 12000, MemoryCopyGBps: 20, DiskWriteMBps: 1000, DiskRandomWriteIOPS: 10000}
	if scores := Score(twice, nil); scores.Overall != 75 || scores.Network != nil {
		t.Fatalf("a machine twice as fast: %+v", scores)
	}
	if scores := Score(Machine{CPUSingleMBps: 1e9, CPUMultiMBps: 1e9, MemoryCopyGBps: 1e9, DiskWriteMBps: 1e9, DiskRandomWriteIOPS: 1e9}, &Network{ThroughputMbps: 1e9}); scores.Overall != 100 {
		t.Fatalf("scores beyond the scale: %+v", scores)
	}
	if scores := Score(Machine{}, &Network{LatencyMicroseconds: 1e9}); scores.Overall != 1 {
		t.Fatalf("scores below the scale: %+v", scores)
	}
}

// cluster is a fake kubectl: every pod applied succeeds at once and prints a measure.
type cluster struct {
	mutex    sync.Mutex
	pods     map[string]map[string]any
	applied  []string
	deleted  bool
	swept    bool
	failPod  string
	stuckPod string
	// pullMessage is why the stuck pod cannot pull its image.
	pullMessage string
}

func (c *cluster) kubectl(_ context.Context, stdin []byte, args ...string) ([]byte, error) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	switch args[0] {
	case "apply":
		var list struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(stdin, &list); err != nil {
			return nil, err
		}
		for _, item := range list.Items {
			kind := item["kind"].(string)
			c.applied = append(c.applied, kind)
			if kind == "Pod" {
				c.pods[item["metadata"].(map[string]any)["name"].(string)] = item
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
			phase := map[string]string{"server": "Running"}[role]
			if phase == "" {
				phase = "Succeeded"
			}
			status := map[string]any{"phase": phase, "podIP": "10.0.0." + name[len(name)-1:]}
			if name == c.failPod {
				status["phase"] = "Failed"
			}
			if name == c.stuckPod {
				status = map[string]any{"phase": "Pending", "containerStatuses": []any{map[string]any{"state": map[string]any{"waiting": map[string]string{"reason": "ImagePullBackOff", "message": cmp.Or(c.pullMessage, "not found")}}}}}
			}
			items = append(items, map[string]any{"metadata": map[string]string{"name": name}, "status": status})
		}
		return json.Marshal(map[string]any{"items": items})
	case "logs":
		name := args[3]
		if name == c.failPod {
			return []byte(`{"error":"no space left on device"}`), nil
		}
		if strings.HasPrefix(name, "network-") {
			return []byte("starting\n{\"throughputMbps\":5000,\"latencyMicroseconds\":200}"), nil
		}
		return []byte(`{"threads":4,"cpuSingleMBps":1500,"cpuMultiMBps":6000,"memoryCopyGBps":10,"diskWriteMBps":500,"diskRandomWriteIOPS":5000}`), nil
	case "delete":
		if strings.Join(args[2:4], " ") == "--selector "+roleLabel+"=namespace" {
			c.swept = true
		} else {
			c.deleted = true
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unexpected kubectl %v", args)
}

func newCluster() *cluster { return &cluster{pods: map[string]map[string]any{}} }

func TestEveryNodeIsMeasuredAndScoredThenTheNamespaceIsRemoved(t *testing.T) {
	fake := newCluster()
	var percents []int
	result, err := Run(context.Background(), fake.kubectl, "registry/kubephos/node-bench:v1", "kubephos-benchmark-x", []string{"a", "b", "c"}, func(percent int, _ string) { percents = append(percents, percent) })
	if err != nil {
		t.Fatal(err)
	}
	if result.Score != 50 || len(result.Nodes) != 3 || result.Threads != 12 || result.Nodes[2].Network.Peer != "a" || *result.Nodes[0].Scores.Network != 50 {
		t.Fatalf("result: %+v", result)
	}
	if !fake.swept || !fake.deleted || !slices.IsSorted(percents) || percents[0] != 0 || percents[len(percents)-1] != 100 || fake.applied[0] != "Namespace" || fake.applied[1] != "NetworkPolicy" {
		t.Fatalf("namespace removed %v, progress %v, applied %v", fake.deleted, percents, fake.applied)
	}
	machine := fake.pods["machine-0"]["spec"].(map[string]any)
	if machine["nodeName"] != "a" || machine["automountServiceAccountToken"] != false || machine["securityContext"].(map[string]any)["runAsNonRoot"] != true {
		t.Fatalf("the benchmark pod is not confined: %+v", machine)
	}
	client := fake.pods["network-1"]["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["args"]
	if fmt.Sprint(client) != "[network -peer 10.0.0.2:5201 -seconds 5]" {
		t.Fatalf("node b does not measure towards node c: %v", client)
	}
}

func TestASingleNodeIsMeasuredWithoutNetwork(t *testing.T) {
	result, err := Run(context.Background(), newCluster().kubectl, "image", "ns", []string{"only"}, func(int, string) {})
	if err != nil || result.Nodes[0].Network != nil || result.Nodes[0].Scores.Network != nil || result.Score != 50 {
		t.Fatalf("result: %+v, %v", result, err)
	}
}

func TestAFailedOrStuckPodStopsTheBenchmarkWithItsReason(t *testing.T) {
	failed := newCluster()
	failed.failPod = "machine-1"
	if _, err := Run(context.Background(), failed.kubectl, "image", "ns", []string{"a", "b"}, func(int, string) {}); err == nil || !strings.Contains(err.Error(), "no space left on device") || !failed.deleted {
		t.Fatalf("error: %v, namespace removed %v", err, failed.deleted)
	}
	stuck := newCluster()
	stuck.stuckPod = "machine-0"
	_, err := Run(context.Background(), stuck.kubectl, "registry/kubephos-dev/node-bench:v1", "ns", []string{"a"}, func(int, string) {})
	if err == nil || err.Error() != "The cluster registry does not have registry/kubephos-dev/node-bench:v1: KubePhos adds it when it creates or recreates the cluster." || !strings.Contains(Cause(err), "ImagePullBackOff not found") {
		t.Fatalf("error %v, cause %q", err, Cause(err))
	}
	stuck.pullMessage = "dial tcp 192.168.0.61:443: i/o timeout"
	if _, err := Run(context.Background(), stuck.kubectl, "registry/node-bench:v1", "ns", []string{"a"}, func(int, string) {}); err == nil || err.Error() != "The nodes cannot pull registry/node-bench:v1 from the cluster registry." {
		t.Fatalf("error: %v", err)
	}
	if _, err := Run(context.Background(), stuck.kubectl, "image", "ns", nil, func(int, string) {}); err == nil {
		t.Fatal("a cluster without nodes was measured")
	}
}

func TestNamespacesAreDNSLabelsAndFailuresKeepTheirCauseForTheLog(t *testing.T) {
	name := NewNamespace()
	if !regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`).MatchString(name) || !strings.HasPrefix(name, "kubephos-benchmark-") {
		t.Fatalf("invalid namespace %q", name)
	}
	refused := failure{"the benchmark namespace could not be created", errors.New("forbidden: User cannot create namespaces at https://10.0.0.1:6443")}
	if refused.Error() != "the benchmark namespace could not be created" || !strings.Contains(Cause(refused), "forbidden") || Cause(errors.New("other")) != "" {
		t.Fatalf("failure %q, cause %q", refused.Error(), Cause(refused))
	}
}

func TestAnUnreadableMeasureIsAnError(t *testing.T) {
	if err := decode([]byte("garbage"), &Machine{}); err == nil {
		t.Fatal("garbage was decoded")
	}
}

func TestAPhaseFillsAsItsPodsFinishOrItsUsualTimePasses(t *testing.T) {
	var got int
	report := func(percent int, _ string) { got = percent }
	machines.report(report, 0.5, time.Now())
	if got != 35 {
		t.Fatalf("half the pods done: %d", got)
	}
	machines.report(report, 0, time.Now().Add(-time.Hour))
	if got != 62 {
		t.Fatalf("a phase past its usual time must not look finished: %d", got)
	}
}
