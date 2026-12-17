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

// A move migrates the VM and keeps the installed service: the clusters that use the
// service find the same registry or storage afterwards.
func TestAServiceMoveMigratesTheVMAndKeepsTheInstalledService(t *testing.T) {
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
	exec(`INSERT INTO pipelines(id,workspace_id,name,definition,resolution,validation,pipeline_hash) VALUES('p','ws_default','harbor','{}','{}','{}',repeat('a',64));
 INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version) VALUES('provision','p','ws_default','provision','succeeded',repeat('a',64),'','');
 INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES('registry','ws_default','registry','harbor','proxmox','test','1','{"node":"pve"}','p','provision');`)
	for i, name := range []string{"machine", "service"} {
		exec(`INSERT INTO operations(id,workspace_id,plugin_id,title,status,spec,plan,validation,plan_hash) VALUES($1,'ws_default',$2,$2,'succeeded','{}','{}','{}',repeat('a',64))`, "owner-"+name, name)
		exec(`INSERT INTO pipeline_run_stages(id,run_id,position,stage_id,plugin_id,title,status,operation_id) VALUES($1,'provision',$2,$3,$3,$3,'succeeded',$4)`, "old-"+name, i+1, name, "owner-"+name)
	}
	move := func(suffix string) (domain.Pipeline, domain.PipelineRun) {
		p := domain.Pipeline{ID: "p-" + suffix, WorkspaceID: "ws_default", Name: suffix, Hash: strings.Repeat("b", 64), Validation: domain.ValidationReport{Valid: true}}
		r := domain.PipelineRun{ID: "r-" + suffix, PipelineID: p.ID, WorkspaceID: p.WorkspaceID, Name: "Maintain registry", PipelineHash: p.Hash}
		for i, name := range []string{"machine", "service"} {
			r.Stages = append(r.Stages, domain.PipelineRunStage{ID: suffix + name, Position: i + 1, StageID: name, PluginID: name, Title: name})
		}
		return p, r
	}
	p, r := move("first")
	if err := store.CreateManagedServiceChange(ctx, "registry", "provision", json.RawMessage(`{"node":"pve-2"}`), p, r); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetPipelineRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range got.Stages {
		switch {
		case stage.StageID == "machine" && (stage.OperationID != "" || stage.Status != domain.StepPending):
			t.Fatalf("the VM is not migrated: %+v", stage)
		case stage.StageID == "service" && (stage.OperationID != "owner-service" || stage.Status != domain.StepSucceeded):
			t.Fatalf("the service is installed again: %+v", stage)
		}
	}
	resource, err := store.GetManagedResource(ctx, "registry")
	var spec struct {
		Node string `json:"node"`
	}
	if err != nil || resource.Status != "maintaining" || json.Unmarshal(resource.Spec, &spec) != nil || spec.Node != "pve-2" {
		t.Fatalf("moving resource: %+v %v", resource, err)
	}
	// One move at a time.
	p, r = move("second")
	if err := store.CreateManagedServiceChange(ctx, "registry", "provision", json.RawMessage(`{"node":"pve-3"}`), p, r); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second move while the first runs: %v", err)
	}
	// Clusters do not move this way.
	exec(`INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES('cluster','ws_default','cluster','kubernetes-cluster','proxmox','test','1','{}','p','provision')`)
	p, r = move("cluster")
	if err := store.CreateManagedServiceChange(ctx, "cluster", "provision", json.RawMessage(`{}`), p, r); !errors.Is(err, ErrConflict) {
		t.Fatalf("a cluster moved as a service: %v", err)
	}
}
