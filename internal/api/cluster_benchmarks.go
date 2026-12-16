package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/clusterbenchmark"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"kubephos.dev/kubephos/internal/managedcomponents"
	"kubephos.dev/kubephos/internal/storage"
)

// benchmarkTimeout bounds a whole benchmark, every member of the cluster included.
const benchmarkTimeout = 20 * time.Minute

func (s *Server) listClusterBenchmarks(w http.ResponseWriter, r *http.Request) {
	if !s.validateClusterAssignment(w, r, requestUser(r), r.PathValue("id")) {
		return
	}
	benchmarks, err := s.store.ListResourceBenchmarks(r.Context(), r.PathValue("id"), 10)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the benchmarks of the cluster.")
		return
	}
	if benchmarks == nil {
		benchmarks = []domain.ResourceBenchmark{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"benchmarks": benchmarks, "reference": clusterbenchmark.ReferenceDescription})
}

// startClusterBenchmark measures the application nodes of a ready, idle cluster in the
// background; administrators only.
func (s *Server) startClusterBenchmark(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.readyCluster(w, r)
	if !ok {
		return
	}
	connections, err := s.clusterConnections(r.Context(), cluster)
	if err != nil {
		writeError(w, http.StatusConflict, "benchmark_unavailable", err.Error())
		return
	}
	benchmarkID := id.New("bench")
	if err := s.store.StartResourceBenchmark(r.Context(), benchmarkID, cluster.ID, requestUser(r).ID); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			writeError(w, http.StatusConflict, "cluster_in_use", "A benchmark needs a cluster without running experiments, operations or benchmarks.")
		} else {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not start the benchmark.")
		}
		return
	}
	go s.runResourceBenchmark(benchmarkID, func(ctx context.Context, progress clusterbenchmark.Progress) (clusterbenchmark.Result, error) {
		if err := s.publishManagedImages(ctx, cluster, func() { progress(0, "Publishing the benchmark image to the cluster registry") }); err != nil {
			return clusterbenchmark.Result{}, err
		}
		return benchmarkCluster(ctx, connections, memberNames(cluster), progress)
	})
	writeJSON(w, http.StatusAccepted, map[string]string{"id": benchmarkID})
}

func (s *Server) runResourceBenchmark(benchmarkID string, measure func(context.Context, clusterbenchmark.Progress) (clusterbenchmark.Result, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), benchmarkTimeout)
	defer cancel()
	result, err := measure(ctx, func(percent int, stage string) {
		if err := s.store.SetResourceBenchmarkProgress(ctx, benchmarkID, percent, stage); err != nil {
			slog.Warn("record benchmark progress", "benchmark", benchmarkID, "error", err)
		}
	})
	failure := ""
	var raw json.RawMessage
	if err != nil {
		failure = err.Error()
		slog.Warn("resource benchmark failed", "benchmark", benchmarkID, "error", failure, "cause", clusterbenchmark.Cause(err))
	} else {
		raw, _ = json.Marshal(result)
	}
	if err := s.store.FinishResourceBenchmark(context.WithoutCancel(ctx), benchmarkID, raw, failure); err != nil {
		slog.Error("record benchmark result", "benchmark", benchmarkID, "error", err)
	}
}

// memberNames names the members of a multi cluster environment in their order.
func memberNames(cluster domain.ManagedResource) []string {
	group, multi := multiClusterSpec(cluster.Spec)
	if !multi {
		return nil
	}
	names := make([]string, len(group.Members))
	for index, member := range group.Members {
		names[index] = cmp.Or(member.Name, fmt.Sprintf("c%d", index+1))
	}
	return names
}

// memberShare is the part of the progress the members take; the network between them, the rest.
const memberShare = 85

// benchmarkCluster measures the ready application nodes of every member, one after the
// other, in a namespace of its own on each; then, between several members, the network
// between every pair of them.
func benchmarkCluster(ctx context.Context, connections []clusterConnection, names []string, progress clusterbenchmark.Progress) (clusterbenchmark.Result, error) {
	members, err := clusterNodes(ctx, connections)
	if err != nil {
		return clusterbenchmark.Result{}, err
	}
	multi := len(connections) > 1
	if multi && len(names) != len(connections) {
		return clusterbenchmark.Result{}, errors.New("the members of the cluster do not match its connections")
	}
	var nodes []clusterbenchmark.Node
	var linked []clusterbenchmark.Member
	for index, connection := range connections {
		var names []string
		for _, node := range members[index] {
			if node.Usable() {
				names = append(names, node.Name)
			}
		}
		prefix := ""
		if len(connections) > 1 {
			prefix = fmt.Sprintf("c%d/", index+1)
			for item := range names {
				names[item] = strings.TrimPrefix(names[item], prefix)
			}
		}
		share := func(percent int, stage string) {
			if multi {
				progress((index*100+percent)*memberShare/100/len(connections), names[index]+": "+stage)
				return
			}
			progress(percent, stage)
		}
		kubectl := func(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
			return kubeconfigutil.RunKubectl(ctx, connection.Kubeconfig, stdin, args...)
		}
		image := managedcomponents.NodeBenchSourceImage
		if connection.RegistryHost != "" {
			image = managedcomponents.Image(connection.RegistryHost, managedcomponents.NodeBenchName, managedcomponents.NodeBenchVersion, connection.RegistryProject)
		}
		result, err := clusterbenchmark.Run(ctx, kubectl, image, clusterbenchmark.NewNamespace(), names, share)
		if err != nil {
			return clusterbenchmark.Result{}, err
		}
		for _, node := range result.Nodes {
			node.Name = prefix + node.Name
			nodes = append(nodes, node)
		}
		if multi {
			// Run measured at least one node; the first serves and sends between clusters.
			linked = append(linked, clusterbenchmark.Member{Name: names[index], Kubectl: kubectl, Image: image, Node: result.Nodes[0].Name})
		}
	}
	summary := clusterbenchmark.Summarize(nodes)
	if multi {
		links, err := clusterbenchmark.MeasureLinks(ctx, linked, func(percent int, stage string) {
			progress(memberShare+percent*(100-memberShare)/100, stage)
		})
		if err != nil {
			return clusterbenchmark.Result{}, err
		}
		summary.Members, summary.Links = names, links
	}
	return summary, nil
}
