package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/testutil"
)

// One benchmark runs at a time on an idle cluster; its progress only grows, and a restart
// marks it failed.
func TestClusterBenchmarksRunOneAtATimeOnAnIdleCluster(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err := store.pool.Exec(ctx, `INSERT INTO provider_connections(id,name,provider,plugin_id,configuration) VALUES('conn','Proxmox','proxmox','test','{}');
		INSERT INTO users(id,username,role) VALUES('admin','admin','admin')`); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	pipeline := domain.Pipeline{ID: "pipe", WorkspaceID: "ws_default", Name: "Create lab", Hash: hash, Validation: domain.ValidationReport{Valid: true}, Resolution: domain.PipelineResolution{Result: domain.ArtifactContract{Type: "ClusterConnection", Version: "v1alpha1"}}}
	run := domain.PipelineRun{ID: "run", PipelineID: pipeline.ID, WorkspaceID: pipeline.WorkspaceID, Name: pipeline.Name, PipelineHash: hash, ResultType: "ClusterConnection", ResultVersion: "v1alpha1"}
	cluster := domain.ManagedResource{ID: "lab", WorkspaceID: "ws_default", Name: "lab", Kind: "kubernetes-cluster", Provider: "proxmox", ConnectionID: "conn", PluginID: "test", PluginVersion: "1.0.0", Spec: json.RawMessage(`{}`)}
	if _, err := store.CreateManagedPipelineResource(ctx, cluster, pipeline, run, nil); err != nil {
		t.Fatal(err)
	}
	// A lifecycle operation of the cluster is running.
	if _, err := store.pool.Exec(ctx, `UPDATE pipeline_runs SET cluster_resource_id = 'lab', status = $1 WHERE id = 'run'`, domain.OperationRunning); err != nil {
		t.Fatal(err)
	}
	if err := store.StartResourceBenchmark(ctx, "bench_busy", "lab", "admin"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a benchmark started during a lifecycle operation: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE pipeline_runs SET status = $1 WHERE id = 'run'`, domain.OperationSucceeded); err != nil {
		t.Fatal(err)
	}
	if err := store.StartResourceBenchmark(ctx, "bench_1", "lab", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := store.StartResourceBenchmark(ctx, "bench_2", "lab", "admin"); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second benchmark started: %v", err)
	}
	var busy bool
	if err := store.pool.QueryRow(ctx, clusterBusyQuery, "lab", domain.OperationQueued, domain.OperationRunning).Scan(&busy); err != nil || !busy {
		t.Fatalf("maintenance could start during a benchmark: %v %v", busy, err)
	}
	for _, percent := range []int{40, 20, 140} {
		if err := store.SetResourceBenchmarkProgress(ctx, "bench_1", percent, "Measuring"); err != nil {
			t.Fatal(err)
		}
	}
	benchmarks, err := store.ListResourceBenchmarks(ctx, "lab", 10)
	if err != nil || len(benchmarks) != 1 || benchmarks[0].ClusterID != "lab" || benchmarks[0].ResourceID != "lab" || benchmarks[0].Percent != 100 || benchmarks[0].Stage != "Measuring" || benchmarks[0].RequestedBy != "admin" || benchmarks[0].Status != "running" {
		t.Fatalf("running benchmark: %+v %v", benchmarks, err)
	}
	if err := store.FinishResourceBenchmark(ctx, "bench_1", json.RawMessage(`{"score":57}`), ""); err != nil {
		t.Fatal(err)
	}
	if err := store.StartResourceBenchmark(ctx, "bench_2", "lab", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := store.FailInterruptedResourceBenchmarks(ctx); err != nil {
		t.Fatal(err)
	}
	benchmarks, err = store.ListResourceBenchmarks(ctx, "lab", 10)
	if err != nil || len(benchmarks) != 2 {
		t.Fatalf("benchmarks: %+v %v", benchmarks, err)
	}
	interrupted, finished := benchmarks[0], benchmarks[1]
	if interrupted.ID != "bench_2" || interrupted.Status != "failed" || !strings.Contains(interrupted.Error, "restarted") || interrupted.FinishedAt == nil {
		t.Fatalf("interrupted benchmark: %+v", interrupted)
	}
	if finished.Status != "succeeded" || string(finished.Result) != `{"score": 57}` || finished.Stage != "" {
		t.Fatalf("finished benchmark: %+v %s", finished, finished.Result)
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM managed_resources WHERE id = 'lab'`); err == nil {
		if benchmarks, _ := store.ListResourceBenchmarks(ctx, "lab", 10); len(benchmarks) != 0 {
			t.Fatal("the benchmarks outlived their cluster")
		}
	}
}
