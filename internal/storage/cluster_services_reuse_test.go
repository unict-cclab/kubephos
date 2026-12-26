package storage

import (
	"context"
	"encoding/json"
	"errors"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/testutil"
	"strings"
	"testing"
)

// reuseFixture stores a provisioned cluster whose five stages succeeded, and builds
// replacement lifecycles for it.
func reuseFixture(t *testing.T) (context.Context, *Store, func(string, ...any), func(string) (domain.Pipeline, domain.PipelineRun)) {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO pipelines(id,workspace_id,name,definition,resolution,validation,pipeline_hash) VALUES('p','ws_default','cluster','{}','{}','{}',repeat('a',64));
 INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version) VALUES('provision','p','ws_default','provision','succeeded',repeat('a',64),'','');
 INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES('cluster','ws_default','cluster','kubernetes-cluster','proxmox','test','1','{}','p','provision');`)
	names := []string{"machines", "kubernetes", "storage", "observability", "platform"}
	for i, name := range names {
		exec(`INSERT INTO operations(id,workspace_id,plugin_id,title,status,spec,plan,validation,plan_hash) VALUES($1,'ws_default',$2,$2,'succeeded','{}','{}','{}',repeat('a',64))`, "owner-"+name, name)
		exec(`INSERT INTO pipeline_run_stages(id,run_id,position,stage_id,plugin_id,title,status,operation_id) VALUES($1,'provision',$2,$3,$3,$3,'succeeded',$4)`, "old-"+name, i+1, name, "owner-"+name)
	}
	makeRun := func(suffix string) (domain.Pipeline, domain.PipelineRun) {
		p := domain.Pipeline{ID: "p-" + suffix, WorkspaceID: "ws_default", Name: suffix, Hash: strings.Repeat("b", 64), Validation: domain.ValidationReport{Valid: true}}
		r := domain.PipelineRun{ID: "r-" + suffix, PipelineID: p.ID, WorkspaceID: p.WorkspaceID, Name: suffix, PipelineHash: p.Hash}
		for i, name := range names {
			r.Stages = append(r.Stages, domain.PipelineRunStage{ID: suffix + name, Position: i + 1, StageID: name, PluginID: name, Title: name})
		}
		return p, r
	}
	return ctx, store, exec, makeRun
}

func TestMaintenanceReusesOnlySuccessfulOriginalServices(t *testing.T) {
	ctx, store, exec, makeRun := reuseFixture(t)
	// A service that failed or changed ownership is not silently adopted.
	exec(`UPDATE operations SET status='failed' WHERE id='owner-storage'`)
	p, r := makeRun("invalid")
	if err := store.CreateManagedClusterMaintenance(ctx, "cluster", "provision", json.RawMessage("{}"), p, r); !errors.Is(err, ErrConflict) {
		t.Fatalf("accepted incomplete service: %v", err)
	}
	exec(`UPDATE operations SET status='succeeded' WHERE id='owner-storage'`)
	p, r = makeRun("valid")
	if err := store.CreateManagedClusterMaintenance(ctx, "cluster", "provision", json.RawMessage("{}"), p, r); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetPipelineRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range got.Stages {
		if stage.StageID == "machines" || stage.StageID == "kubernetes" {
			if stage.OperationID != "" || stage.Status != "pending" {
				t.Fatal("node maintenance skipped", stage)
			}
			continue
		}
		if stage.OperationID != "owner-"+stage.StageID || stage.Status != "succeeded" {
			t.Fatal("service reinstallation queued", stage)
		}
	}
}

func TestComponentChangeReusesEverythingButThePlatform(t *testing.T) {
	ctx, store, _, makeRun := reuseFixture(t)
	p, r := makeRun("components")
	if err := store.CreateManagedClusterComponentChange(ctx, "cluster", "provision", json.RawMessage(`{"components":["prometheus"]}`), p, r, []string{"machines", "kubernetes", "storage", "observability"}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetPipelineRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range got.Stages {
		reused := stage.OperationID == "owner-"+stage.StageID && stage.Status == "succeeded"
		if reused == (stage.StageID == "platform") {
			t.Fatalf("stage %s reused=%v", stage.StageID, reused)
		}
	}
}

func TestMemberRemovalTakesOverRenumberedStagesAndDropsUnusedDependencies(t *testing.T) {
	ctx, store, exec, _ := reuseFixture(t)
	exec(`UPDATE pipeline_run_stages SET stage_id='c1-machines' WHERE id='old-machines';
 UPDATE pipeline_run_stages SET stage_id='c2-machines', plugin_id='machines' WHERE id='old-kubernetes';
 INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,operation_id) VALUES('harbor-a','ws_default','a','harbor','proxmox','test','1','{}','owner-storage'),('harbor-b','ws_default','b','harbor','proxmox','test','1','{}','owner-platform');
 INSERT INTO managed_resource_dependencies(resource_id,depends_on_id,relation) VALUES('cluster','harbor-a','registry'),('cluster','harbor-b','registry');`)
	lifecycle := func(suffix, plugin string) (domain.Pipeline, domain.PipelineRun) {
		p := domain.Pipeline{ID: "p-" + suffix, WorkspaceID: "ws_default", Name: suffix, Hash: strings.Repeat("b", 64), Validation: domain.ValidationReport{Valid: true}}
		r := domain.PipelineRun{ID: "r-" + suffix, PipelineID: p.ID, WorkspaceID: p.WorkspaceID, Name: suffix, PipelineHash: p.Hash, Stages: []domain.PipelineRunStage{
			{ID: suffix + "1", Position: 1, StageID: "cleanup-c1-machines", PluginID: "machines", Title: "cleanup"},
			{ID: suffix + "2", Position: 2, StageID: "c1-machines", PluginID: plugin, Title: "machines"},
		}}
		return p, r
	}
	// The stage that takes over must be of the same kind.
	p, r := lifecycle("other", "platform")
	if err := store.CreateManagedClusterMemberRemoval(ctx, "cluster", "provision", json.RawMessage("{}"), p, r, map[string]string{"c1-machines": "c2-machines"}, []string{"harbor-b"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("reused a stage of another plugin: %v", err)
	}
	p, r = lifecycle("removal", "machines")
	if err := store.CreateManagedClusterMemberRemoval(ctx, "cluster", "provision", json.RawMessage(`{"members":["b"]}`), p, r, map[string]string{"c1-machines": "c2-machines"}, []string{"harbor-b"}); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetPipelineRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	// owner-kubernetes is the operation that ran the former second cluster's stage.
	if got.Stages[0].OperationID != "" || got.Stages[1].OperationID != "owner-kubernetes" || got.Stages[1].Status != "succeeded" {
		t.Fatalf("stages %+v", got.Stages)
	}
	var dependencies string
	if err := store.pool.QueryRow(ctx, `SELECT string_agg(depends_on_id, ',') FROM managed_resource_dependencies WHERE resource_id='cluster'`).Scan(&dependencies); err != nil || dependencies != "harbor-b" {
		t.Fatalf("dependencies %q %v", dependencies, err)
	}
}
