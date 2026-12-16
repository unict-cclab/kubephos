package clusterbenchmark

import (
	"context"
	"net"
	"strconv"
	"strings"
	"time"
)

// Member is one cluster of a multi cluster environment: the application node that serves
// and sends for it, and how to reach the cluster.
type Member struct {
	Name    string
	Kubectl Kubectl
	Image   string
	Node    string
}

// Link is the network between two clusters, measured from the first to the second; Error
// tells why it could not be measured.
type Link struct {
	From                string  `json:"from"`
	To                  string  `json:"to"`
	ThroughputMbps      float64 `json:"throughputMbps,omitempty"`
	LatencyMicroseconds float64 `json:"latencyMicroseconds,omitempty"`
	Error               string  `json:"error,omitempty"`
}

const linkRole = "link-server"

var linkServers = phase{0, 15, "Starting the servers between the clusters", 15 * time.Second}

// MeasureLinks measures the network between every pair of clusters, one pair at a time.
// Each cluster serves on a NodePort of its node for the benchmark only; a network policy
// lets in only the nodes of the other clusters, and lets its pods reach only them.
func MeasureLinks(ctx context.Context, members []Member, progress Progress) ([]Link, error) {
	if len(members) < 2 {
		return nil, nil
	}
	namespaces := make([]string, len(members))
	defer func() {
		for index, member := range members {
			if namespaces[index] != "" {
				_, _ = member.Kubectl(context.WithoutCancel(ctx), nil, "delete", "namespace", namespaces[index], "--ignore-not-found", "--wait=false")
			}
		}
	}()
	addresses := make([]string, len(members))
	ports := make([]string, len(members))
	for index, member := range members {
		namespace := NewNamespace()
		if _, err := member.Kubectl(ctx, mustJSON(list(append(linkNamespaceObjects(namespace), linkService(namespace))...)), "apply", "--filename", "-"); err != nil {
			return nil, failure{"the namespace between the clusters could not be created in " + member.Name, err}
		}
		namespaces[index] = namespace
		server := pod(namespace, linkRole, member.Node, linkRole, member.Image, []string{"serve", "-port", strconv.Itoa(serverPort), "-for", linkLifetime(len(members)).String()}, true)
		if _, err := member.Kubectl(ctx, mustJSON(list(server)), "apply", "--filename", "-"); err != nil {
			return nil, failure{"the server between the clusters could not be created in " + member.Name, err}
		}
		var err error
		if addresses[index], err = nodeAddress(ctx, member); err != nil {
			return nil, err
		}
		output, err := member.Kubectl(ctx, nil, "get", "service", "link", "--namespace", namespace, "--output", "jsonpath={.spec.ports[0].nodePort}")
		if ports[index] = strings.TrimSpace(string(output)); err != nil || ports[index] == "" {
			return nil, failure{"the port between the clusters could not be read in " + member.Name, err}
		}
	}
	for index, member := range members {
		if _, err := watch(ctx, member.Kubectl, namespaces[index], linkRole, 1, func(item podStatus) bool { return item.Status.Phase == "Running" }, linkServers, progress); err != nil {
			return nil, explainImagePull(err, member.Image)
		}
		if _, err := member.Kubectl(ctx, mustJSON(linkPolicy(namespaces[index], index, addresses, ports)), "apply", "--filename", "-"); err != nil {
			return nil, failure{"the network policy between the clusters could not be created in " + member.Name, err}
		}
	}
	var pairs [][2]int
	for from := range members {
		for to := from + 1; to < len(members); to++ {
			pairs = append(pairs, [2]int{from, to})
		}
	}
	links := make([]Link, 0, len(pairs))
	span := float64(100-linkServers.to) / float64(len(pairs))
	for number, pair := range pairs {
		from, to := members[pair[0]], members[pair[1]]
		current := phase{linkServers.to + int(span*float64(number)), linkServers.to + int(span*float64(number+1)), "Measuring the network from " + from.Name + " to " + to.Name, 15 * time.Second}
		role := "link-client-" + strconv.Itoa(pair[1])
		client := pod(namespaces[pair[0]], role, from.Node, role, from.Image, []string{"network", "-peer", net.JoinHostPort(addresses[pair[1]], ports[pair[1]]), "-seconds", "5"}, false)
		link := Link{From: from.Name, To: to.Name}
		outputs, err := runPods(ctx, from.Kubectl, namespaces[pair[0]], role, []map[string]any{client}, current, progress)
		if err == nil {
			var network Network
			if err = decode(outputs[role], &network); err == nil {
				link.ThroughputMbps, link.LatencyMicroseconds = network.ThroughputMbps, network.LatencyMicroseconds
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			link.Error = "The clusters could not reach each other."
		}
		links = append(links, link)
	}
	progress(100, "Done")
	return links, nil
}

// linkLifetime keeps the servers listening while every server starts and every pair is
// measured, one phase each at most; the namespace and its servers go when the measure ends.
func linkLifetime(members int) time.Duration {
	return phaseTimeout * time.Duration(members+members*(members-1)/2)
}

// nodeAddress is the internal address of the node of a member, which the other clusters reach.
func nodeAddress(ctx context.Context, member Member) (string, error) {
	output, err := member.Kubectl(ctx, nil, "get", "node", member.Node, "--output", `jsonpath={.status.addresses[?(@.type=="InternalIP")].address}`)
	fields := strings.Fields(string(output))
	if err != nil || len(fields) == 0 || net.ParseIP(fields[0]) == nil {
		return "", failure{"the address of node " + member.Node + " in " + member.Name + " could not be read", err}
	}
	return fields[0], nil
}

// linkNamespaceObjects start closed: nothing enters or leaves until linkPolicy opens the
// way to the other clusters.
func linkNamespaceObjects(namespace string) []map[string]any {
	objects := namespaceObjects(namespace)
	objects[1]["spec"] = map[string]any{"podSelector": map[string]any{}, "policyTypes": []string{"Ingress", "Egress"}}
	return objects
}

// linkService exposes the server on a port of its own node only, keeping the address of
// the client, which the network policy checks.
func linkService(namespace string) map[string]any {
	return map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "link", "namespace": namespace, "labels": map[string]string{"app.kubernetes.io/managed-by": "kubephos"}},
		"spec": map[string]any{
			"type": "NodePort", "externalTrafficPolicy": "Local",
			"selector": map[string]string{roleLabel: linkRole},
			"ports":    []any{map[string]any{"port": serverPort, "targetPort": serverPort, "protocol": "TCP"}},
		},
	}
}

// linkPolicy lets the server of member own receive from the nodes of the other clusters,
// and its clients send to their servers only.
func linkPolicy(namespace string, own int, addresses, ports []string) map[string]any {
	var peers, targets []any
	for index, address := range addresses {
		if index == own {
			continue
		}
		block := map[string]any{"ipBlock": map[string]string{"cidr": hostCIDR(address)}}
		peers = append(peers, block)
		port, _ := strconv.Atoi(ports[index])
		targets = append(targets, map[string]any{"to": []any{block}, "ports": []any{map[string]any{"protocol": "TCP", "port": port}}})
	}
	return map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
		"metadata": map[string]any{"name": "links", "namespace": namespace},
		"spec": map[string]any{
			"podSelector": map[string]any{}, "policyTypes": []string{"Ingress", "Egress"},
			"ingress": []any{map[string]any{"from": peers, "ports": []any{map[string]any{"protocol": "TCP", "port": serverPort}}}},
			"egress":  targets,
		},
	}
}

func hostCIDR(address string) string {
	if strings.Contains(address, ":") {
		return address + "/128"
	}
	return address + "/32"
}
