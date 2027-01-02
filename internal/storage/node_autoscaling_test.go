package storage

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"kubephos.dev/kubephos/internal/nodeautoscaling"
	"kubephos.dev/kubephos/internal/testutil"
)

const nodeScalingFixtureSpec = `{"name":"demo","controlPlanes":1,"managementPool":{"name":"management","count":1},"applicationPools":[{"name":"cloud","count":2},{"name":"edge","count":1}]}`

func nodeScalingFixture(t *testing.T) (*Store, PoolAutoscaler) {
	t.Helper()
	ctx, store, exec, _ := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('scaler-admin','scaler-admin','admin')`)
	exec(`UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, json.RawMessage(nodeScalingFixtureSpec))
	p := nodeautoscaling.Policy{ID: "p1", Name: "Pending pods", Kind: "pending-pods", Parameters: json.RawMessage(`{}`)}
	if err := store.SaveClusterAutoscaler(ctx, p, "scaler-admin", true); err != nil {
		t.Fatal(err)
	}
	return store, PoolAutoscaler{ClusterID: "cluster", Settings: nodeautoscaling.Settings{Pool: "cloud", PolicyID: "p1", Enabled: true, MinNodes: 1, MaxNodes: 4, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}}
}
func TestPoolAutoscalingDefaultsBoundsAndProtectedPools(t *testing.T) {
	store, a := nodeScalingFixture(t)
	ctx := t.Context()
	if _, err := store.ClaimPoolAutoscaler(ctx, "lease"); !errors.Is(err, ErrNotFound) {
		t.Fatal("autoscaling enabled without configuration", err)
	}
	if err := store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	settings, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || len(settings) != 1 {
		t.Fatal(settings, err)
	}
	if settings[0].Revision != 1 || settings[0].MaxNodes != 4 {
		t.Fatal(settings)
	}
	for _, name := range []string{"management", "control-plane", "missing"} {
		bad := a
		bad.Pool = name
		if err := store.SavePoolAutoscaler(ctx, bad, "scaler-admin"); !errors.Is(err, ErrConflict) {
			t.Fatal("protected pool accepted", name, err)
		}
	}
	edge := a
	edge.Pool = "edge"
	edge.MaxNodes = 7
	if err := store.SavePoolAutoscaler(ctx, edge, "scaler-admin"); err == nil {
		t.Fatal("combined maxima over 12 accepted")
	}
	edge.MaxNodes = 6
	if err := store.SavePoolAutoscaler(ctx, edge, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePoolAutoscaler(ctx, a, "scaler-admin"); !errors.Is(err, ErrConflict) {
		t.Fatal("stale revision accepted", err)
	}
	policy, err := store.GetClusterAutoscaler(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveClusterAutoscaler(ctx, policy, "scaler-admin", false); !errors.Is(err, ErrConflict) {
		t.Fatal("in-use policy modified", err)
	}
	if err = store.DeleteClusterAutoscaler(ctx, "p1"); !errors.Is(err, ErrConflict) {
		t.Fatal("assigned policy deleted", err)
	}
}
func TestPoolAutoscalingClaimsAndSettingChangesInvalidateDecision(t *testing.T) {
	store, a := nodeScalingFixture(t)
	ctx := t.Context()
	if err := store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	claimed := make(chan PoolAutoscaler, 8)
	errs := make(chan error, 8)
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			a, err := store.ClaimPoolAutoscaler(ctx, "one")
			if err == nil {
				claimed <- a
			} else if !errors.Is(err, ErrNotFound) {
				errs <- err
			}
		}()
	}
	group.Wait()
	close(claimed)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed %d times", len(claimed))
	}
	a = <-claimed
	stable, err := store.ObservePoolScaleDown(ctx, a, true)
	if err != nil || stable {
		t.Fatal("cooldown skipped", stable, err)
	}
	if _, err = store.pool.Exec(ctx, `UPDATE pool_autoscalers SET empty_since=now()-interval '301 seconds' WHERE id=$1`, a.ID); err != nil {
		t.Fatal(err)
	}
	stable, err = store.ObservePoolScaleDown(ctx, a, true)
	if err != nil || !stable {
		t.Fatal("persistent cooldown lost", stable, err)
	}
	if err = store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ObservePoolScaleDown(ctx, a, true); !errors.Is(err, ErrConflict) {
		t.Fatal("old lease still valid", err)
	}
	list, _ := store.ListPoolAutoscalers(ctx, "cluster")
	if list[0].Revision != 2 {
		t.Fatal(list)
	}
}
func TestPoolScalingQueuesAtomicallyAndPreservesServices(t *testing.T) {
	ctx, store, exec, makeRun := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('admin','admin','admin')`)
	exec(`UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, json.RawMessage(nodeScalingFixtureSpec))
	policy := nodeautoscaling.Policy{ID: "p1", Name: "Pending", Kind: "pending-pods", Parameters: json.RawMessage(`{}`)}
	if err := store.SaveClusterAutoscaler(ctx, policy, "admin", true); err != nil {
		t.Fatal(err)
	}
	a := PoolAutoscaler{ClusterID: "cluster", Settings: nodeautoscaling.Settings{Pool: "cloud", Enabled: true, PolicyID: "p1", MinNodes: 1, MaxNodes: 4, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}}
	if err := store.SavePoolAutoscaler(ctx, a, "admin"); err != nil {
		t.Fatal(err)
	}
	a, err := store.ClaimPoolAutoscaler(ctx, "lease")
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version,cluster_resource_id) VALUES('active','p','ws_default','experiment','running',repeat('c',64),'','', 'cluster');
 INSERT INTO experiments(id,workspace_id,owner_user_id,name,status,result_type,result_version) VALUES('experiment','ws_default','admin','suite','running','','');
 INSERT INTO experiment_variants(id,experiment_id,position,name,display_alias) VALUES('variant','experiment',1,'strategy','strategy');
 INSERT INTO experiment_trials(id,variant_id,position,status,pipeline_run_id) VALUES('trial','variant',1,'running','active')`)
	exec(`INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version,cluster_resource_id,scheduled_for) VALUES('waiting','p','ws_default','next experiment','queued',repeat('c',64),'','', 'cluster', now()-interval '1 minute');
 INSERT INTO experiment_variants(id,experiment_id,position,name,display_alias) VALUES('waiting-variant','experiment',2,'next strategy','next strategy');
 INSERT INTO experiment_trials(id,variant_id,position,status,pipeline_run_id) VALUES('waiting-trial','waiting-variant',1,'queued','waiting')`)
	if available, err := store.PoolAutoscalingAvailable(ctx, "cluster"); err != nil || !available {
		t.Fatal("experiment prevents scaling", available, err)
	}
	pManual, rManual := makeRun("manual")
	if err := store.CreateManagedClusterMaintenance(ctx, "cluster", "provision", json.RawMessage(nodeScalingFixtureSpec), pManual, rManual); !errors.Is(err, ErrConflict) {
		t.Fatal("manual maintenance allowed during experiment", err)
	}
	guard := PoolScaleGuard{Autoscaler: a, Previous: 2, Desired: 3, Reason: "Pending pods", ExpectedSpec: json.RawMessage(nodeScalingFixtureSpec)}
	p, r := makeRun("scale")
	stale := guard
	stale.Autoscaler.Revision++
	if err = store.CreatePoolScaling(ctx, "cluster", "provision", json.RawMessage(nodeScalingFixtureSpec), p, r, []string{"storage", "observability", "platform"}, stale); !errors.Is(err, ErrConflict) {
		t.Fatal("stale decision accepted", err)
	}
	changed := guard
	changed.ExpectedSpec = json.RawMessage(`{}`)
	if err = store.CreatePoolScaling(ctx, "cluster", "provision", json.RawMessage(nodeScalingFixtureSpec), p, r, []string{"storage", "observability", "platform"}, changed); !errors.Is(err, ErrConflict) {
		t.Fatal("changed cluster spec overwritten", err)
	}
	if err = store.CreatePoolScaling(ctx, "cluster", "provision", json.RawMessage(nodeScalingFixtureSpec), p, r, []string{"storage", "observability", "platform"}, guard); err != nil {
		t.Fatal(err)
	}
	// A running trial can keep heartbeating and finish while a scale workflow is queued.
	exec(`UPDATE pipeline_runs SET status='running' WHERE id='active'`)
	exec(`UPDATE pipeline_runs SET status='succeeded' WHERE id='active'`)
	exec(`UPDATE experiment_trials SET status='succeeded' WHERE id='trial'`)
	claimed, found, claimErr := store.ClaimPipelineRun(ctx, "worker")
	if claimErr != nil || !found || claimed.ID != r.ID {
		t.Fatal("queued experiment starved scaling workflow", claimed.ID, found, claimErr)
	}
	if _, err := store.pool.Exec(ctx, `INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version,cluster_resource_id) VALUES('new','p','ws_default','experiment','queued',repeat('c',64),'','', 'cluster')`); err == nil {
		t.Fatal("new trial admitted during node reconciliation")
	}
	history, err := store.PoolScalingHistory(ctx, "cluster")
	if err != nil || len(history) != 1 || history[0].DesiredNodes != 3 {
		t.Fatal(history, err)
	}
	run, err := store.GetPipelineRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, stage := range run.Stages {
		if stage.StageID == "storage" && stage.OperationID != "owner-storage" {
			t.Fatal("service ownership changed", stage)
		}
	}
	p2, r2 := makeRun("duplicate")
	if err = store.CreatePoolScaling(ctx, "cluster", "provision", json.RawMessage(nodeScalingFixtureSpec), p2, r2, []string{"storage", "observability", "platform"}, guard); !errors.Is(err, ErrConflict) {
		t.Fatal("concurrent lifecycle accepted", err)
	}
}
func TestPoolScalingPausesDuringUnrelatedClusterLifecycle(t *testing.T) {
	store, _ := nodeScalingFixture(t)
	ctx := t.Context()
	if available, err := store.PoolAutoscalingAvailable(ctx, "cluster"); err != nil || !available {
		t.Fatal(available, err)
	}
	if _, err := store.pool.Exec(ctx, `INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version,cluster_resource_id) VALUES('active','p','ws_default','experiment','running',repeat('c',64),'','', 'cluster')`); err != nil {
		t.Fatal(err)
	}
	if available, err := store.PoolAutoscalingAvailable(ctx, "cluster"); err != nil || available {
		t.Fatal("active cluster accepted", available, err)
	}
}

func TestPoolScalingCanReachAHigherMinimumInOneNodeSteps(t *testing.T) {
	ctx, store, exec, makeRun := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('admin','admin','admin')`)
	exec(`UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, json.RawMessage(nodeScalingFixtureSpec))
	a := PoolAutoscaler{ClusterID: "cluster", Settings: nodeautoscaling.Settings{Pool: "cloud", Enabled: true, PolicyID: nodeautoscaling.DefaultPolicyID, MinNodes: 4, MaxNodes: 5, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}}
	if err := store.SavePoolAutoscaler(ctx, a, "admin"); err != nil {
		t.Fatal("could not raise minimum above current size", err)
	}
	a, err := store.ClaimPoolAutoscaler(ctx, "lease")
	if err != nil {
		t.Fatal(err)
	}
	p, r := makeRun("reach-minimum")
	guard := PoolScaleGuard{Autoscaler: a, Previous: 2, Desired: 3, Reason: "Below minimum", ExpectedSpec: json.RawMessage(nodeScalingFixtureSpec)}
	desired := json.RawMessage(`{"name":"demo","controlPlanes":1,"managementPool":{"name":"management","count":1},"applicationPools":[{"name":"cloud","count":3},{"name":"edge","count":1}]}`)
	for _, count := range []int{1, 4, 6} {
		invalid := guard
		invalid.Desired = count
		if err = store.CreatePoolScaling(ctx, "cluster", "provision", desired, p, r, []string{"storage", "observability", "platform"}, invalid); !errors.Is(err, ErrConflict) {
			t.Fatal("unsafe step accepted", count, err)
		}
	}
	if err = store.CreatePoolScaling(ctx, "cluster", "provision", desired, p, r, []string{"storage", "observability", "platform"}, guard); err != nil {
		t.Fatal("intermediate step below the minimum rejected", err)
	}
	history, err := store.PoolScalingHistory(ctx, "cluster")
	if err != nil || len(history) != 1 || history[0].DesiredNodes != 3 {
		t.Fatal(history, err)
	}
}

func TestDisabledPolicyRecoversReservedNode(t *testing.T) {
	store, a := nodeScalingFixture(t)
	ctx := t.Context()
	if err := store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	a, err := store.ClaimPoolAutoscaler(ctx, "lease")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.ReserveAutoscalingNode(ctx, a, "demo-cloud-2"); err != nil {
		t.Fatal(err)
	}
	a.Enabled = false
	a.PolicyID = ""
	if err = store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.ClaimPoolAutoscaler(ctx, "recover")
	if err != nil || recovered.Enabled || recovered.CordonedNode != "demo-cloud-2" {
		t.Fatal(recovered, err)
	}
	if err = store.ReleaseAutoscalingNode(ctx, recovered, recovered.CordonedNode); err != nil {
		t.Fatal(err)
	}
	if err = store.FinishPoolAutoscaler(ctx, recovered, "disabled", ""); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ClaimPoolAutoscaler(ctx, "again"); !errors.Is(err, ErrNotFound) {
		t.Fatal("disabled policy still evaluated", err)
	}
}
func TestMultiClusterPoolSettingsAreIndependent(t *testing.T) {
	store, a := nodeScalingFixture(t)
	ctx := t.Context()
	raw := json.RawMessage(`{"mode":"multi","members":[{"name":"east","controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":2}]},{"name":"west","controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":1}]}]}`)
	if _, err := store.pool.Exec(ctx, `UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, raw); err != nil {
		t.Fatal(err)
	}
	a.Member = "east"
	if err := store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	a.Member = "west"
	a.MaxNodes = 6
	if err := store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	items, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || len(items) != 2 || items[0].MaxNodes != 4 || items[1].MaxNodes != 6 {
		t.Fatal(items, err)
	}
	a.Member = ""
	if err = store.SavePoolAutoscaler(ctx, a, "scaler-admin"); !errors.Is(err, ErrConflict) {
		t.Fatal("ambiguous member accepted", err)
	}
}

func TestPoolPoliciesTransferDisabledWithoutUsersOrLeases(t *testing.T) {
	source, a := nodeScalingFixture(t)
	ctx := t.Context()
	if err := source.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	// Use a canonical operation ID so the archive follows lifecycle provenance.
	if _, err := source.pool.Exec(ctx, `INSERT INTO operations(id,workspace_id,plugin_id,title,status,spec,plan,validation,plan_hash) VALUES('op_111111111111111111111111','ws_default','test','Fixture','succeeded','{}','{}','{}',repeat('a',64))`); err != nil {
		t.Fatal(err)
	}
	if _, err := source.pool.Exec(ctx, `UPDATE managed_resources SET operation_id='op_111111111111111111111111',pipeline_id=NULL,pipeline_run_id=NULL WHERE id='cluster'`); err != nil {
		t.Fatal(err)
	}
	state, err := source.ExportState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Tables["cluster_autoscaler_policies"]) != 1 || len(state.Tables["pool_autoscalers"]) != 1 {
		t.Fatal("policy configuration missing from transfer")
	}
	target, err := Open(ctx, testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err = target.pool.Exec(ctx, `INSERT INTO users(id,username,role) VALUES('destination','destination','admin')`); err != nil {
		t.Fatal(err)
	}
	if err = target.ImportState(ctx, state, "destination", nil, false, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	settings, err := target.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || len(settings) != 1 || settings[0].Enabled || settings[0].LeaseID != "" || settings[0].MaxNodes != 4 {
		t.Fatal(settings, err)
	}
	policy, err := target.GetClusterAutoscaler(ctx, "p1")
	if err != nil || policy.CreatedBy != "destination" {
		t.Fatal(policy, err)
	}
	var users int
	if err = target.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users); err != nil || users != 1 {
		t.Fatal("users migrated", users, err)
	}
	original, err := source.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || !original[0].Enabled {
		t.Fatal("export changed source settings", original, err)
	}
}

func TestBuiltInPoolPolicyNeedsNoCatalogSetup(t *testing.T) {
	store, a := nodeScalingFixture(t)
	ctx := t.Context()
	policy := nodeautoscaling.DefaultPolicy()
	read, err := store.GetClusterAutoscaler(ctx, policy.ID)
	if err != nil || read.Name != "Pending Pods (Default)" || read.Kind != "pending-pods" || read.Image != "" {
		t.Fatal(read, err)
	}
	var rows int
	if err = store.pool.QueryRow(ctx, `SELECT count(*) FROM cluster_autoscaler_policies WHERE id=$1`, policy.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatal("default was inserted on read", rows, err)
	}
	if _, err = store.ClaimPoolAutoscaler(ctx, "unused"); !errors.Is(err, ErrNotFound) {
		t.Fatal("default activated a pool", err)
	}
	a.PolicyID = policy.ID
	if err = store.SavePoolAutoscaler(ctx, a, "scaler-admin"); err != nil {
		t.Fatal(err)
	}
	settings, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || len(settings) != 1 || settings[0].PolicyID != policy.ID || !settings[0].Enabled {
		t.Fatal(settings, err)
	}
	if err = store.pool.QueryRow(ctx, `SELECT count(*) FROM cluster_autoscaler_policies WHERE id=$1`, policy.ID).Scan(&rows); err != nil || rows != 1 {
		t.Fatal("default reference missing", rows, err)
	}
	listed, err := store.ListClusterAutoscalers(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != "p1" {
		t.Fatal("built-in leaked into custom catalog", listed, err)
	}
	if err = store.SaveClusterAutoscaler(ctx, policy, "scaler-admin", false); !errors.Is(err, ErrConflict) {
		t.Fatal("built-in policy editable", err)
	}
	if err = store.DeleteClusterAutoscaler(ctx, policy.ID); !errors.Is(err, ErrConflict) {
		t.Fatal("built-in policy deletable", err)
	}
}

func TestPoolMaintenanceSavesTopologyAndPoliciesAtomically(t *testing.T) {
	ctx, store, exec, makeRun := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('editor','editor','admin')`)
	exec(`UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, json.RawMessage(nodeScalingFixtureSpec))
	old := PoolAutoscaler{ClusterID: "cluster", Settings: nodeautoscaling.Settings{Pool: "cloud", PolicyID: nodeautoscaling.DefaultPolicyID, Enabled: true, MinNodes: 1, MaxNodes: 4, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}}
	if err := store.SavePoolAutoscaler(ctx, old, "editor"); err != nil {
		t.Fatal(err)
	}
	current, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil {
		t.Fatal(err)
	}
	change := current[0]
	change.MaxNodes = 5
	added := old
	added.Pool = "gpu"
	added.MaxNodes = 2
	desired := json.RawMessage(`{"controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":3},{"name":"edge","count":1},{"name":"gpu","count":1}]}`)
	p, r := makeRun("combined")
	if err = store.CreateManagedClusterMaintenanceWithAutoscaling(ctx, "cluster", "provision", desired, p, r, []PoolAutoscaler{change, added}, "editor"); err != nil {
		t.Fatal(err)
	}
	policies, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || len(policies) != 2 {
		t.Fatal(policies, err)
	}
	if policies[0].Pool != "cloud" || policies[0].MaxNodes != 5 || policies[0].Revision != 2 || policies[1].Pool != "gpu" || !policies[1].Enabled {
		t.Fatal(policies)
	}
	available, err := store.PoolAutoscalingAvailable(ctx, "cluster")
	if err != nil || available {
		t.Fatal("policies can run before maintenance completes", available, err)
	}
}

func TestInvalidPoolMaintenancePolicyRollsBackTopologyAndLifecycle(t *testing.T) {
	ctx, store, exec, makeRun := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('editor','editor','admin')`)
	exec(`UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, json.RawMessage(nodeScalingFixtureSpec))
	original := PoolAutoscaler{ClusterID: "cluster", Settings: nodeautoscaling.Settings{Pool: "cloud", PolicyID: nodeautoscaling.DefaultPolicyID, Enabled: true, MinNodes: 1, MaxNodes: 4, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}}
	if err := store.SavePoolAutoscaler(ctx, original, "editor"); err != nil {
		t.Fatal(err)
	}
	saved, _ := store.ListPoolAutoscalers(ctx, "cluster")
	invalid := saved[0]
	invalid.MinNodes = 0
	p, r := makeRun("invalid-policy")
	desired := json.RawMessage(`{"controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":3},{"name":"edge","count":1}]}`)
	if err := store.CreateManagedClusterMaintenanceWithAutoscaling(ctx, "cluster", "provision", desired, p, r, []PoolAutoscaler{invalid}, "editor"); err == nil {
		t.Fatal("invalid policy accepted")
	}
	var count int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM pipeline_runs WHERE id=$1`, r.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial lifecycle retained", count, err)
	}
	var matches bool
	if err := store.pool.QueryRow(ctx, `SELECT spec=$1::jsonb AND recreation_pipeline_run_id IS NULL FROM managed_resources WHERE id='cluster'`, nodeScalingFixtureSpec).Scan(&matches); err != nil || !matches {
		t.Fatal("topology changed on failure", err)
	}
	after, _ := store.ListPoolAutoscalers(ctx, "cluster")
	if !after[0].Enabled || after[0].Revision != saved[0].Revision {
		t.Fatal("policy changed on failure", after)
	}
}

func TestPoolRemovalRetiresOnlyItsAutoscalingPolicy(t *testing.T) {
	ctx, store, exec, makeRun := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('editor','editor','admin')`)
	exec(`UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, json.RawMessage(nodeScalingFixtureSpec))
	for _, pool := range []string{"cloud", "edge"} {
		a := PoolAutoscaler{ClusterID: "cluster", Settings: nodeautoscaling.Settings{Pool: pool, PolicyID: nodeautoscaling.DefaultPolicyID, Enabled: true, MinNodes: 1, MaxNodes: 3, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}}
		if err := store.SavePoolAutoscaler(ctx, a, "editor"); err != nil {
			t.Fatal(err)
		}
	}
	p, r := makeRun("remove-pool")
	desired := json.RawMessage(`{"controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"edge","count":1}]}`)
	if err := store.CreateManagedClusterMaintenance(ctx, "cluster", "provision", desired, p, r); err != nil {
		t.Fatal(err)
	}
	saved, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || len(saved) != 2 {
		t.Fatal(saved, err)
	}
	if saved[0].Pool != "cloud" || saved[0].Enabled || saved[0].Status != "disabled" || saved[1].Pool != "edge" || !saved[1].Enabled {
		t.Fatal(saved)
	}
}

func TestMultiClusterPoolMaintenanceKeepsMemberPoliciesIndependent(t *testing.T) {
	ctx, store, exec, makeRun := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('editor','editor','admin')`)
	exec(`UPDATE managed_resources SET spec=$1 WHERE id='cluster'`, json.RawMessage(`{"mode":"multi","members":[{"name":"east","controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":2}]},{"name":"west","controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":1}]}]}`))
	for _, member := range []string{"east", "west"} {
		a := PoolAutoscaler{ClusterID: "cluster", Settings: nodeautoscaling.Settings{Member: member, Pool: "cloud", PolicyID: nodeautoscaling.DefaultPolicyID, Enabled: true, MinNodes: 1, MaxNodes: 4, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}}
		if err := store.SavePoolAutoscaler(ctx, a, "editor"); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil {
		t.Fatal(err)
	}
	var update PoolAutoscaler
	for _, value := range saved {
		if value.Member == "west" {
			update = value
		}
	}
	update.MaxNodes = 5
	desired := json.RawMessage(`{"mode":"multi","members":[{"name":"east","controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"edge","count":1}]},{"name":"west","controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":3}]}]}`)
	p, r := makeRun("multi-pool-maintenance")
	if err = store.CreateManagedClusterMemberChangeWithAutoscaling(ctx, "cluster", "provision", desired, p, r, []string{"storage", "observability", "platform"}, []PoolAutoscaler{update}, "editor"); err != nil {
		t.Fatal(err)
	}
	after, err := store.ListPoolAutoscalers(ctx, "cluster")
	if err != nil || len(after) != 2 {
		t.Fatal(after, err)
	}
	for _, value := range after {
		if value.Member == "east" && value.Enabled {
			t.Fatal("removed member pool remained enabled", value)
		}
		if value.Member == "west" && (!value.Enabled || value.MaxNodes != 5 || value.Revision != 2) {
			t.Fatal("other member policy was not saved", value)
		}
	}
}
