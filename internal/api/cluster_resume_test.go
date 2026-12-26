package api

import (
	"encoding/json"
	"reflect"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

const topologyPlugin, k3sPlugin, meshPlugin = "io.kubephos.infrastructure.proxmox.topology", "io.kubephos.cluster.k3s.bootstrap", "io.kubephos.cluster.cilium.mesh"

func twoMemberProvisioning() domain.PipelineDefinition {
	return domain.PipelineDefinition{Stages: []domain.PipelineStage{
		{ID: "c1-machines", PluginID: topologyPlugin}, {ID: "c1-kubernetes", PluginID: k3sPlugin},
		{ID: "c2-machines", PluginID: topologyPlugin}, {ID: "c2-kubernetes", PluginID: k3sPlugin},
		{ID: "mesh", PluginID: meshPlugin},
	}}
}

func stage(id, plugin, status, operation string) domain.PipelineRunStage {
	return domain.PipelineRunStage{StageID: id, PluginID: plugin, Title: "Provision " + id, Status: status, OperationID: operation}
}

// The second member failed while its machines were created: the first member stays,
// the second one's half-created machines are removed, then it is provisioned again.
func TestAFailedMemberResumesWithoutRecreatingTheOthers(t *testing.T) {
	run := domain.PipelineRun{Status: domain.OperationFailed, Stages: []domain.PipelineRunStage{
		stage("c1-machines", topologyPlugin, domain.StepSucceeded, "op-c1-machines"), stage("c1-kubernetes", k3sPlugin, domain.StepSucceeded, "op-c1-kubernetes"),
		stage("c2-machines", topologyPlugin, domain.StepFailed, "op-c2-machines"), stage("c2-kubernetes", k3sPlugin, domain.StepPending, ""),
		stage("mesh", meshPlugin, domain.StepPending, ""),
	}}
	resume, ok := resumeFailedStages(run, domain.PipelineDefinition{}, twoMemberProvisioning())
	if !ok || !reflect.DeepEqual(resume.Reused, []string{"c1-machines", "c1-kubernetes"}) {
		t.Fatalf("resume %+v %v", resume, ok)
	}
	if len(resume.Cleanup) != 1 || resume.Cleanup[0] != (clusterCleanupTarget{StageID: "cleanup-c2-machines", Title: "Remove provision c2-machines", OperationID: "op-c2-machines"}) {
		t.Fatalf("cleanup %+v", resume.Cleanup)
	}
}

// Inside a member, the completed stages stay too: only the failed stage and the ones
// another failure interrupted are removed, the last one first.
func TestAResumeKeepsTheCompletedStagesOfAFailedMember(t *testing.T) {
	run := domain.PipelineRun{Status: domain.OperationFailed, Stages: []domain.PipelineRunStage{
		stage("c1-machines", topologyPlugin, domain.StepSucceeded, "op-c1-machines"), stage("c1-kubernetes", k3sPlugin, domain.StepCanceled, "op-c1-kubernetes"),
		stage("c2-machines", topologyPlugin, domain.StepSucceeded, "op-c2-machines"), stage("c2-kubernetes", k3sPlugin, domain.StepFailed, "op-c2-kubernetes"),
		stage("mesh", meshPlugin, domain.StepPending, ""),
	}}
	resume, ok := resumeFailedStages(run, domain.PipelineDefinition{}, twoMemberProvisioning())
	if !ok || !reflect.DeepEqual(resume.Reused, []string{"c1-machines", "c2-machines"}) {
		t.Fatalf("resume %+v %v", resume, ok)
	}
	var removed []string
	for _, target := range resume.Cleanup {
		removed = append(removed, target.OperationID)
	}
	if !reflect.DeepEqual(removed, []string{"op-c2-kubernetes", "op-c1-kubernetes"}) {
		t.Fatalf("cleanup order %v", removed)
	}
}

// The mesh runs again as it is, as a mesh retry does, and completed cleanups of an earlier
// attempt do not run again.
func TestAResumeRunsTheMeshAgainAndSkipsCompletedCleanups(t *testing.T) {
	run := domain.PipelineRun{Status: domain.OperationCanceled, Stages: []domain.PipelineRunStage{
		stage("cleanup-c2-machines", topologyPlugin, domain.StepSucceeded, "op-cleanup"),
		stage("c1-machines", topologyPlugin, domain.StepSucceeded, "op-c1-machines"), stage("c1-kubernetes", k3sPlugin, domain.StepSucceeded, "op-c1-kubernetes"),
		stage("c2-machines", topologyPlugin, domain.StepSucceeded, "op-c2-machines"), stage("c2-kubernetes", k3sPlugin, domain.StepSucceeded, "op-c2-kubernetes"),
		stage("mesh", meshPlugin, domain.StepFailed, "op-mesh"),
	}}
	resume, ok := resumeFailedStages(run, domain.PipelineDefinition{}, twoMemberProvisioning())
	if !ok || len(resume.Reused) != 4 || len(resume.Cleanup) != 0 {
		t.Fatalf("resume %+v %v", resume, ok)
	}
}

// Anything uncertain starts over: a cleanup that failed, nothing completed, a workflow
// that changed its stages or plugins, a run that did not fail.
func TestAnUncertainRunStartsOver(t *testing.T) {
	completed := stage("c1-machines", topologyPlugin, domain.StepSucceeded, "op-c1-machines")
	failed := stage("c2-machines", topologyPlugin, domain.StepFailed, "op-c2-machines")
	rest := []domain.PipelineRunStage{stage("c1-kubernetes", k3sPlugin, domain.StepSucceeded, "op"), stage("c2-kubernetes", k3sPlugin, domain.StepPending, ""), stage("mesh", meshPlugin, domain.StepPending, "")}
	runs := map[string]domain.PipelineRun{
		"lost cleanup":    {Status: domain.OperationFailed, Stages: append([]domain.PipelineRunStage{stage("cleanup-c1-machines", topologyPlugin, domain.StepFailed, "op-cleanup"), completed, failed}, rest...)},
		"nothing reused":  {Status: domain.OperationFailed, Stages: []domain.PipelineRunStage{stage("c1-machines", topologyPlugin, domain.StepFailed, "op"), stage("c1-kubernetes", k3sPlugin, domain.StepPending, ""), stage("c2-machines", topologyPlugin, domain.StepPending, ""), stage("c2-kubernetes", k3sPlugin, domain.StepPending, ""), stage("mesh", meshPlugin, domain.StepPending, "")}},
		"other stages":    {Status: domain.OperationFailed, Stages: append([]domain.PipelineRunStage{completed, failed}, rest[:2]...)},
		"other plugin":    {Status: domain.OperationFailed, Stages: append([]domain.PipelineRunStage{stage("c1-machines", "io.example.machines", domain.StepSucceeded, "op"), failed}, rest...)},
		"run not failed":  {Status: domain.OperationSucceeded, Stages: append([]domain.PipelineRunStage{completed, failed}, rest...)},
		"run still going": {Status: domain.OperationRunning, Stages: append([]domain.PipelineRunStage{completed, failed}, rest...)},
	}
	for name, run := range runs {
		if resume, ok := resumeFailedStages(run, domain.PipelineDefinition{}, twoMemberProvisioning()); ok {
			t.Errorf("%s resumed: %+v", name, resume)
		}
	}
}

// A resume whose cleanup failed resumes again: the unfinished cleanups of that attempt run
// first, on what they were removing, and the stages it reused stay as they are.
func TestAResumeWhoseCleanupFailedResumesAgain(t *testing.T) {
	run := domain.PipelineRun{Status: domain.OperationFailed, Stages: []domain.PipelineRunStage{
		stage("cleanup-c2-machines", topologyPlugin, domain.StepSucceeded, "op-cleanup-c2"),
		stage("cleanup-c1-kubernetes", k3sPlugin, domain.StepFailed, "op-cleanup-c1"),
		stage("c1-machines", topologyPlugin, domain.StepSucceeded, "op-c1-machines"), stage("c1-kubernetes", k3sPlugin, domain.StepPending, ""),
		stage("c2-machines", topologyPlugin, domain.StepPending, ""), stage("c2-kubernetes", k3sPlugin, domain.StepPending, ""),
		stage("mesh", meshPlugin, domain.StepPending, ""),
	}}
	definition := domain.PipelineDefinition{Stages: []domain.PipelineStage{
		{ID: "cleanup-c2-machines", Spec: json.RawMessage(`{"sourceOperationId":"op-old-c2-machines"}`)},
		{ID: "cleanup-c1-kubernetes", Spec: json.RawMessage(`{"sourceOperationId":"op-old-c1-kubernetes"}`)},
	}}
	resume, ok := resumeFailedStages(run, definition, twoMemberProvisioning())
	if !ok || !reflect.DeepEqual(resume.Reused, []string{"c1-machines"}) {
		t.Fatalf("resume %+v %v", resume, ok)
	}
	if len(resume.Cleanup) != 1 || resume.Cleanup[0].StageID != "cleanup-c1-kubernetes" || resume.Cleanup[0].OperationID != "op-old-c1-kubernetes" {
		t.Fatalf("cleanup %+v", resume.Cleanup)
	}
}

// On 22/12/2026 a retry of six clusters failed while its cleanups were still waiting: one
// stage had run again, one had been refused by its precheck. The complete clusters stay, and
// each failed stage is cleaned up once, on the attempt that left something behind.
func TestAResumeWhoseStagesOvertookTheirCleanupsResumesAgain(t *testing.T) {
	provision := domain.PipelineDefinition{Stages: []domain.PipelineStage{
		{ID: "c1-machines", PluginID: topologyPlugin}, {ID: "c1-kubernetes", PluginID: k3sPlugin}, {ID: "c1-observability", PluginID: "obs"},
		{ID: "c2-machines", PluginID: topologyPlugin}, {ID: "c2-kubernetes", PluginID: k3sPlugin}, {ID: "c2-observability", PluginID: "obs"},
		{ID: "c3-machines", PluginID: topologyPlugin}, {ID: "c3-kubernetes", PluginID: k3sPlugin}, {ID: "c3-observability", PluginID: "obs"},
		{ID: "c4-machines", PluginID: topologyPlugin}, {ID: "c4-kubernetes", PluginID: k3sPlugin}, {ID: "c4-observability", PluginID: "obs"},
		{ID: "mesh", PluginID: meshPlugin},
	}}
	run := domain.PipelineRun{Status: domain.OperationFailed, Stages: []domain.PipelineRunStage{
		stage("cleanup-c4-machines", topologyPlugin, domain.StepSucceeded, "op-cleanup"),
		stage("cleanup-c3-observability", "obs", domain.StepPending, ""), stage("cleanup-c2-observability", "obs", domain.StepPending, ""),
		stage("c1-machines", topologyPlugin, domain.StepSucceeded, "m1"), stage("c1-kubernetes", k3sPlugin, domain.StepSucceeded, "k1"), stage("c1-observability", "obs", domain.StepSucceeded, "o1"),
		stage("c2-machines", topologyPlugin, domain.StepSucceeded, "m2"), stage("c2-kubernetes", k3sPlugin, domain.StepSucceeded, "k2"), stage("c2-observability", "obs", domain.StepCanceled, "o2-second"),
		// The precheck refused this one: withoutUnstartedOperations forgot its operation.
		stage("c3-machines", topologyPlugin, domain.StepSucceeded, "m3"), stage("c3-kubernetes", k3sPlugin, domain.StepSucceeded, "k3"), stage("c3-observability", "obs", domain.StepFailed, ""),
		stage("c4-machines", topologyPlugin, domain.StepPending, ""), stage("c4-kubernetes", k3sPlugin, domain.StepPending, ""), stage("c4-observability", "obs", domain.StepPending, ""),
		stage("mesh", meshPlugin, domain.StepPending, ""),
	}}
	definition := domain.PipelineDefinition{Stages: []domain.PipelineStage{
		{ID: "cleanup-c4-machines", Spec: json.RawMessage(`{"sourceOperationId":"m4-first"}`)},
		{ID: "cleanup-c3-observability", Spec: json.RawMessage(`{"sourceOperationId":"o3-first"}`)},
		{ID: "cleanup-c2-observability", Spec: json.RawMessage(`{"sourceOperationId":"o2-first"}`)},
	}}
	resume, ok := resumeFailedStages(run, definition, provision)
	if !ok {
		t.Fatal("the complete clusters would be recreated")
	}
	if !reflect.DeepEqual(resume.Reused, []string{"c1-machines", "c1-kubernetes", "c1-observability", "c2-machines", "c2-kubernetes", "c3-machines", "c3-kubernetes"}) {
		t.Fatalf("reused %v", resume.Reused)
	}
	removed := map[string]string{}
	for _, target := range resume.Cleanup {
		removed[target.StageID] = target.OperationID
	}
	if !reflect.DeepEqual(removed, map[string]string{"cleanup-c3-observability": "o3-first", "cleanup-c2-observability": "o2-second"}) || len(resume.Cleanup) != 2 {
		t.Fatalf("cleanup %+v", resume.Cleanup)
	}
}

func TestAnOperationStartsOncePastItsPrecheck(t *testing.T) {
	healthy, unhealthy := json.RawMessage(`{"status":"healthy"}`), json.RawMessage(`{"status":"unhealthy"}`)
	for name, test := range map[string]struct {
		operation domain.Operation
		want      bool
	}{
		"refused by its precheck":  {domain.Operation{Error: "precheck failed: managed observability namespace already exists", Steps: []domain.OperationStep{{Health: unhealthy}}}, false},
		"canceled in its precheck": {domain.Operation{Status: domain.OperationCanceled, Steps: []domain.OperationStep{{}}}, false},
		"canceled while running":   {domain.Operation{Status: domain.OperationCanceled, Steps: []domain.OperationStep{{Health: healthy}}}, true},
		"failed its health gate":   {domain.Operation{Error: "health gate failed: no pods", Steps: []domain.OperationStep{{Health: unhealthy}}}, true},
	} {
		if got := operationStarted(test.operation); got != test.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
