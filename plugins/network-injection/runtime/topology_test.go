package networkinjection

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func topologyFixture() liveProfile {
	var app applicationDeployment
	app.Metadata.OwnershipMarker = "experiment-marker"
	app.Spec.Namespace = "experiment"
	return liveProfile{Application: app, Configuration: withDefaults(Spec{Phases: []Phase{{DurationSeconds: 60, EnableLatency: true, LatencyMilliseconds: 50}, {DurationSeconds: 60, EnableBandwidth: true, BandwidthBytesPerSecond: 12500000}}}), InitialNodes: []node{{Name: "a", Zone: "edge", InternalIP: "10.0.0.1", PodCIDR: "10.42.1.0/24"}, {Name: "b", Zone: "cloud", InternalIP: "10.0.0.2", PodCIDR: "10.42.2.0/24"}}}
}
func TestTopologyUpdatesRetainClassIDsAndAllNetworkPhases(t *testing.T) {
	p := topologyFixture()
	nodes := append(slices.Clone(p.InitialNodes), node{Name: "c", Zone: "a-new-zone", InternalIP: "10.0.0.3", PodCIDR: "10.42.3.0/24"})
	if got := targetOrder("edge", p.Configuration, p.InitialNodes, nodes); !slices.Equal(got, []string{"cloud", "a-new-zone"}) {
		t.Fatal(got)
	}
	script, err := topologyScript(p, nodes[0], nodes)
	if err != nil {
		t.Fatal(err)
	}
	script = strings.ReplaceAll(script, "/tmp/kubephos-topology-filters", filepath.Join(t.TempDir(), "filters"))
	for _, phase := range []string{"-1", "0", "1"} {
		command := "host(){ printf '%s\\n' \"$*\"; }; phase=" + phase + "\n" + script
		output, err := exec.Command("/bin/sh", "-ec", command).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(output))
		}
		text := string(output)
		if !strings.Contains(text, "dst_ip 10.42.3.0/24 flowid 1:3") {
			t.Fatal("new node is unshaped", text)
		}
		if phase == "0" && !strings.Contains(text, "netem delay 50ms") {
			t.Fatal(text)
		}
		if phase == "1" && (!strings.Contains(text, "netem rate 12500000bps") || strings.Contains(text, "delay")) {
			t.Fatal("effects inherited across phases", text)
		}
		if strings.Contains(text, "qdisc del") || strings.Contains(text, " root ") {
			t.Fatal("live root replaced", text)
		}
	}
	for _, text := range []string{shapingScript(p.Configuration, "edge", []string{"cloud"}, map[string][]string{"cloud": {"10.42.2.0/24"}}), phasedShapingScript(p.Configuration, "edge", []string{"cloud"}, map[string][]string{"cloud": {"10.42.2.0/24"}})} {
		if out, err := exec.Command("/bin/sh", "-n", "-c", text).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
}

type topologyTestRunner struct {
	p          liveProfile
	state      profileState
	nodes      []node
	digests    map[string]string
	commands   []string
	created    []map[string]any
	canceled   bool
	missingAck bool
}

func newTopologyRunner() *topologyTestRunner {
	p := topologyFixture()
	r := &topologyTestRunner{p: p, nodes: append(slices.Clone(p.InitialNodes), node{Name: "c", Zone: "edge", InternalIP: "10.0.0.3", PodCIDR: "10.42.3.0/24"}), digests: map[string]string{}}
	raw, _ := json.Marshal(p)
	r.state.Metadata.Name = ProfileStateName(p.Application.Metadata.OwnershipMarker)
	r.state.Metadata.UID = "state-uid"
	r.state.Metadata.Labels = map[string]string{profileLabel: p.Application.Metadata.OwnershipMarker}
	r.state.Data = map[string]string{"profile": string(raw), "startUnix": "1700000000"}
	return r
}
func (r *topologyTestRunner) run(_ context.Context, stdin []byte, args ...string) (string, error) {
	command := strings.Join(args, " ")
	r.commands = append(r.commands, command)
	switch {
	case strings.HasPrefix(command, "get configmap -n"):
		raw, _ := json.Marshal(map[string]any{"items": []profileState{r.state}})
		return string(raw), nil
	case strings.HasPrefix(command, "get configmap "):
		if r.canceled {
			return "", nil
		}
		raw, _ := json.Marshal(r.state)
		return string(raw), nil
	case strings.HasPrefix(command, "get nodes"):
		list := []map[string]any{}
		for _, n := range r.nodes {
			list = append(list, map[string]any{"metadata": map[string]any{"name": n.Name, "labels": map[string]string{r.p.Configuration.NodeGroupLabel: n.Zone}}, "spec": map[string]string{"podCIDR": n.PodCIDR}, "status": map[string]any{"addresses": []map[string]string{{"type": "InternalIP", "address": n.InternalIP}}}})
		}
		raw, _ := json.Marshal(map[string]any{"items": list})
		return string(raw), nil
	case strings.HasPrefix(command, "apply ") || strings.HasPrefix(command, "create "):
		var value map[string]any
		if err := json.Unmarshal(stdin, &value); err != nil {
			return "", err
		}
		if value["kind"] == "DaemonSet" {
			r.created = append(r.created, value)
		} else {
			name := value["metadata"].(map[string]any)["name"].(string)
			script := value["data"].(map[string]any)["profile.sh"].(string)
			r.digests[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
		}
		return "", nil
	case strings.HasPrefix(command, "get daemonset "):
		if strings.Contains(command, "-c ") {
			return "", nil
		}
		return `{"kind":"DaemonSet"}`, nil
	case strings.HasPrefix(command, "get pods "):
		list := []map[string]any{}
		for _, n := range r.nodes {
			list = append(list, map[string]any{"metadata": map[string]string{"name": n.Name}, "spec": map[string]string{"nodeName": n.Name}, "status": map[string]any{"phase": "Running", "conditions": []map[string]string{{"type": "Ready", "status": "True"}}}})
		}
		raw, _ := json.Marshal(map[string]any{"items": list})
		return string(raw), nil
	case strings.HasPrefix(command, "exec "):
		if strings.Contains(command, "/tmp/kubephos-topology-clock") {
			return r.state.Data["startUnix"], nil
		}
		if strings.Contains(command, "/tmp/kubephos-topology-applied") {
			if r.missingAck {
				return "", errors.New("not applied")
			}
			for _, n := range r.nodes {
				if slices.Contains(args, n.Name) {
					return r.digests[resourceName("kubephos-net-"+r.p.Application.Metadata.OwnershipMarker+"-"+n.Name)], nil
				}
			}
		}
		return "", nil
	case strings.HasPrefix(command, "patch configmap "):
		return "", nil
	case strings.HasPrefix(command, "label pods "):
		return "", nil
	}
	return "", fmt.Errorf("unexpected command %s", command)
}
func TestLiveTopologyReconciliationPreservesShapersAndSharedClock(t *testing.T) {
	r := newTopologyRunner()
	// Only the newly joined node has no DaemonSet.
	run := func(ctx context.Context, stdin []byte, args ...string) (string, error) {
		if args[0] == "get" && args[1] == "daemonset" && args[2] == resourceName("kubephos-net-experiment-marker-c") {
			return "", nil
		}
		return r.run(ctx, stdin, args...)
	}
	if err := ReconcileActiveProfiles(t.Context(), run, []string{"c"}); err != nil {
		t.Fatal(err)
	}
	if len(r.created) != 1 {
		t.Fatal("existing shapers restarted", r.created)
	}
	meta := r.created[0]["metadata"].(map[string]any)
	if meta["ownerReferences"].([]any)[0].(map[string]any)["uid"] != "state-uid" {
		t.Fatal("missing cleanup ownership", meta)
	}
	labelPos, clockPos := -1, -1
	for i, c := range r.commands {
		if strings.HasPrefix(c, "label pods ") {
			labelPos = i
		}
		if strings.Contains(c, "mv /tmp/kubephos-network-start.tmp") {
			clockPos = i
			if !strings.Contains(c, "1700000000") {
				t.Fatal("clock reset", c)
			}
		}
	}
	if labelPos < 0 || clockPos < labelPos {
		t.Fatal("shared-start race protection missing", r.commands)
	}
}
func TestTopologyCleanupAndFailedAcknowledgementKeepNodesGated(t *testing.T) {
	r := newTopologyRunner()
	r.canceled = true
	if err := ReconcileActiveProfiles(t.Context(), r.run, []string{"c"}); err != nil {
		t.Fatal(err)
	}
	if len(r.digests) != 0 || len(r.created) != 0 {
		t.Fatal("profile resurrected after cleanup")
	}
	r = newTopologyRunner()
	r.missingAck = true
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := ReconcileActiveProfiles(ctx, r.run, []string{"c"}); err == nil {
		t.Fatal("missing kernel acknowledgement accepted")
	}
	for _, c := range r.commands {
		if strings.HasPrefix(c, "label pods ") {
			t.Fatal("gate opened on failed reconciliation")
		}
	}
}

func TestTopologyLeaseRetainsNewOwnerOnRelease(t *testing.T) {
	var lease topologyLease
	run := func(_ context.Context, stdin []byte, args ...string) (string, error) {
		if args[0] == "get" {
			if lease.Spec.Holder == "" {
				return "", nil
			}
			raw, _ := json.Marshal(lease)
			return string(raw), nil
		}
		if err := json.Unmarshal(stdin, &lease); err != nil {
			return "", err
		}
		return "", nil
	}
	ctx, release, err := LockTopology(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil || lease.Spec.Holder == "" {
		t.Fatal("lease not held")
	}
	lease.Spec.Holder = "another-worker"
	release()
	if lease.Spec.Holder != "another-worker" {
		t.Fatal("released another owner's lock")
	}
}

// Optional kernel test: all interfaces and tc effects live in a disposable user
// and network namespace. The normal suite remains unprivileged and portable.
func TestTopologyKernelTrafficControl(t *testing.T) {
	if os.Getenv("KUBEPHOS_TEST_NETWORK_NAMESPACE") != "1" {
		t.Skip("requires an isolated Linux network namespace")
	}
	p := topologyFixture()
	p.Configuration.NetworkInterface = "testnet"
	nodes := append(slices.Clone(p.InitialNodes), node{Name: "c", Zone: "cloud", InternalIP: "10.0.0.3", PodCIDR: "10.42.3.0/24"})
	first, err := topologyScript(p, nodes[0], nodes)
	if err != nil {
		t.Fatal(err)
	}
	second, err := topologyScript(p, nodes[0], p.InitialNodes)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first = strings.ReplaceAll(first, "/tmp/kubephos-topology-filters", filepath.Join(dir, "filters"))
	second = strings.ReplaceAll(second, "/tmp/kubephos-topology-filters", filepath.Join(dir, "filters"))
	command := `set -eu
ip link add testnet type dummy
ip link set testnet up
host(){ "$@"; }
tc qdisc add dev testnet root handle 1: prio bands 16 priomap 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0
phase=0
` + first + `
tc qdisc show dev testnet | grep -q 'delay 50ms'
tc filter show dev testnet parent 1:0 | grep -q '10.42.3.0/24'
phase=1
` + first + `
tc qdisc show dev testnet | grep -q 'rate 100Mbit'
` + second + `
if tc filter show dev testnet parent 1:0 | grep -q '10.42.3.0/24'; then exit 1; fi
tc filter show dev testnet parent 1:0 | grep -q '10.42.2.0/24'
`
	output, err := exec.Command("unshare", "--user", "--map-root-user", "--net", "/bin/sh", "-ec", command).CombinedOutput()
	if err != nil {
		t.Fatalf("isolated tc regression: %v\n%s", err, output)
	}
}
