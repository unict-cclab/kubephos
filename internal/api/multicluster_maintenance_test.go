package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

// threeMemberFixture is the saved workflow of an environment with a cluster in the middle.
func threeMemberFixture(t *testing.T) domain.PipelineDefinition {
	t.Helper()
	definition, err := memberAdditionDefinition(meshEnvironmentFixture(), memberStagesFixture(), managedKubernetesClusterInput{Name: "fleet-3", ClusterID: 3, PodCIDR: "10.66.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}
	return definition
}

func stageByID(t *testing.T, definition domain.PipelineDefinition, id string) domain.PipelineStage {
	t.Helper()
	index := slices.IndexFunc(definition.Stages, func(stage domain.PipelineStage) bool { return stage.ID == id })
	if index < 0 {
		t.Fatalf("stage %s is missing", id)
	}
	return definition.Stages[index]
}

func TestAnyClusterCanLeaveTheEnvironment(t *testing.T) {
	for index := range 3 {
		t.Run(fmt.Sprintf("cluster %d", index+1), func(t *testing.T) {
			removed, err := memberRemovalDefinition(threeMemberFixture(t), 3, index)
			if err != nil {
				t.Fatal(err)
			}
			ids := map[string]bool{}
			for _, stage := range removed.Stages {
				// Every dependency and input comes from an earlier stage that still exists.
				for _, dependency := range stage.DependsOn {
					if !ids[dependency] {
						t.Errorf("%s depends on %s", stage.ID, dependency)
					}
				}
				for _, binding := range stage.Bindings {
					if !ids[binding.FromStage] {
						t.Errorf("%s reads %s", stage.ID, binding.FromStage)
					}
				}
				ids[stage.ID] = true
			}
			if len(ids) != 11 || ids["c3-machines"] || !ids["c2-platform"] {
				t.Fatalf("stages %v", ids)
			}
			var spec struct {
				Members []struct {
					Name string `json:"name"`
				} `json:"members"`
			}
			mesh := stageByID(t, removed, "mesh")
			_ = json.Unmarshal(mesh.Spec, &spec)
			names := []string{}
			for _, member := range spec.Members {
				names = append(names, member.Name)
			}
			if !slices.Equal(names, slices.Delete([]string{"fleet-1", "fleet-2", "fleet-3"}, index, index+1)) {
				t.Fatalf("mesh members %v", names)
			}
			// Each member of the mesh reads the outputs of its own, renumbered stages.
			for position := range 2 {
				for _, binding := range meshMemberBindings {
					if !slices.ContainsFunc(mesh.Bindings, func(item domain.PipelineBinding) bool {
						return item.Path == fmt.Sprintf("/members/%d/%s", position, binding.field) && item.FromStage == fmt.Sprintf("c%d-%s", position+1, binding.stage)
					}) {
						t.Errorf("mesh member %d has no %s", position, binding.field)
					}
				}
			}
			if len(mesh.Bindings) != 2*len(meshMemberBindings) {
				t.Errorf("mesh bindings %+v", mesh.Bindings)
			}
			// The first cluster owns the SSH key, the second one shares it.
			first, second := stageByID(t, removed, "c1-machines"), stageByID(t, removed, "c2-machines")
			if len(first.Bindings) != 0 || len(second.Bindings) != 1 || second.Bindings[0].FromStage != "c1-machines" {
				t.Fatalf("SSH key bindings %+v %+v", first.Bindings, second.Bindings)
			}
		})
	}
	if _, err := memberRemovalDefinition(threeMemberFixture(t), 3, 3); err == nil {
		t.Fatal("removed a cluster that does not exist")
	}
}

func TestRemovalReusesTheRenumberedStages(t *testing.T) {
	run := domain.PipelineRun{}
	for _, id := range []string{"cleanup-c3-machines", "c1-machines", "c1-kubernetes", "c2-machines", "c2-kubernetes", "c3-machines", "c3-kubernetes", "mesh"} {
		run.Stages = append(run.Stages, domain.PipelineRunStage{StageID: id, OperationID: "op-" + id, Status: domain.StepSucceeded})
	}
	removed, remaining, previous := stagesWithoutMember(run, 1)
	order := []string{}
	for _, stage := range removed {
		order = append(order, stage.StageID)
	}
	if !slices.Equal(order, []string{"mesh", "c2-kubernetes", "c2-machines"}) {
		t.Fatalf("removal order %v", order)
	}
	if previous["c2-machines"] != "c3-machines" || previous["c1-machines"] != "c1-machines" {
		t.Fatalf("reused stages %v", previous)
	}
	for _, stage := range remaining.Stages {
		if stage.StageID == "c2-machines" && stage.OperationID != "op-c3-machines" {
			t.Fatalf("renumbered stage %+v", stage)
		}
	}
	if run.Stages[1].StageID != "c1-machines" || run.Stages[5].StageID != "c3-machines" {
		t.Fatal("the completed run changed")
	}
}

func TestMaintenanceRunsOnlyTheChangedCluster(t *testing.T) {
	saved := managedKubernetesClusterInput{Name: "fleet-2", ControlPlanes: 1, ManagementPool: managedNodePoolInput{Name: "management", Count: 1}, ApplicationPools: []managedNodePoolInput{{Name: "app", Count: 1}}}
	verified := verifiedTopology{machines: []maintenanceMachine{{VMID: 100, Name: "fleet-2-control-plane-1", Node: "pve"}}, machineSet: domain.Artifact{ID: "art_machines"}, access: domain.Artifact{ID: "art_access"}, marker: strings.Repeat("a", 16)}
	planned := []maintenanceMachine{{VMID: 100, Name: "fleet-2-control-plane-1", Node: "pve-2", Storage: "local-disk"}}
	source := threeMemberFixture(t)
	for _, prune := range []bool{false, true} {
		definition, err := withTopologyMaintenance(source, "c2-", verified, saved, saved, planned, prune)
		if err != nil {
			t.Fatal(err)
		}
		machines := stageByID(t, definition, "c2-machines")
		var spec struct {
			Reconcile        bool                 `json:"reconcile"`
			Prune            bool                 `json:"prune"`
			MachineAccessRef string               `json:"machineAccessRef"`
			PlannedMachines  []maintenanceMachine `json:"plannedMachines"`
		}
		_ = json.Unmarshal(machines.Spec, &spec)
		if !spec.Reconcile || spec.Prune || spec.MachineAccessRef != "art_access" || len(spec.PlannedMachines) != 1 || spec.PlannedMachines[0] != planned[0] || len(machines.Bindings) != 0 {
			t.Fatalf("machine stage %+v %s", machines, machines.Spec)
		}
		var kubernetes map[string]any
		_ = json.Unmarshal(stageByID(t, definition, "c2-kubernetes").Spec, &kubernetes)
		if kubernetes["reconcile"] != true || kubernetes["previousMachineSetRef"] != "art_machines" {
			t.Fatalf("Kubernetes stage %v", kubernetes)
		}
		has := slices.ContainsFunc(definition.Stages, func(stage domain.PipelineStage) bool { return stage.ID == "c2-prune-machines" })
		if has != prune || !isPruneStage("c2-prune-machines") || !isPruneStage("prune-machines") || isPruneStage("c2-machines") {
			t.Fatalf("prune stage present: %v, want %v", has, prune)
		}
		// The other clusters and the services of the changed one are untouched.
		for _, id := range []string{"c1-machines", "c3-machines", "c2-platform", "mesh"} {
			if string(stageByID(t, definition, id).Spec) != string(stageByID(t, source, id).Spec) {
				t.Errorf("%s changed", id)
			}
		}
		// A later change starts again from the provisioning stages, without the prune.
		if later := clusterProvisioningStages(definition); len(later.Stages) != len(source.Stages) {
			t.Fatalf("%d stages after maintenance, want %d", len(later.Stages), len(source.Stages))
		}
	}
	if _, err := withTopologyMaintenance(source, "c9-", verified, saved, saved, planned, false); err == nil {
		t.Fatal("maintained a cluster without stages")
	}
}

func TestDeletingAfterAFailedChangeLeavesNothingBehind(t *testing.T) {
	stage := func(id, operation, status string) domain.PipelineRunStage {
		return domain.PipelineRunStage{StageID: id, OperationID: operation, Status: status}
	}
	list := func(run domain.PipelineRun) string {
		values := []string{}
		for _, stage := range run.Stages {
			values = append(values, stage.StageID+"="+stage.OperationID)
		}
		return strings.Join(values, " ")
	}
	original := domain.PipelineRun{Stages: []domain.PipelineRunStage{stage("c1-machines", "m1", "succeeded"), stage("c2-machines", "m2", "succeeded"), stage("c3-machines", "m3", "succeeded"), stage("mesh", "mesh", "succeeded")}}
	// Maintenance failed on the first cluster: the second one still has its original VMs.
	failed := domain.PipelineRun{Stages: []domain.PipelineRunStage{stage("c1-machines", "new1", "failed"), stage("c2-machines", "", "pending"), stage("c3-machines", "m3", "succeeded"), stage("mesh", "", "pending")}}
	if got := list(withUnfinishedOwners(original, failed, domain.PipelineDefinition{}, false)); got != "c1-machines=new1 c2-machines=m2 c3-machines=m3 mesh=mesh" {
		t.Fatalf("after maintenance: %s", got)
	}
	// The removal of the first cluster stopped before its VMs: they are removed first.
	definition := domain.PipelineDefinition{Stages: []domain.PipelineStage{{ID: "cleanup-mesh", Spec: json.RawMessage(`{"sourceOperationId":"mesh"}`)}, {ID: "cleanup-c1-platform", Spec: json.RawMessage(`{"sourceOperationId":"p1"}`)}, {ID: "cleanup-c1-machines", Spec: json.RawMessage(`{"sourceOperationId":"m1"}`)}}}
	removal := domain.PipelineRun{Stages: []domain.PipelineRunStage{stage("cleanup-mesh", "done", "succeeded"), stage("cleanup-c1-platform", "x", "failed"), stage("cleanup-c1-machines", "", "pending"), stage("c1-machines", "m2", "succeeded"), stage("c2-machines", "m3", "succeeded"), stage("mesh", "", "pending")}}
	if got := list(withUnfinishedOwners(original, removal, definition, true)); got != "c1-machines=m2 c2-machines=m3 mesh= removed-c1-machines=m1 removed-c1-platform=p1" {
		t.Fatalf("after removal: %s", got)
	}
}

func TestOnlyChangesOfSomeClustersContinueFromTheirFailedStage(t *testing.T) {
	for name, want := range map[string]bool{memberRemovalPipelineName + "x": true, memberMaintenancePipelineName + "x": true, memberDiscardPipelineName + "x": true, memberAdditionPipelineName + "x": false, "recreate-managed-x": false, "maintain-cluster_1-x": false} {
		if _, got := membershipRetryPrefix(name); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
