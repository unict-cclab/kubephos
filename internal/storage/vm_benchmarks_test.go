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

func vmBenchmarkStore(t *testing.T) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	_, err = store.pool.Exec(ctx, `INSERT INTO provider_connections(id,name,provider,plugin_id,configuration) VALUES('conn','Proxmox','proxmox','test','{}');INSERT INTO users(id,username,role) VALUES('admin','admin','admin')`)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	pipeline := domain.Pipeline{ID: "pipe_vm", WorkspaceID: "ws_default", Name: "VM", Hash: hash, Validation: domain.ValidationReport{Valid: true}, Resolution: domain.PipelineResolution{Result: domain.ArtifactContract{Type: "MachineSet", Version: "v1alpha1"}}}
	run := domain.PipelineRun{ID: "run_vm", PipelineID: pipeline.ID, WorkspaceID: pipeline.WorkspaceID, Name: "VM", PipelineHash: hash, ResultType: "MachineSet", ResultVersion: "v1alpha1"}
	resource := domain.ManagedResource{ID: "vm", WorkspaceID: "ws_default", Name: "VM", Kind: "vm", Provider: "proxmox", ConnectionID: "conn", PluginID: "test", PluginVersion: "1", Spec: json.RawMessage(`{}`)}
	if _, err := store.CreateManagedPipelineResource(ctx, resource, pipeline, run, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE pipeline_runs SET status='succeeded' WHERE id='run_vm'`); err != nil {
		t.Fatal(err)
	}
	return store
}
func vmDeletion() (domain.Pipeline, domain.PipelineRun) {
	hash := strings.Repeat("b", 64)
	p := domain.Pipeline{ID: "delete_vm", WorkspaceID: "ws_default", Name: "Delete VM", Hash: hash, Validation: domain.ValidationReport{Valid: true}, Resolution: domain.PipelineResolution{Result: domain.ArtifactContract{Type: "MachineSet", Version: "v1alpha1"}}}
	r := domain.PipelineRun{ID: "delete_vm_run", PipelineID: p.ID, WorkspaceID: p.WorkspaceID, Name: p.Name, PipelineHash: hash, ResultType: "MachineSet", ResultVersion: "v1alpha1"}
	return p, r
}
func TestVMBenchmarkSerializesLifecycleAndKeepsHistory(t *testing.T) {
	s := vmBenchmarkStore(t)
	ctx := context.Background()
	if err := s.StartResourceBenchmark(ctx, "bench_vm", "vm", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := s.StartResourceBenchmark(ctx, "second", "vm", "admin"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate benchmark accepted: %v", err)
	}
	p, r := vmDeletion()
	if err := s.CreateManagedPipelineResourceDeletion(ctx, "vm", p, r); !errors.Is(err, ErrConflict) {
		t.Fatalf("deletion during benchmark: %v", err)
	}
	if err := s.CreateManagedServiceRetry(ctx, "vm", "run_vm", json.RawMessage(`{}`), p, r); !errors.Is(err, ErrConflict) {
		t.Fatalf("recreation during benchmark: %v", err)
	}
	if err := s.SetResourceBenchmarkProgress(ctx, "bench_vm", 60, "Measuring"); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishResourceBenchmark(ctx, "bench_vm", json.RawMessage(`{"score":50}`), ""); err != nil {
		t.Fatal(err)
	}
	items, err := s.ListResourceBenchmarks(ctx, "vm", 10)
	if err != nil || len(items) != 1 || items[0].ResourceID != "vm" || items[0].ClusterID != "" || items[0].Status != "succeeded" {
		t.Fatalf("VM result: %+v %v", items, err)
	}
	if err := s.CreateManagedPipelineResourceDeletion(ctx, "vm", p, r); err != nil {
		t.Fatalf("deletion after benchmark: %v", err)
	}
	if err := s.StartResourceBenchmark(ctx, "too_late", "vm", "admin"); !errors.Is(err, ErrConflict) {
		t.Fatalf("benchmark during deletion: %v", err)
	}
}
func TestVMBenchmarkRequiresAReadySupportedResource(t *testing.T) {
	s := vmBenchmarkStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET status='queued' WHERE id='run_vm'`); err != nil {
		t.Fatal(err)
	}
	if err := s.StartResourceBenchmark(ctx, "early", "vm", "admin"); !errors.Is(err, ErrConflict) {
		t.Fatalf("unready benchmark: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET status='succeeded' WHERE id='run_vm';UPDATE managed_resources SET kind='harbor' WHERE id='vm'`); err != nil {
		t.Fatal(err)
	}
	if err := s.StartResourceBenchmark(ctx, "unsupported", "vm", "admin"); !errors.Is(err, ErrConflict) {
		t.Fatalf("unsupported kind: %v", err)
	}
	if err := s.StartResourceBenchmark(ctx, "missing", "absent", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing resource: %v", err)
	}
}

func TestVMBenchmarkAndDeletionCannotStartTogether(t *testing.T) {
	s := vmBenchmarkStore(t)
	ctx := context.Background()
	start := make(chan struct{})
	results := make(chan error, 2)
	p, r := vmDeletion()
	go func() { <-start; results <- s.StartResourceBenchmark(ctx, "bench_race", "vm", "admin") }()
	go func() { <-start; results <- s.CreateManagedPipelineResourceDeletion(ctx, "vm", p, r) }()
	close(start)
	successes := 0
	for range 2 {
		err := <-results
		if err == nil {
			successes++
		} else if !errors.Is(err, ErrConflict) {
			t.Fatalf("unexpected race result: %v", err)
		}
	}
	if successes != 1 {
		t.Fatalf("benchmark and deletion both started: %d", successes)
	}
}
