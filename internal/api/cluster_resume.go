package api

import (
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
// stages instead of starting over. It can when the cleanups of the run completed, so no
// earlier cluster is left half removed; the new workflow has the same stages with the same
// plugins; and at least one stage completed. Completed stages are reused, except the mesh,
// which always connects the members again; failed or interrupted stages are removed first,
// the last one first.
func resumeFailedStages(run domain.PipelineRun, provision domain.PipelineDefinition) (clusterResume, bool) {
	if run.Status != domain.OperationFailed && run.Status != domain.OperationCanceled {
		return clusterResume{}, false
	}
	plugins := map[string]string{}
	for _, stage := range provision.Stages {
		plugins[stage.ID] = stage.PluginID
	}
	var resume clusterResume
	provisioned := 0
	for _, stage := range run.Stages {
		if strings.HasPrefix(stage.StageID, "cleanup-") || stage.StageID == "prune-machines" {
			if stage.Status != domain.StepSucceeded {
				return clusterResume{}, false
			}
			continue
		}
		if plugin, ok := plugins[stage.StageID]; !ok || plugin != stage.PluginID {
			return clusterResume{}, false
		}
		provisioned++
		if stage.StageID != "mesh" && stage.Status == domain.StepSucceeded && stage.OperationID != "" {
			resume.Reused = append(resume.Reused, stage.StageID)
		}
	}
	if provisioned != len(provision.Stages) || len(resume.Reused) == 0 {
		return clusterResume{}, false
	}
	// The mesh runs again as it is, as a mesh retry does; the other unfinished stages
	// are removed before they run again.
	for _, stage := range slices.Backward(run.Stages) {
		if stage.OperationID == "" || stage.StageID == "mesh" || slices.Contains(resume.Reused, stage.StageID) || strings.HasPrefix(stage.StageID, "cleanup-") || stage.StageID == "prune-machines" {
			continue
		}
		resume.Cleanup = append(resume.Cleanup, clusterCleanupTarget{StageID: "cleanup-" + stage.StageID, Title: "Remove " + strings.ToLower(stage.Title), OperationID: stage.OperationID})
	}
	return resume, true
}
