package api

import (
	"context"
	"errors"
	"io"
	"net/http"

	"kubephos.dev/kubephos/internal/clusterbenchmark"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/storage"
)

func (s *Server) benchmarkVMResource(w http.ResponseWriter, r *http.Request) (domain.ManagedResource, bool) {
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) || err == nil && (resource.Kind != "vm" || resource.Status == "deleted") {
		writeError(w, http.StatusNotFound, "not_found", "VM not found.")
		return domain.ManagedResource{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the VM.")
		return domain.ManagedResource{}, false
	}
	return resource, true
}
func (s *Server) listVMBenchmarks(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.benchmarkVMResource(w, r)
	if !ok {
		return
	}
	items, err := s.store.ListResourceBenchmarks(r.Context(), resource.ID, 10)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the VM benchmarks.")
		return
	}
	if items == nil {
		items = []domain.ResourceBenchmark{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"benchmarks": items, "reference": clusterbenchmark.ReferenceDescription})
}
func (s *Server) startVMBenchmark(w http.ResponseWriter, r *http.Request) {
	resource, ok := s.benchmarkVMResource(w, r)
	if !ok {
		return
	}
	if resource.Status != "ready" {
		writeError(w, http.StatusConflict, "vm_not_ready", "Benchmarks require a ready VM.")
		return
	}
	target, err := s.vmBenchmarkTarget(r.Context(), resource)
	if err != nil {
		writeError(w, http.StatusConflict, "benchmark_unavailable", "Verified SSH access for this VM is unavailable.")
		return
	}
	benchmarkID := id.New("bench")
	if err := s.store.StartResourceBenchmark(r.Context(), benchmarkID, resource.ID, requestUser(r).ID); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			writeError(w, http.StatusConflict, "vm_in_use", "A benchmark needs a VM without active operations or benchmarks.")
		} else {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not start the VM benchmark.")
		}
		return
	}
	go s.runResourceBenchmark(benchmarkID, benchmarkTimeout, func(ctx context.Context, progress clusterbenchmark.Progress) (clusterbenchmark.Result, error) {
		remote := func(ctx context.Context, command string, input io.Reader) (string, error) {
			return s.terminalSSH.RunWithInput(ctx, target.SSH, target.PrivateKey, command, input)
		}
		return clusterbenchmark.RunMachine(ctx, target.Name, remote, clusterbenchmark.BundledMachineBinary, progress)
	})
	writeJSON(w, http.StatusAccepted, map[string]string{"id": benchmarkID})
}
func (s *Server) vmBenchmarkTarget(ctx context.Context, resource domain.ManagedResource) (terminalTarget, error) {
	if resource.Kind != "vm" || resource.PipelineRunID == "" {
		return terminalTarget{}, errors.New("VM machine lifecycle unavailable")
	}
	machines, err := s.store.GetPipelineRunArtifactFromStage(ctx, resource.PipelineRunID, "machine", "machine-set")
	if err != nil {
		return terminalTarget{}, err
	}
	access, err := s.store.GetPipelineRunArtifactFromStage(ctx, resource.PipelineRunID, "machine", "machine-access")
	if err != nil {
		return terminalTarget{}, err
	}
	if machines.VerifiedAt.IsZero() || access.VerifiedAt.IsZero() {
		return terminalTarget{}, errors.New("VM machine artifacts are unverified")
	}
	return s.loadTerminalTarget(ctx, resource.WorkspaceID, machines.ID, access.ID, 0)
}
