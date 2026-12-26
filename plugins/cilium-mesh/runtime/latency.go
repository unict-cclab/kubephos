package mesh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
)

// Latency is the delay the environment adds, in each direction, between two of its clusters.
type Latency struct {
	Clusters          []string `json:"clusters"`
	DelayMilliseconds float64  `json:"delayMilliseconds"`
}

const (
	latencyName = "kubephos-mesh-latency"
	// latencyRoot marks the queue as ours; the network plugin uses 1:.
	latencyRoot   = "9:"
	latencyImage  = "ghcr.io/chaos-mesh/chaos-daemon:v2.8.3"
	ciliumVXLAN   = 8472
	maxDelayMilli = 5000
)

func validateLatency(spec Spec) error {
	names := map[string]bool{}
	for _, member := range spec.Members {
		names[member.Name] = true
	}
	seen := map[string]bool{}
	for _, item := range spec.Latency {
		if len(item.Clusters) != 2 || !names[item.Clusters[0]] || !names[item.Clusters[1]] || item.Clusters[0] == item.Clusters[1] || item.DelayMilliseconds <= 0 || item.DelayMilliseconds > maxDelayMilli {
			return errors.New("each latency needs two clusters of the mesh and a delay of at most 5000 ms")
		}
		pair := slices.Sorted(slices.Values(item.Clusters))
		if seen[strings.Join(pair, " ")] {
			return errors.New("each pair of clusters has at most one latency")
		}
		seen[strings.Join(pair, " ")] = true
	}
	return nil
}

type delayedCluster struct {
	name      string
	delay     float64
	addresses []string
}

// latencyScript shapes a node's own interface. The tunnel packets to the nodes of each
// delayed cluster wait in their own netem queue; everything else keeps the usual fair queue,
// so the Kubernetes API, the mesh control plane, monitoring and SSH stay fast.
//
// It must not shape cilium_vxlan: there a packet is not encapsulated yet, and the tunnel
// destination Cilium gave it lives in memory shared by every packet of the same CPU. While
// netem holds the packet, the next one overwrites that destination, and under load packets
// reach the wrong cluster. On the node's interface the destination is already in the packet.
func latencyScript(clusters []delayedCluster) string {
	commands := []string{
		fmt.Sprintf(`host tc qdisc add dev "$dev" root handle %s prio bands %d priomap 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0`, latencyRoot, len(clusters)+1),
		fmt.Sprintf(`host tc qdisc add dev "$dev" parent %s1 handle 11: fq_codel`, latencyRoot),
	}
	for index, cluster := range clusters {
		// tc reads classes and handles as hexadecimal numbers.
		band := index + 2
		commands = append(commands, fmt.Sprintf(`host tc qdisc add dev "$dev" parent %s%x handle %x: netem delay %.3fms limit 10000`, latencyRoot, band, 0x10+band, cluster.delay))
		for _, address := range cluster.addresses {
			commands = append(commands, fmt.Sprintf(`host tc filter add dev "$dev" protocol ip parent %s prio 1 u32 match ip protocol 17 0xff match ip dport %d 0xffff match ip dst %s/32 flowid %s%x`, latencyRoot, ciliumVXLAN, address, latencyRoot, band))
		}
	}
	return `host() { nsenter -t 1 -n -- "$@"; }
dev="$(host ip -o route get ` + clusters[0].addresses[0] + ` | sed -n 's/.* dev \([^ ]*\).*/\1/p')"
test -n "$dev" || { echo "no route to the other clusters" >&2; exit 1; }
root() { host tc qdisc show dev "$dev" | head -1; }
clear() { case "$(root)" in *"qdisc prio ` + latencyRoot + `"*) host tc qdisc del dev "$dev" root ;; esac; }
apply() {
  ` + strings.Join(commands, " &&\n  ") + `
}
trap 'clear; exit 0' INT TERM
clear
while :; do
  current="$(root)"
  case "$current" in
    *"qdisc prio ` + latencyRoot + `"*) ;;
    *" 0: root"*) if apply; then echo "latency applied on $dev"; else echo "latency could not be applied on $dev" >&2; clear; fi ;;
    *) echo "another program shapes $dev, left as it is: $current" >&2 ;;
  esac
  sleep 30 & wait $!
done
`
}

func latencyManifest(environment, script string) ([]byte, error) {
	labels := map[string]string{"app.kubernetes.io/name": latencyName, "app.kubernetes.io/managed-by": "kubephos"}
	ready := `nsenter -t 1 -n -- tc qdisc show | grep -q 'qdisc prio ` + latencyRoot + ` '`
	return json.Marshal(map[string]any{"apiVersion": "apps/v1", "kind": "DaemonSet",
		"metadata": map[string]any{"name": latencyName, "namespace": "kube-system", "labels": labels, "annotations": map[string]string{"kubephos.dev/mesh-name": environment}},
		"spec": map[string]any{
			"selector":       map[string]any{"matchLabels": map[string]string{"app.kubernetes.io/name": latencyName}},
			"updateStrategy": map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxUnavailable": "100%"}},
			"template": map[string]any{"metadata": map[string]any{"labels": labels}, "spec": map[string]any{
				"hostPID": true, "terminationGracePeriodSeconds": 15, "tolerations": []map[string]string{{"operator": "Exists"}},
				"containers": []map[string]any{{
					"name": "latency", "image": latencyImage, "imagePullPolicy": "IfNotPresent", "command": []string{"/bin/sh", "-c", script},
					"securityContext": map[string]any{"privileged": true},
					"resources":       map[string]any{"requests": map[string]string{"cpu": "5m", "memory": "16Mi"}, "limits": map[string]string{"memory": "64Mi"}},
					"readinessProbe":  map[string]any{"exec": map[string]any{"command": []string{"/bin/sh", "-c", ready}}, "initialDelaySeconds": 2, "periodSeconds": 5},
				}},
			}},
		},
	})
}

func nodeAddresses(ctx context.Context, runner Runner, config string) ([]string, error) {
	raw, err := runner.Kubectl(ctx, config, nil, "get", "nodes", "-o", "json")
	if err != nil {
		return nil, err
	}
	var nodes struct {
		Items []struct {
			Status struct {
				Addresses []struct{ Type, Address string }
			}
		}
	}
	if err := json.Unmarshal([]byte(raw), &nodes); err != nil {
		return nil, err
	}
	addresses := []string{}
	for _, node := range nodes.Items {
		for _, address := range node.Status.Addresses {
			if address.Type == "InternalIP" && net.ParseIP(address.Address).To4() != nil {
				addresses = append(addresses, address.Address)
			}
		}
	}
	if len(addresses) == 0 {
		return nil, errors.New("no node has an IPv4 address")
	}
	slices.Sort(addresses)
	return addresses, nil
}

// configureMeshLatency emulates the environment's latencies between its clusters. Each side
// delays its own packets, so a round trip takes twice the delay. A cluster without latency
// loses the shaper it may have.
func configureMeshLatency(ctx context.Context, runner Runner, spec Spec, configs map[string]string) error {
	addresses := map[string][]string{}
	for _, item := range spec.Latency {
		for _, name := range item.Clusters {
			if _, read := addresses[name]; read {
				continue
			}
			values, err := nodeAddresses(ctx, runner, configs[name])
			if err != nil {
				return fmt.Errorf("read the nodes of %s: %w", name, err)
			}
			addresses[name] = values
		}
	}
	for _, member := range spec.Members {
		clusters := []delayedCluster{}
		for _, item := range spec.Latency {
			position := slices.Index(item.Clusters, member.Name)
			if position < 0 {
				continue
			}
			other := item.Clusters[1-position]
			clusters = append(clusters, delayedCluster{name: other, delay: item.DelayMilliseconds, addresses: addresses[other]})
		}
		if len(clusters) == 0 {
			if err := removeMeshLatency(ctx, runner, configs[member.Name]); err != nil {
				return fmt.Errorf("remove the latency of %s: %w", member.Name, err)
			}
			continue
		}
		slices.SortFunc(clusters, func(a, b delayedCluster) int { return strings.Compare(a.name, b.name) })
		manifest, err := latencyManifest(spec.Name, latencyScript(clusters))
		if err != nil {
			return err
		}
		if _, err := runner.Kubectl(ctx, configs[member.Name], manifest, "apply", "-f", "-"); err != nil {
			return fmt.Errorf("apply the latency of %s: %w", member.Name, err)
		}
		if _, err := runner.Kubectl(ctx, configs[member.Name], nil, "rollout", "status", "daemonset/"+latencyName, "-n", "kube-system", "--timeout=5m"); err != nil {
			return fmt.Errorf("wait for the latency of %s, whose nodes may already be shaped by another program: %w", member.Name, err)
		}
	}
	return nil
}

func removeMeshLatency(ctx context.Context, runner Runner, config string) error {
	_, err := runner.Kubectl(ctx, config, nil, "delete", "daemonset", latencyName, "-n", "kube-system", "--ignore-not-found", "--wait=true", "--timeout=2m")
	return err
}
