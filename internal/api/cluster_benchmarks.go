package api

import (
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
		return benchmarkCluster(ctx, connections, progress)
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

// benchmarkCluster measures the ready application nodes of every member, one after the
// other, in a namespace of its own on each; each member is an equal share of the progress.
func benchmarkCluster(ctx context.Context, connections []clusterConnection, progress clusterbenchmark.Progress) (clusterbenchmark.Result, error) {
	members, err := clusterNodes(ctx, connections)
	if err != nil {
		return clusterbenchmark.Result{}, err
	}
	var nodes []clusterbenchmark.Node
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
			progress((index*100+percent)/len(connections), prefix+stage)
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
	}
	return clusterbenchmark.Summarize(nodes), nil
}
