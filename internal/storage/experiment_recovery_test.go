package storage

import (
	"context"
	"testing"
)

func recoveryStore(t *testing.T) *Store {
	t.Helper()
	s := deletionStore(t)
	_, err := s.pool.Exec(context.Background(), `ALTER TABLE managed_resources ADD deleted_at timestamptz, ADD recreation_pipeline_run_id text, ADD deletion_pipeline_run_id text;
 ALTER TABLE audit_events ADD actor text,ADD action text,ADD target_type text,ADD outcome text,ADD details jsonb,ADD created_at timestamptz DEFAULT now();
 CREATE FUNCTION application_namespace_reserved(text,text,text) RETURNS boolean LANGUAGE sql AS $$ SELECT false $$;
 INSERT INTO managed_resources(id) VALUES('cluster');
 UPDATE pipeline_runs SET cluster_resource_id='cluster',isolation_mode='exclusive',scheduled_for=now(),status=CASE WHEN id='run_delete' THEN 'failed' ELSE 'queued' END;
 UPDATE pipeline_run_stages SET cleanup_status='failed',cleanup_error='precheck failed: Kubernetes API readiness check failed: connection refused',cleanup_operation_id='op_legacy_cleanup' WHERE id='stage_delete';`)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func TestCleanupRecoveryHoldsQueueAndNeverRepeatsMeasurement(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	if _, found, err := s.ClaimPipelineRun(ctx, "test"); err != nil || found {
		t.Fatalf("queued run admitted before cleanup: %v %v", found, err)
	}
	recovered, err := s.RecoverExperimentCleanup(ctx)
	if err != nil || !recovered {
		t.Fatalf("recovery: %v %v", recovered, err)
	}
	var status, terminal, execution, cleanup string
	if err := s.pool.QueryRow(ctx, `SELECT r.status,r.terminal_status,st.status,st.cleanup_status FROM pipeline_runs r JOIN pipeline_run_stages st ON st.run_id=r.id WHERE r.id='run_delete'`).Scan(&status, &terminal, &execution, &cleanup); err != nil {
		t.Fatal(err)
	}
	if status != "running" || terminal != "failed" || execution != "succeeded" || cleanup != "pending" {
		t.Fatalf("measurement reset: %s %s %s %s", status, terminal, execution, cleanup)
	}
	run, found, err := s.ClaimPipelineRun(ctx, "recovery")
	if err != nil || !found || run.ID != "run_delete" {
		t.Fatalf("cleanup not prioritized: %s %v %v", run.ID, found, err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET status='failed',lease_owner=NULL,lease_until=NULL WHERE id='run_delete'; UPDATE pipeline_run_stages SET cleanup_status='succeeded',cleanup_error='' WHERE id='stage_delete'`); err != nil {
		t.Fatal(err)
	}
	run, found, err = s.ClaimPipelineRun(ctx, "next")
	if err != nil || !found || run.ID != "run_infra" {
		t.Fatalf("queue did not resume: %s %v %v", run.ID, found, err)
	}
}
func TestAutomaticCleanupRetryIsBoundedAndThrottled(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	for attempt := 1; attempt <= 3; attempt++ {
		recovered, err := s.RecoverExperimentCleanup(ctx)
		if err != nil || !recovered {
			t.Fatalf("attempt %d: %v %v", attempt, recovered, err)
		}
		if _, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET status='failed',terminal_status=NULL WHERE id='run_delete'; UPDATE pipeline_run_stages SET cleanup_status='failed',cleanup_error='Kubernetes API is not ready: connection refused' WHERE id='stage_delete'`); err != nil {
			t.Fatal(err)
		}
		if recovered, err := s.RecoverExperimentCleanup(ctx); err != nil || recovered {
			t.Fatalf("retry cooldown ignored: %v %v", recovered, err)
		}
		if _, err := s.pool.Exec(ctx, `UPDATE audit_events SET created_at=now()-interval '31 seconds'`); err != nil {
			t.Fatal(err)
		}
	}
	if recovered, err := s.RecoverExperimentCleanup(ctx); err != nil || recovered {
		t.Fatalf("retry budget ignored: %v %v", recovered, err)
	}
	if _, found, err := s.ClaimPipelineRun(ctx, "test"); err != nil || found {
		t.Fatalf("exhausted cleanup admitted next run: %v %v", found, err)
	}
}
func TestCleanupRecoveryDoesNotRetryOwnershipFailure(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `UPDATE pipeline_run_stages SET cleanup_error='Kubernetes API readiness check failed: ownership mismatch' WHERE id='stage_delete'`); err != nil {
		t.Fatal(err)
	}
	if recovered, err := s.RecoverExperimentCleanup(ctx); err != nil || recovered {
		t.Fatalf("ownership failure retried: %v %v", recovered, err)
	}
	if _, found, err := s.ClaimPipelineRun(ctx, "test"); err != nil || found {
		t.Fatalf("ownership failure did not hold queue: %v %v", found, err)
	}
}
func TestCleanupRetryWorksWithQueuedExperiments(t *testing.T) {
	s := recoveryStore(t)
	if err := s.RetryExperimentCleanup(context.Background(), "run_delete"); err != nil {
		t.Fatalf("queued work prevented cleanup recovery: %v", err)
	}
}
func TestCleanupFailureDoesNotBlockOtherCluster(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET cluster_resource_id='other' WHERE id='run_infra'`); err != nil {
		t.Fatal(err)
	}
	run, found, err := s.ClaimPipelineRun(ctx, "test")
	if err != nil || !found || run.ID != "run_infra" {
		t.Fatalf("unrelated cluster blocked: %s %v %v", run.ID, found, err)
	}
}
func TestTransientCleanupErrorClassification(t *testing.T) {
	for _, message := range []string{"Kubernetes API is not ready: etcd failed", "connection refused", "i/o timeout", "context deadline exceeded", "Worker lease expired. Review logs and state before retrying.", "worker stopped before the current step completed; review logs and state before retrying"} {
		if !transientExperimentCleanupError(message) {
			t.Errorf("not retryable: %s", message)
		}
	}
	for _, message := range []string{"ownership mismatch", "Kubernetes API readiness check failed: forbidden", "certificate is invalid", "Only an owned workload can be reset", ""} {
		if transientExperimentCleanupError(message) {
			t.Errorf("unsafe retry: %s", message)
		}
	}
}

func TestAutomaticCleanupRecoveryPreservesVerifiedResult(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET status='succeeded',result_artifact_id='art_delete',cleanup_error='Kubernetes API is not ready' WHERE id='run_delete'`); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.RecoverExperimentCleanup(ctx)
	if err != nil || !recovered {
		t.Fatalf("recovery: %v %v", recovered, err)
	}
	var result, terminal string
	if err := s.pool.QueryRow(ctx, `SELECT result_artifact_id,terminal_status FROM pipeline_runs WHERE id='run_delete'`).Scan(&result, &terminal); err != nil {
		t.Fatal(err)
	}
	if result != "art_delete" || terminal != "succeeded" {
		t.Fatalf("verified measurement changed: %s %s", result, terminal)
	}
}
func TestQueuedIsolatedRunIsNotBlockedByDifferentNamespace(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET isolation_mode='isolated',application_namespace=CASE WHEN id='run_delete' THEN 'previous-app' ELSE 'different-app' END`); err != nil {
		t.Fatal(err)
	}
	run, found, err := s.ClaimPipelineRun(ctx, "test")
	if err != nil || !found || run.ID != "run_infra" {
		t.Fatalf("unrelated namespace blocked: %s %v %v", run.ID, found, err)
	}
}
func TestAutomaticCleanupRecoveryDoesNotRunBesideActiveExperiment(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `INSERT INTO pipeline_runs(id,pipeline_id,cluster_resource_id,status) VALUES('active','infra','cluster','running')`); err != nil {
		t.Fatal(err)
	}
	if recovered, err := s.RecoverExperimentCleanup(ctx); err != nil || recovered {
		t.Fatalf("cleanup raced active experiment: %v %v", recovered, err)
	}
}

func TestConcurrentRecoverySchedulesOnlyOneCleanup(t *testing.T) {
	s := recoveryStore(t)
	ctx := context.Background()
	results := make(chan bool, 2)
	errs := make(chan error, 2)
	for range 2 {
		go func() { recovered, err := s.RecoverExperimentCleanup(ctx); results <- recovered; errs <- err }()
	}
	count := 0
	for range 2 {
		if <-results {
			count++
		}
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatalf("concurrent recovery scheduled %d times", count)
	}
	var audits int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='experiment.cleanup.auto-retry'`).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("retry audit: %d %v", audits, err)
	}
}
