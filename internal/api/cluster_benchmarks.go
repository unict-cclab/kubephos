package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/clusterbenchmark"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"kubephos.dev/kubephos/internal/managedcomponents"
	"kubephos.dev/kubephos/internal/storage"
)

// benchmarkTimeout bounds the benchmark of a VM or of one cluster; a cluster gets one
// more for publishing its images and, in a multi cluster environment, one per member,
// the network between them included.
const benchmarkTimeout = 20 * time.Minute

func clusterBenchmarkTimeout(members int) time.Duration {
	return benchmarkTimeout * time.Duration(members+1)
}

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
	go s.runResourceBenchmark(benchmarkID, clusterBenchmarkTimeout(len(connections)), func(ctx context.Context, progress clusterbenchmark.Progress) (clusterbenchmark.Result, error) {
		if err := s.publishManagedImages(ctx, cluster, []string{managedcomponents.NodeBenchName}, func() { progress(0, "Publishing the benchmark image to the cluster registry") }); err != nil {
			return clusterbenchmark.Result{}, err
		}
		names, areas := s.clusterMembers(ctx, cluster)
		result, err := benchmarkCluster(ctx, connections, names, progress)
		if err == nil && len(names) > 0 {
			result.Areas = areas
		}
		return result, err
	})
	writeJSON(w, http.StatusAccepted, map[string]string{"id": benchmarkID})
}

func (s *Server) runResourceBenchmark(benchmarkID string, timeout time.Duration, measure func(context.Context, clusterbenchmark.Progress) (clusterbenchmark.Result, error)) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	result, err := measureSafely(ctx, measure, func(percent int, stage string) {
		if err := s.store.SetResourceBenchmarkProgress(ctx, benchmarkID, percent, stage); err != nil {
			slog.Warn("record benchmark progress", "benchmark", benchmarkID, "error", err)
		}
	})
	if err != nil && ctx.Err() != nil {
		err = clusterbenchmark.NewFailure(fmt.Sprintf("The benchmark did not finish in %d minutes.", int(timeout.Minutes())), err)
	}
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

// measureSafely turns a panic of a benchmark into its failure: it runs outside any
// request, so it would otherwise stop the whole server and every run with it.
func measureSafely(ctx context.Context, measure func(context.Context, clusterbenchmark.Progress) (clusterbenchmark.Result, error), progress clusterbenchmark.Progress) (result clusterbenchmark.Result, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			slog.Error("resource benchmark panicked", "panic", recovered, "stack", string(debug.Stack()))
			result, err = clusterbenchmark.Result{}, errors.New("The benchmark stopped because of an internal error.")
		}
	}()
	return measure(ctx, progress)
}

// clusterMembers names the members of a multi cluster environment in their order, and the
// area of each: the name of the connection it runs on, or none when that is unknown.
func (s *Server) clusterMembers(ctx context.Context, cluster domain.ManagedResource) (names, areas []string) {
	group, multi := multiClusterSpec(cluster.Spec)
	if !multi {
		return nil, nil
	}
	connectionNames := map[string]string{}
	for index, member := range group.Members {
		names = append(names, cmp.Or(member.Name, fmt.Sprintf("c%d", index+1)))
		connectionID := multiClusterMemberInput(group, member).ConnectionID
		if _, known := connectionNames[connectionID]; !known && connectionID != "" {
			if connection, err := s.store.GetProviderConnectionConfiguration(ctx, connectionID); err == nil {
				connectionNames[connectionID] = connection.Name
			}
		}
		areas = append(areas, connectionNames[connectionID])
	}
	return names, areas
}

// memberShare is the part of the progress the members take; the network between them, the rest.
const memberShare = 85

// benchmarkCluster measures the ready application nodes of every member, one after the
// other, in a namespace of its own on each; then, between several members, the network
// between every pair of them.
func benchmarkCluster(ctx context.Context, connections []clusterConnection, clusterNames []string, progress clusterbenchmark.Progress) (clusterbenchmark.Result, error) {
	members, err := clusterNodes(ctx, connections)
	if err != nil {
		return clusterbenchmark.Result{}, err
	}
	multi := len(connections) > 1
	if multi && len(clusterNames) != len(connections) {
		return clusterbenchmark.Result{}, errors.New("the members of the cluster do not match its connections")
	}
	var nodes []clusterbenchmark.Node
	var linked []clusterbenchmark.Member
	for index, connection := range connections {
		var nodeNames []string
		memory := map[string]int64{}
		for _, node := range members[index] {
			if node.Usable() {
				nodeNames = append(nodeNames, node.Name)
				memory[node.Name] = node.Allocatable.Memory
			}
		}
		prefix := ""
		if len(connections) > 1 {
			prefix = fmt.Sprintf("c%d/", index+1)
			for item := range nodeNames {
				nodeNames[item] = strings.TrimPrefix(nodeNames[item], prefix)
			}
		}
		share := func(percent int, stage string) {
			if multi {
				progress((index*100+percent)*memberShare/100/len(connections), clusterNames[index]+": "+stage)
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
		result, err := clusterbenchmark.Run(ctx, kubectl, image, clusterbenchmark.NewNamespace(), nodeNames, share)
		if err != nil {
			return clusterbenchmark.Result{}, err
		}
		for _, node := range result.Nodes {
			node.Name = prefix + node.Name
			node.MemoryBytes = memory[node.Name]
			nodes = append(nodes, node)
		}
		if multi {
			// Run measured at least one node; the first serves and sends between clusters.
			linked = append(linked, clusterbenchmark.Member{Name: clusterNames[index], Kubectl: kubectl, Image: image, Node: result.Nodes[0].Name})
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
		summary.Members, summary.Links = clusterNames, links
	}
	return summary, nil
}
