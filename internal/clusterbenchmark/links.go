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

// MeasureLinks measures the network between every pair of clusters, one pair at a time,
// from a pod of one to a pod of the other through the cluster mesh: the way the
// experiments of a multi cluster environment go.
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
	for index, member := range members {
		namespace := NewNamespace()
		if _, err := member.Kubectl(ctx, mustJSON(list(linkNamespaceObjects(namespace)...)), "apply", "--filename", "-"); err != nil {
			return nil, failure{"the namespace between the clusters could not be created in " + member.Name, err}
		}
		namespaces[index] = namespace
		server := pod(namespace, linkRole, member.Node, linkRole, member.Image, []string{"serve", "-port", strconv.Itoa(serverPort), "-for", linkLifetime(len(members)).String()}, true)
		// The servers outlive every pair: the usual deadline of a benchmark pod is too short
		// for the 28 pairs of eight clusters.
		server["spec"].(map[string]any)["activeDeadlineSeconds"] = int(linkLifetime(len(members)).Seconds())
		if _, err := member.Kubectl(ctx, mustJSON(list(server)), "apply", "--filename", "-"); err != nil {
			return nil, failure{"the server between the clusters could not be created in " + member.Name, err}
		}
	}
	addresses := make([]string, len(members))
	for index, member := range members {
		running, err := watch(ctx, member.Kubectl, namespaces[index], linkRole, 1, func(item podStatus) bool {
			return item.Status.Phase == "Running" && item.Status.PodIP != ""
		}, linkServers, progress)
		if err != nil {
			return nil, explainImagePull(err, member.Image)
		}
		addresses[index] = running[0].Status.PodIP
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
		client := pod(namespaces[pair[0]], role, from.Node, role, from.Image, []string{"network", "-peer", net.JoinHostPort(addresses[pair[1]], strconv.Itoa(serverPort)), "-seconds", "5"}, false)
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
			link.Error = linkFailure(err)
		}
		links = append(links, link)
	}
	progress(100, "Done")
	return links, nil
}

// linkFailure tells why a pair could not be measured: what the client reported, such as
// a timeout or a refused connection, or why its pod did not run. A failure keeps its
// cause for the server log only, as kubectl may print more than people should see.
func linkFailure(err error) string {
	reason := err.Error()
	if _, detail, found := strings.Cut(reason, " failed: "); found && strings.HasPrefix(reason, "benchmark pod ") {
		reason = detail
	}
	const longest = 240
	if len(reason) > longest {
		reason = reason[:longest] + "…"
	}
	return "The clusters could not reach each other: " + reason
}

// linkLifetime keeps the servers listening while every server starts and every pair is
// measured, one phase each at most; the namespace and its servers go when the measure ends.
func linkLifetime(members int) time.Duration {
	return phaseTimeout * time.Duration(members+members*(members-1)/2)
}

// linkNamespaceObjects let the pods of the namespace exchange the benchmark port only, in
// and out: nothing else, neither DNS nor the API server. Peers are not named by address:
// the network policy of the cluster mesh does not apply address blocks to its own clusters.
func linkNamespaceObjects(namespace string) []map[string]any {
	objects := namespaceObjects(namespace)
	only := []any{map[string]any{"ports": []any{map[string]any{"protocol": "TCP", "port": serverPort}}}}
	objects[1]["spec"] = map[string]any{"podSelector": map[string]any{}, "policyTypes": []string{"Ingress", "Egress"}, "ingress": only, "egress": only}
	return objects
}
