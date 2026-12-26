package api

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"kubephos.dev/kubephos/internal/domain"
)

// Older maintenance runs attempted to install services again. Reuse only the
// original successful owners when the replacement never reached execution.
func (s *Server) maintenanceCleanupRun(ctx context.Context, resource domain.ManagedResource, run domain.PipelineRun) (domain.PipelineRun, error) {
	if resource.Kind != "kubernetes-cluster" || run.ID == resource.PipelineRunID {
		return run, nil
	}
	pipeline, err := s.store.GetPipeline(ctx, run.PipelineID)
	if err != nil {
		return run, err
	}
	maintenance := false
	for _, stage := range pipeline.Definition.Stages {
		if stage.ID != "machines" {
			continue
		}
		var spec struct {
			Reconcile bool `json:"reconcile"`
		}
		if json.Unmarshal(stage.Spec, &spec) == nil {
			maintenance = spec.Reconcile
		}
	}
	if !maintenance {
		return run, nil
	}
	original, err := s.store.GetPipelineRun(ctx, resource.PipelineRunID)
	if err != nil {
		return run, err
	}
	unstarted := map[string]bool{}
	for _, stage := range run.Stages {
		if !maintenanceService(stage.StageID) {
			continue
		}
		if stage.OperationID == "" {
			unstarted[stage.StageID] = true
			continue
		}
		op, err := s.store.GetOperation(ctx, stage.OperationID)
		if err != nil {
			return run, err
		}
		// Precheck failures occur before the Execute call and cannot own resources.
		unstarted[stage.StageID] = op.Status == domain.OperationFailed && strings.HasPrefix(op.Error, "precheck failed:")
	}
	return mergeMaintenanceServices(original, run, unstarted), nil
}

func maintenanceService(id string) bool {
	return id == "storage" || id == "observability" || id == "platform"
}

func mergeMaintenanceServices(original, current domain.PipelineRun, unstarted map[string]bool) domain.PipelineRun {
	current.Stages = append([]domain.PipelineRunStage(nil), current.Stages...)
	for _, old := range original.Stages {
		if !maintenanceService(old.StageID) || old.Status != domain.OperationSucceeded || old.OperationID == "" {
			continue
		}
		found := false
		for i, stage := range current.Stages {
			if stage.StageID != old.StageID {
				continue
			}
			found = true
			if unstarted[stage.StageID] && stage.PluginID == old.PluginID {
				current.Stages[i] = old
			}
		}
		if !found {
			current.Stages = append(current.Stages, old)
		}
	}
	return current
}

// unfinishedChangeOwners completes a failed change of a multi cluster environment with what
// it had not reached yet, so that deleting the environment leaves nothing behind.
func (s *Server) unfinishedChangeOwners(ctx context.Context, resource domain.ManagedResource, run domain.PipelineRun) (domain.PipelineRun, error) {
	if resource.Kind != "kubernetes-cluster" || run.ID == resource.PipelineRunID || resource.PipelineRunID == "" {
		return run, nil
	}
	pipeline, err := s.store.GetPipeline(ctx, run.PipelineID)
	if err != nil {
		return run, err
	}
	if _, change := membershipRetryPrefix(pipeline.Name); !change {
		return run, nil
	}
	original, err := s.store.GetPipelineRun(ctx, resource.PipelineRunID)
	if err != nil {
		return run, err
	}
	return withUnfinishedOwners(original, run, pipeline.Definition, strings.HasPrefix(pipeline.Name, memberRemovalPipelineName)), nil
}

// withUnfinishedOwners returns a failed change whose stages own everything that still exists:
// a stage that never started gives way to the completed one it would have replaced, and a
// cluster whose removal did not finish is removed first, in the order of its cleanups and
// under its own stage IDs, because another cluster may have taken over its number. In a
// removal the clusters are renumbered, but all their stages were reused, so none is missing.
func withUnfinishedOwners(original, current domain.PipelineRun, definition domain.PipelineDefinition, renumbered bool) domain.PipelineRun {
	completed := map[string]domain.PipelineRunStage{}
	for _, stage := range original.Stages {
		if stage.Status == domain.StepSucceeded && stage.OperationID != "" {
			completed[stage.StageID] = stage
		}
	}
	specs := map[string]json.RawMessage{}
	for _, stage := range definition.Stages {
		specs[stage.ID] = stage.Spec
	}
	stages, unfinished := []domain.PipelineRunStage{}, []domain.PipelineRunStage{}
	for _, stage := range current.Stages {
		if cleaned, cleanup := strings.CutPrefix(stage.StageID, "cleanup-"); cleanup {
			var source struct {
				OperationID string `json:"sourceOperationId"`
			}
			if stage.Status != domain.StepSucceeded && json.Unmarshal(specs[stage.StageID], &source) == nil && source.OperationID != "" {
				unfinished = append(unfinished, domain.PipelineRunStage{StageID: "removed-" + cleaned, PluginID: stage.PluginID, Title: strings.TrimPrefix(stage.Title, "Remove "), OperationID: source.OperationID})
			}
			continue
		}
		if owner, ok := completed[stage.StageID]; ok && stage.OperationID == "" && !renumbered {
			stage = owner
		}
		stages = append(stages, stage)
	}
	// Deletion goes from the last stage to the first.
	slices.Reverse(unfinished)
	current.Stages = append(stages, unfinished...)
	return current
}
