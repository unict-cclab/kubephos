package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/testutil"
)

// A person runs one experiment at a time on a cluster, and experiments on different
// clusters at the same time; an experiment configuration runs once at a time on a cluster,
// whoever starts it.
func TestAPersonRunsOneRunAtATimePerCluster(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if _, err := store.pool.Exec(ctx, `INSERT INTO provider_connections(id,name,provider,plugin_id,configuration) VALUES('conn','Proxmox','proxmox','test','{}');
		INSERT INTO users(id,username,role) VALUES('alice','alice','user'),('bob','bob','user'),('carol','carol','user'),('dave','dave','user')`); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("a", 64)
	pipeline := domain.Pipeline{ID: "pipe", WorkspaceID: "ws_default", Name: "experiment", Hash: hash, Validation: domain.ValidationReport{Valid: true}, Resolution: domain.PipelineResolution{Result: domain.ArtifactContract{Type: "ClusterConnection", Version: "v1alpha1"}}}
	for index, cluster := range []string{"cluster-a", "cluster-b"} {
		pipeline.ID, pipeline.Name = "pipe-"+cluster, "experiment on "+cluster
		creation := domain.PipelineRun{ID: "create-" + cluster, PipelineID: pipeline.ID, WorkspaceID: pipeline.WorkspaceID, Name: pipeline.Name, PipelineHash: hash, ResultType: "ClusterConnection", ResultVersion: "v1alpha1"}
		resource := domain.ManagedResource{ID: cluster, WorkspaceID: "ws_default", Name: cluster, Kind: "kubernetes-cluster", Provider: "proxmox", ConnectionID: "conn", PluginID: "test", PluginVersion: "1.0.0", Spec: json.RawMessage(`{}`)}
		if _, err := store.CreateManagedPipelineResource(ctx, resource, pipeline, creation, nil); err != nil {
			t.Fatal(index, err)
		}
	}
	if _, err := store.pool.Exec(ctx, `UPDATE pipeline_runs SET status = 'succeeded'`); err != nil {
		t.Fatal(err)
	}
	queue := func(id, owner, cluster, namespace string) {
		t.Helper()
		run := domain.PipelineRun{ID: id, PipelineID: "pipe-cluster-a", WorkspaceID: "ws_default", Name: id, PipelineHash: hash, ResultType: "ClusterConnection", ResultVersion: "v1alpha1", OwnerUserID: owner, ClusterResourceID: cluster, IsolationMode: "namespaced", ApplicationNamespace: namespace}
		if _, err := store.CreatePipelineRun(ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	claimAll := func() []string {
		t.Helper()
		var claimed []string
		for {
			run, found, err := store.ClaimPipelineRun(ctx, "worker")
			if err != nil {
				t.Fatal(err)
			}
			if !found {
				slices.Sort(claimed)
				return claimed
			}
			claimed = append(claimed, run.ID)
		}
	}
	queue("alice-a", "alice", "cluster-a", "shop-1")
	if claimed := claimAll(); !slices.Equal(claimed, []string{"alice-a"}) {
		t.Fatalf("claimed %v", claimed)
	}
	queue("alice-a-again", "alice", "cluster-a", "shop-2")
	queue("alice-b", "alice", "cluster-b", "shop-3")
	queue("bob-a", "bob", "cluster-a", "shop-4")
	if claimed := claimAll(); !slices.Equal(claimed, []string{"alice-b", "bob-a"}) {
		t.Fatalf("claimed %v: alice must wait only for her run on the same cluster", claimed)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE pipeline_runs SET status = 'succeeded' WHERE id = 'alice-a'`); err != nil {
		t.Fatal(err)
	}
	if claimed := claimAll(); !slices.Equal(claimed, []string{"alice-a-again"}) {
		t.Fatalf("claimed %v after the first run on the cluster ended", claimed)
	}

	// Carol and Dave start the same experiment configuration on cluster A.
	if _, err := store.pool.Exec(ctx, `
		INSERT INTO experiment_configurations(id,workspace_id,cluster_resource_id,owner_user_id,name,application_ref,application_digest,definition,validation)
		VALUES('shop','ws_default','cluster-a','carol','shop','catalog://shop','sha256:shop','{}','{}')`); err != nil {
		t.Fatal(err)
	}
	for _, person := range []string{"carol", "dave"} {
		queue(person+"-shop", person, "cluster-a", "shop-"+person)
		id := person + "-shop"
		for _, statement := range []string{
			`INSERT INTO experiments(id,workspace_id,owner_user_id,name,status,result_type,result_version) VALUES($1,'ws_default',$2,'shop','queued','ClusterConnection','v1alpha1')`,
			`INSERT INTO experiment_variants(id,experiment_id,position,name,display_alias,pipeline_id,configuration_id) VALUES($1,$1,1,'shop','A','pipe-cluster-a','shop')`,
			`INSERT INTO experiment_trials(id,variant_id,position,status,pipeline_run_id) VALUES($1,$1,1,'queued',$1)`,
		} {
			arguments := []any{id}
			if strings.Contains(statement, "$2") {
				arguments = append(arguments, person)
			}
			if _, err := store.pool.Exec(ctx, statement, arguments...); err != nil {
				t.Fatal(err)
			}
		}
	}
	if claimed := claimAll(); !slices.Equal(claimed, []string{"carol-shop"}) {
		t.Fatalf("claimed %v: the same experiment ran twice on one cluster", claimed)
	}
}
