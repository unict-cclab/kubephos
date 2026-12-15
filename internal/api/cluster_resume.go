package api

import (
	"encoding/json"
	"slices"
	"strings"

	"kubephos.dev/kubephos/internal/domain"
)

// clusterResume is how a failed multi cluster workflow continues from its failed stages:
// the completed stages it reuses, and the failed or interrupted ones it removes first.
type clusterResume struct {
	Reused  []string
	Cleanup []clusterCleanupTarget
}

// resumeFailedStages tells whether a failed multi cluster run can continue from its failed
// stages instead of starting over, given the definition of the run and the workflow that
// provisions the environment again. It can when the new workflow has the same stages with
// the same plugins and at least one stage completed. Completed stages are reused, except
// the mesh, which always connects the members again. What is removed first: the cleanups
// the run left unfinished, in their order, then the failed or interrupted stages, the
// last one first.
func resumeFailedStages(run domain.PipelineRun, definition, provision domain.PipelineDefinition) (clusterResume, bool) {
	if run.Status != domain.OperationFailed && run.Status != domain.OperationCanceled {
		return clusterResume{}, false
	}
	plugins := map[string]string{}
	for _, stage := range provision.Stages {
		plugins[stage.ID] = stage.PluginID
	}
	sources := map[string]string{}
	for _, stage := range definition.Stages {
		var spec struct {
			SourceOperationID string `json:"sourceOperationId"`
		}
		if json.Unmarshal(stage.Spec, &spec) == nil {
			sources[stage.ID] = spec.SourceOperationID
		}
	}
	var resume clusterResume
	provisioned := 0
	for _, stage := range run.Stages {
		switch {
		case stage.StageID == "prune-machines":
			if stage.Status != domain.StepSucceeded {
				return clusterResume{}, false
			}
		case strings.HasPrefix(stage.StageID, "cleanup-"):
			if stage.Status == domain.StepSucceeded {
				continue
			}
			// The cleanup of an earlier attempt runs again on what it was removing.
			if sources[stage.StageID] == "" {
				return clusterResume{}, false
			}
			resume.Cleanup = append(resume.Cleanup, clusterCleanupTarget{StageID: stage.StageID, Title: stage.Title, OperationID: sources[stage.StageID]})
		default:
			if plugin, ok := plugins[stage.StageID]; !ok || plugin != stage.PluginID {
				return clusterResume{}, false
			}
			provisioned++
			if stage.StageID != "mesh" && stage.Status == domain.StepSucceeded && stage.OperationID != "" {
				resume.Reused = append(resume.Reused, stage.StageID)
			}
		}
	}
	if provisioned != len(provision.Stages) || len(resume.Reused) == 0 {
		return clusterResume{}, false
	}
	// The mesh runs again as it is, as a mesh retry does; the other unfinished stages
	// are removed before they run again.
	for _, stage := range slices.Backward(run.Stages) {
		if stage.OperationID == "" || stage.StageID == "mesh" || stage.StageID == "prune-machines" || strings.HasPrefix(stage.StageID, "cleanup-") || slices.Contains(resume.Reused, stage.StageID) {
			continue
		}
		target := clusterCleanupTarget{StageID: "cleanup-" + stage.StageID, Title: "Remove " + strings.ToLower(stage.Title), OperationID: stage.OperationID}
		if slices.ContainsFunc(resume.Cleanup, func(existing clusterCleanupTarget) bool { return existing.StageID == target.StageID }) {
			return clusterResume{}, false
		}
		resume.Cleanup = append(resume.Cleanup, target)
	}
	return resume, true
}
