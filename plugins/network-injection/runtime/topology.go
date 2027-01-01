package networkinjection

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strings"
	"time"
)

const topologyPath = "/var/run/kubephos-topology/profile.sh"
const profileClockPath = "/var/run/kubephos-profile/startUnix"

// ProfileStateName identifies a live network profile, independently of its nodes.
func ProfileStateName(marker string) string { return resourceName("kubephos-netstate-" + marker) }

type liveProfile struct {
	Application   applicationDeployment `json:"application"`
	Configuration Spec                  `json:"configuration"`
	InitialNodes  []node                `json:"initialNodes"`
}

type profileState struct {
	Metadata struct {
		Name              string            `json:"name"`
		UID               string            `json:"uid"`
		Labels            map[string]string `json:"labels"`
		DeletionTimestamp *string           `json:"deletionTimestamp"`
	} `json:"metadata"`
	Data map[string]string `json:"data"`
}

func profileStateManifest(application applicationDeployment, nodes []node, spec Spec) []byte {
	config, _ := json.Marshal(liveProfile{application, spec, nodes})
	raw, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": ProfileStateName(application.Metadata.OwnershipMarker), "namespace": chaosNS, "labels": map[string]string{profileLabel: application.Metadata.OwnershipMarker, "app.kubernetes.io/managed-by": "kubephos"}}, "data": map[string]string{"profile": string(config), "startUnix": ""}})
	return raw
}

// An optional projected script updates classifiers in place. The original
// shaper remains unchanged until a topology reconciliation is requested.
// ConfigMap updates never restart the pod or reset its experiment clock.
func topologyHook() string {
	return `refresh_topology() {
 if test -s ` + topologyPath + `; then
  if ! cmp -s ` + topologyPath + ` /tmp/topology.next; then
   cp ` + topologyPath + ` /tmp/topology.next
   topology_hash=$(sha256sum /tmp/topology.next | cut -d ' ' -f1)
  fi
  next="$topology_hash"
  if test "$next:$phase:${start:-0}" != "${topology_applied:-}"; then
   . /tmp/topology.next
   topology_applied="$next:$phase:${start:-0}"
   printf '%s' "$next" > /tmp/kubephos-topology-applied
   printf '%s' "${start:-0}" > /tmp/kubephos-topology-clock
  fi
 fi
}
`
}

// targetOrder preserves existing class IDs when a previously empty zone gains
// a node. New target zones are appended, never inserted into the old classes.
func targetOrder(source string, spec Spec, initial, current []node) []string {
	zones := map[string]bool{}
	for _, n := range initial {
		zones[n.Zone] = true
	}
	for z := range spec.ClusterNetworks {
		zones[z] = true
	}
	result := []string{}
	for z := range zones {
		if z != source && anyPhaseLink(spec, source, z) {
			result = append(result, z)
		}
	}
	sort.Strings(result)
	added := []string{}
	for _, n := range current {
		if !zones[n.Zone] && n.Zone != source && anyPhaseLink(spec, source, n.Zone) {
			zones[n.Zone] = true
			added = append(added, n.Zone)
		}
	}
	sort.Strings(added)
	return append(result, added...)
}

func topologyScript(profile liveProfile, source node, nodes []node) (string, error) {
	spec := profile.Configuration
	targets := targetOrder(source.Zone, spec, profile.InitialNodes, nodes)
	if len(targets) > 15 {
		return "", errors.New("Network shaping supports at most 15 destination zones.")
	}
	networks := map[string][]string{}
	for z, cidr := range spec.ClusterNetworks {
		networks[z] = append(networks[z], cidr)
	}
	for _, n := range nodes {
		cidr := n.PodCIDR
		if spec.HostNetwork {
			cidr = n.InternalIP + "/32"
		}
		networks[n.Zone] = append(networks[n.Zone], cidr)
	}
	var out strings.Builder
	out.WriteString("case \"$phase\" in\n")
	phases := profile.Configuration.Phases
	if len(phases) == 0 {
		phases = []Phase{{EnableLatency: spec.EnableLatency, LatencyMilliseconds: spec.LatencyMilliseconds, JitterMilliseconds: spec.JitterMilliseconds, CorrelationPercent: spec.CorrelationPercent, EnableBandwidth: spec.EnableBandwidth, BandwidthBytesPerSecond: spec.BandwidthBytesPerSecond, EnablePacketLoss: spec.EnablePacketLoss, PacketLossPercent: spec.PacketLossPercent, LinkOverrides: spec.LinkOverrides}}
	}
	all := append([]Phase{{}}, phases...)
	for i, p := range all {
		fmt.Fprintf(&out, "%d)\n", i-1)
		for index, zone := range targets {
			fmt.Fprintf(&out, "host tc qdisc replace dev %s parent 1:%d handle %d: netem%s\n", spec.NetworkInterface, index+2, (index+2)*10, netemArguments(effective(phaseSpec(spec, p), source.Zone, zone)))
		}
		out.WriteString(";;\n")
	}
	out.WriteString("esac\n")
	// Flower handles are stable per IPv4 network and target class. New filters
	// precede the original u32 rules, so old rules need not be flushed mid-run.
	filters := []string{}
	for index, zone := range targets {
		sort.Strings(networks[zone])
		for _, cidr := range slices.Compact(networks[zone]) {
			ip, _, err := net.ParseCIDR(cidr)
			if err != nil || ip.To4() == nil {
				return "", errors.New("Invalid IPv4 destination in network topology.")
			}
			handle := binary.BigEndian.Uint32(ip.To4())
			if handle == 0 {
				handle = 1
			}
			filters = append(filters, fmt.Sprintf("0x%x", handle))
			fmt.Fprintf(&out, "host tc filter replace dev %s protocol ip parent 1:0 prio 2 handle 0x%x flower dst_ip %s flowid 1:%d\n", spec.NetworkInterface, handle, cidr, index+2)
		}
	}
	out.WriteString("cat > /tmp/kubephos-topology-filters.next <<'KUBEPHOS_FILTERS'\n" + strings.Join(filters, "\n") + "\nKUBEPHOS_FILTERS\n")
	out.WriteString("if test -f /tmp/kubephos-topology-filters; then\n while read -r old; do\n  test -n \"$old\" || continue\n  if ! grep -Fxq \"$old\" /tmp/kubephos-topology-filters.next; then\n   host tc filter del dev " + spec.NetworkInterface + " protocol ip parent 1:0 prio 2 handle \"$old\" flower\n  fi\n done < /tmp/kubephos-topology-filters\nfi\nmv /tmp/kubephos-topology-filters.next /tmp/kubephos-topology-filters\n")
	return out.String(), nil
}

// ReconcileActiveProfiles is called before newly joined nodes are made
// schedulable. run executes kubectl against the already verified cluster.
func ReconcileActiveProfiles(ctx context.Context, run func(context.Context, []byte, ...string) (string, error), joining []string) error {
	runner := topologyRunner{run}
	raw, err := run(ctx, nil, "get", "configmap", "-n", chaosNS, "-l", profileLabel, "-o", "json")
	if err != nil {
		return fmt.Errorf("read active network profiles: %w", err)
	}
	var list struct {
		Items []profileState `json:"items"`
	}
	if json.Unmarshal([]byte(raw), &list) != nil {
		return errors.New("Active network profile inventory is invalid.")
	}
	for _, state := range list.Items {
		if state.Metadata.DeletionTimestamp != nil {
			continue
		}
		var profile liveProfile
		if state.Data["profile"] == "" {
			continue
		} // per-node topology maps
		if err := json.Unmarshal([]byte(state.Data["profile"]), &profile); err != nil {
			return errors.New("Saved live network profile is invalid.")
		}
		if err := validateConfiguration(profile.Configuration); err != nil {
			return err
		}
		if _, err := ValidatePhases(profile.Configuration); err != nil {
			return err
		}
		marker := profile.Application.Metadata.OwnershipMarker
		if marker == "" || state.Metadata.Name != ProfileStateName(marker) || state.Metadata.Labels[profileLabel] != marker || state.Metadata.UID == "" {
			return errors.New("Live network profile ownership is invalid.")
		}
		if err := reconcileProfile(ctx, runner, state, profile, joining); err != nil {
			alive, e := profileAlive(ctx, runner, state)
			if e == nil && !alive {
				continue
			} // run cleanup won the race
			return err
		}
	}
	return nil
}

type topologyRunner struct {
	run func(context.Context, []byte, ...string) (string, error)
}

func (r topologyRunner) Run(ctx context.Context, _ string, stdin []byte, args ...string) (string, error) {
	return r.run(ctx, stdin, args...)
}
func profileAlive(ctx context.Context, r topologyRunner, state profileState) (bool, error) {
	raw, err := r.run(ctx, nil, "get", "configmap", state.Metadata.Name, "-n", chaosNS, "--ignore-not-found", "-o", "json")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	var now profileState
	if json.Unmarshal([]byte(raw), &now) != nil {
		return false, errors.New("Invalid network profile state.")
	}
	return now.Metadata.UID == state.Metadata.UID && now.Metadata.DeletionTimestamp == nil, nil
}
func reconcileProfile(ctx context.Context, r topologyRunner, state profileState, p liveProfile, joining []string) error {
	p.Configuration.allowSparseTopology = true
	nodes, _, err := discoverNodes(ctx, r, "", p.Configuration)
	if err != nil {
		return err
	}
	// Include original zones when a zone has temporarily no nodes, retaining
	// stable classifiers and the same phase durations on all surviving nodes.
	all := append(slices.Clone(nodes), p.InitialNodes...)
	manifest, err := networkManifest(p.Application, all, p.Configuration)
	if err != nil {
		return err
	}
	var resources struct {
		Items []map[string]any `json:"items"`
	}
	if json.Unmarshal(manifest, &resources) != nil {
		return errors.New("Invalid network shaper manifest.")
	}
	owner := []map[string]any{{"apiVersion": "v1", "kind": "ConfigMap", "name": state.Metadata.Name, "uid": state.Metadata.UID}}
	expected := map[string]string{}
	for _, n := range nodes {
		if len(targetOrder(n.Zone, p.Configuration, p.InitialNodes, nodes)) == 0 {
			continue
		}
		name := resourceName("kubephos-net-" + p.Application.Metadata.OwnershipMarker + "-" + n.Name)
		script, e := topologyScript(p, n, nodes)
		if e != nil {
			return e
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(script)))
		expected[n.Name] = digest
		alive, e := profileAlive(ctx, r, state)
		if e != nil {
			return e
		}
		if !alive {
			return nil
		}
		cm := map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": name, "namespace": chaosNS, "labels": map[string]string{profileLabel: p.Application.Metadata.OwnershipMarker}, "ownerReferences": owner}, "data": map[string]string{"profile.sh": script}}
		data, _ := json.Marshal(cm)
		if _, e = r.run(ctx, data, "apply", "-f", "-"); e != nil {
			return e
		}
		raw, e := r.run(ctx, nil, "get", "daemonset", name, "-n", chaosNS, "--ignore-not-found", "-o", "json")
		if e != nil {
			return e
		}
		if strings.TrimSpace(raw) != "" {
			continue
		} // never roll an existing shaper
		for _, ds := range resources.Items {
			metadata := ds["metadata"].(map[string]any)
			if metadata["name"] != name {
				continue
			}
			metadata["ownerReferences"] = owner
			if slices.Contains(joining, n.Name) {
				template := ds["spec"].(map[string]any)["template"].(map[string]any)
				template["metadata"].(map[string]any)["labels"].(map[string]any)["kubephos.dev/topology-joining"] = "true"
			}
			data, _ := json.Marshal(ds)
			if _, e = r.run(ctx, data, "create", "-f", "-"); e != nil {
				return e
			}
			break
		}
	}
	patch, _ := json.Marshal(map[string]any{"data": map[string]string{"shapers": fmt.Sprint(len(expected))}})
	if _, err = r.run(ctx, nil, "patch", "configmap", state.Metadata.Name, "-n", chaosNS, "--type=merge", "-p", string(patch)); err != nil {
		return err
	}
	// Acknowledge actual application in every affected kernel, not just eventual
	// ConfigMap projection. New nodes remain gated throughout this wait.
	deadline := time.Now().Add(2 * time.Minute)
	for {
		alive, e := profileAlive(ctx, r, state)
		if e != nil {
			return e
		}
		if !alive {
			return nil
		}
		raw, e := r.run(ctx, nil, "get", "pods", "-n", chaosNS, "-l", profileLabel+"="+p.Application.Metadata.OwnershipMarker, "-o", "json")
		if e != nil {
			return e
		}
		var pods shaperPodList
		if json.Unmarshal([]byte(raw), &pods) != nil {
			return errors.New("Invalid network shaper inventory.")
		}
		seen := map[string]bool{}
		for _, pod := range pods.Items {
			digest, wanted := expected[pod.Spec.NodeName]
			if !wanted {
				continue
			}
			value, e := r.run(ctx, nil, "exec", "-n", chaosNS, pod.Metadata.Name, "-c", "node-shaper", "--", "cat", "/tmp/kubephos-topology-applied")
			if e == nil && strings.TrimSpace(value) == digest && pod.Status.Phase == "Running" && podReady(pod.Status.Conditions) {
				seen[pod.Spec.NodeName] = true
			}
		}
		if len(seen) == len(expected) {
			// Health monitoring starts observing joining pods before workloads can land.
			_, e = r.run(ctx, nil, "label", "pods", "-n", chaosNS, "-l", profileLabel+"="+p.Application.Metadata.OwnershipMarker+",kubephos.dev/topology-joining=true", "kubephos.dev/topology-joining-", "--overwrite")
			if e != nil {
				return e
			}
			// Remove the joining marker before reading the clock. Shared-start
			// publication takes a fresh pod snapshot after writing this value.
			// This order closes the race between manual Start and scale-out.
			raw, e = r.run(ctx, nil, "get", "configmap", state.Metadata.Name, "-n", chaosNS, "--ignore-not-found", "-o", "json")
			if e != nil {
				return e
			}
			if strings.TrimSpace(raw) == "" {
				return nil
			}
			var latest profileState
			if json.Unmarshal([]byte(raw), &latest) != nil || latest.Metadata.UID != state.Metadata.UID {
				return errors.New("Network profile changed while scaling.")
			}
			clock := latest.Data["startUnix"]
			if clock != "" {
				for _, c := range clock {
					if c < '0' || c > '9' {
						return errors.New("Invalid network phase clock.")
					}
				}
				for _, pod := range pods.Items {
					if !slices.Contains(joining, pod.Spec.NodeName) {
						continue
					}
					command := "printf '%s' " + clock + " > /tmp/kubephos-network-start.tmp; mv /tmp/kubephos-network-start.tmp /tmp/kubephos-network-start"
					if _, e = r.run(ctx, nil, "exec", "-n", chaosNS, pod.Metadata.Name, "-c", "node-shaper", "--", "/bin/sh", "-ec", command); e != nil {
						return e
					}
					if len(p.Configuration.Phases) > 0 {
						for {
							got, err := r.run(ctx, nil, "exec", "-n", chaosNS, pod.Metadata.Name, "-c", "node-shaper", "--", "cat", "/tmp/kubephos-topology-clock")
							if err == nil && strings.TrimSpace(got) == clock {
								break
							}
							if time.Now().After(deadline) {
								return errors.New("New node did not acknowledge the current network phase.")
							}
							select {
							case <-ctx.Done():
								return ctx.Err()
							case <-time.After(100 * time.Millisecond):
							}
						}
					}
				}
			}
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("Network shaping did not acknowledge the new topology; new nodes remain unschedulable.")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// RetireNodeShapers stops shaping on an already drained/cordoned node before
// its kubelet is removed. Holding LockTopology prevents network installation
// from recreating these DaemonSets during the operation.
func RetireNodeShapers(ctx context.Context, run func(context.Context, []byte, ...string) (string, error), name string) error {
	raw, err := run(ctx, nil, "get", "daemonset", "-n", chaosNS, "-l", profileLabel, "-o", "json")
	if err != nil {
		return err
	}
	var list shaperDaemonSetList
	if json.Unmarshal([]byte(raw), &list) != nil {
		return errors.New("Invalid network shaper inventory.")
	}
	for _, ds := range list.Items {
		if ds.Spec.Template.Spec.NodeSelector["kubernetes.io/hostname"] != name {
			continue
		}
		if _, err = run(ctx, nil, "label", "pods", "-n", chaosNS, "-l", "app.kubernetes.io/name="+ds.Metadata.Name, "kubephos.dev/topology-leaving=true", "--overwrite"); err != nil {
			return err
		}
		if _, err = run(ctx, nil, "delete", "daemonset", ds.Metadata.Name, "-n", chaosNS, "--ignore-not-found", "--wait=true", "--timeout=1m"); err != nil {
			return err
		}
	}
	return nil
}

// CheckTopologySupport refuses to silently scale an older live profile whose
// shapers have no projected topology hook. It leaves existing runs untouched.
func CheckTopologySupport(ctx context.Context, run func(context.Context, []byte, ...string) (string, error)) error {
	raw, err := run(ctx, nil, "get", "daemonset", "-n", chaosNS, "-l", profileLabel, "-o", "json")
	if err != nil {
		return err
	}
	var list struct {
		Items []struct {
			Spec struct {
				Template struct {
					Spec struct {
						Volumes []struct {
							Name string `json:"name"`
						} `json:"volumes"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		} `json:"items"`
	}
	if json.Unmarshal([]byte(raw), &list) != nil {
		return errors.New("Network shaper inventory is invalid.")
	}
	for _, ds := range list.Items {
		supported := false
		for _, v := range ds.Spec.Template.Spec.Volumes {
			supported = supported || v.Name == "topology"
		}
		if !supported {
			return errors.New("The active network profile predates node autoscaling. Reinitialize this run before scaling its nodes.")
		}
	}
	return nil
}
