package mesh

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

type latencyTestRunner struct {
	manifests map[string]string
	commands  []string
}

func (r *latencyTestRunner) Run(context.Context, map[string]string, ...string) (string, error) {
	return "", nil
}

func (r *latencyTestRunner) Kubectl(_ context.Context, config string, stdin []byte, args ...string) (string, error) {
	r.commands = append(r.commands, config+": "+strings.Join(args, " "))
	if len(stdin) > 0 {
		r.manifests[config] = string(stdin)
	}
	if strings.HasPrefix(strings.Join(args, " "), "get nodes") {
		return fmt.Sprintf(`{"items":[{"status":{"addresses":[{"type":"Hostname","address":"x"},{"type":"InternalIP","address":"192.0.2.%[1]s2"}]}},{"status":{"addresses":[{"type":"InternalIP","address":"192.0.2.%[1]s1"}]}}]}`, strings.TrimPrefix(config, "config-")), nil
	}
	return "", nil
}

func latencySpec(latency ...Latency) (Spec, map[string]string) {
	spec, configs := Spec{Name: "fleet", Latency: latency}, map[string]string{}
	for index := 1; index <= 3; index++ {
		name := fmt.Sprintf("cluster-%d", index)
		spec.Members = append(spec.Members, Member{Name: name, ClusterID: index})
		configs[name] = fmt.Sprintf("config-%d", index)
	}
	return spec, configs
}

func manifestScript(t *testing.T, manifest string) string {
	t.Helper()
	var value struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct{ Command []string }
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(manifest), &value); err != nil {
		t.Fatal(err)
	}
	return value.Spec.Template.Spec.Containers[0].Command[2]
}

func TestLatencyDelaysOnlyTheTunnelToEachCluster(t *testing.T) {
	spec, configs := latencySpec(Latency{Clusters: []string{"cluster-1", "cluster-2"}, DelayMilliseconds: 3.5}, Latency{Clusters: []string{"cluster-3", "cluster-1"}, DelayMilliseconds: 15.05})
	runner := &latencyTestRunner{manifests: map[string]string{}}
	if err := configureMeshLatency(context.Background(), runner, spec, configs); err != nil {
		t.Fatal(err)
	}
	first := manifestScript(t, runner.manifests["config-1"])
	for _, want := range []string{
		"root handle 9: prio bands 3 ", "parent 9:1 handle 11: fq_codel",
		"parent 9:2 handle 12: netem delay 3.500ms", "parent 9:3 handle 13: netem delay 15.050ms",
		"match ip protocol 17 0xff match ip dport 8472 0xffff match ip dst 192.0.2.21/32 flowid 9:2",
		"match ip dst 192.0.2.22/32 flowid 9:2", "match ip dst 192.0.2.31/32 flowid 9:3", "ip -o route get 192.0.2.21",
	} {
		if !strings.Contains(first, want) {
			t.Errorf("script without %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, "cilium_vxlan") || strings.Contains(first, "192.0.2.11") {
		t.Errorf("the script shapes the overlay interface or its own cluster:\n%s", first)
	}
	// Both sides delay the same link; the second cluster has no latency towards the third.
	second := manifestScript(t, runner.manifests["config-2"])
	if !strings.Contains(second, "prio bands 2 ") || !strings.Contains(second, "netem delay 3.500ms") || strings.Contains(second, "15.050") {
		t.Errorf("second cluster:\n%s", second)
	}
}

func TestClustersWithoutLatencyLoseTheirShaper(t *testing.T) {
	spec, configs := latencySpec(Latency{Clusters: []string{"cluster-1", "cluster-2"}, DelayMilliseconds: 5})
	runner := &latencyTestRunner{manifests: map[string]string{}}
	if err := configureMeshLatency(context.Background(), runner, spec, configs); err != nil {
		t.Fatal(err)
	}
	log := strings.Join(runner.commands, "\n")
	if runner.manifests["config-3"] != "" || !strings.Contains(log, "config-3: delete daemonset kubephos-mesh-latency -n kube-system --ignore-not-found") || strings.Contains(log, "config-1: delete") {
		t.Fatalf("commands:\n%s", log)
	}
}

func TestQueuesAreNumberedAsTcReadsThem(t *testing.T) {
	clusters := []delayedCluster{}
	for index := range 9 {
		clusters = append(clusters, delayedCluster{name: fmt.Sprint(index), delay: 1, addresses: []string{"192.0.2.1"}})
	}
	if script := latencyScript(clusters); !strings.Contains(script, "parent 9:a handle 1a: netem") || strings.Contains(script, "parent 9:10 ") {
		t.Fatalf("the tenth band is not hexadecimal:\n%s", script)
	}
}

func TestLatencyNeedsTwoClustersOfTheMesh(t *testing.T) {
	for name, latency := range map[string][]Latency{
		"unknown cluster": {{Clusters: []string{"cluster-1", "other"}, DelayMilliseconds: 1}},
		"itself":          {{Clusters: []string{"cluster-1", "cluster-1"}, DelayMilliseconds: 1}},
		"one cluster":     {{Clusters: []string{"cluster-1"}, DelayMilliseconds: 1}},
		"no delay":        {{Clusters: []string{"cluster-1", "cluster-2"}}},
		"too long":        {{Clusters: []string{"cluster-1", "cluster-2"}, DelayMilliseconds: 5001}},
		"twice":           {{Clusters: []string{"cluster-1", "cluster-2"}, DelayMilliseconds: 1}, {Clusters: []string{"cluster-2", "cluster-1"}, DelayMilliseconds: 2}},
	} {
		spec, _ := latencySpec(latency...)
		if err := validateLatency(spec); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
