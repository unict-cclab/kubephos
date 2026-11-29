package storage

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Retry only cleanup, never the workload or experiment. Recovering an old run
// is permitted only while its cluster has no other active run.
func (s *Store) RetryExperimentCleanup(ctx context.Context, runID string) error {
	_, err := s.retryExperimentCleanup(ctx, runID, false)
	return err
}

func (s *Store) retryExperimentCleanup(ctx context.Context, runID string, automatic bool) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var cluster string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(cluster_resource_id,'') FROM pipeline_runs WHERE id=$1`, runID).Scan(&cluster); errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	} else if err != nil {
		return false, err
	}
	if cluster != "" {
		if _, err := tx.Exec(ctx, `SELECT id FROM managed_resources WHERE id=$1 FOR UPDATE`, cluster); err != nil {
			return false, err
		}
	}
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM pipeline_runs WHERE id=$1 FOR UPDATE`, runID).Scan(&status); err != nil {
		return false, err
	}
	if !deletableExperimentStatus(status) {
		return false, ErrConflict
	}
	var busy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pipeline_runs WHERE cluster_resource_id=NULLIF($1,'') AND status='running') OR EXISTS(SELECT 1 FROM operations o JOIN pipeline_run_stages s ON s.operation_id=o.id OR s.cleanup_operation_id=o.id WHERE s.run_id=$2 AND o.status NOT IN ('succeeded','failed','canceled'))`, cluster, runID).Scan(&busy); err != nil {
		return false, err
	}
	if busy {
		return false, ErrConflict
	}
	if automatic {
		rows, err := tx.Query(ctx, `SELECT cleanup_error FROM pipeline_run_stages WHERE run_id=$1 AND cleanup_status IN ('failed','canceled')`, runID)
		if err != nil {
			return false, err
		}
		retryable := false
		for rows.Next() {
			var message string
			if err := rows.Scan(&message); err != nil {
				rows.Close()
				return false, err
			}
			if !transientExperimentCleanupError(message) {
				rows.Close()
				return false, nil
			}
			retryable = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return false, err
		}
		if !retryable {
			return false, nil
		}
		var attempts int
		var cooling bool
		if err := tx.QueryRow(ctx, `SELECT count(*),COALESCE(max(created_at)>now()-interval '30 seconds',false) FROM audit_events WHERE target_id=$1 AND action='experiment.cleanup.auto-retry'`, runID).Scan(&attempts, &cooling); err != nil {
			return false, err
		}
		if attempts >= 3 || cooling {
			return false, nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_events(actor,action,target_type,target_id,outcome,details) VALUES('worker','experiment.cleanup.auto-retry','pipeline_run',$1,'success',jsonb_build_object('attempt',$2::integer))`, runID, attempts+1); err != nil {
			return false, err
		}
	}
	command, err := tx.Exec(ctx, `UPDATE pipeline_run_stages SET cleanup_status='pending',cleanup_operation_id=NULL,cleanup_error='',cleanup_started_at=NULL,cleanup_completed_at=NULL WHERE run_id=$1 AND cleanup_status IN ('failed','canceled')`, runID)
	if err != nil {
		return false, err
	}
	if command.RowsAffected() == 0 {
		return false, ErrConflict
	}
	// A succeeded run whose cleanup failed keeps its verified result: the retry
	// completes it as succeeded again and clears the cleanup warning.
	if _, err := tx.Exec(ctx, `UPDATE pipeline_runs SET terminal_status=$2,status='running',lease_owner=NULL,lease_until=NULL WHERE id=$1`, runID, status); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

// Recover only cleanup, never measurement. The admission guard holds later runs
// while a previous cleanup is incomplete; transient failures get bounded retries.
func (s *Store) RecoverExperimentCleanup(ctx context.Context) (bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT r.id FROM pipeline_runs r WHERE r.status IN ('failed','canceled','succeeded') AND r.cluster_resource_id IS NOT NULL
 AND EXISTS(SELECT 1 FROM experiment_trials t WHERE t.pipeline_run_id=r.id)
 AND EXISTS(SELECT 1 FROM pipeline_run_stages st WHERE st.run_id=r.id AND st.cleanup_status IN ('failed','canceled'))
 AND EXISTS(SELECT 1 FROM pipeline_runs next WHERE next.cluster_resource_id=r.cluster_resource_id AND next.status='queued')
 ORDER BY r.completed_at,r.id`)
	if err != nil {
		return false, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		recovered, err := s.retryExperimentCleanup(ctx, id, true)
		if errors.Is(err, ErrConflict) {
			continue
		}
		if err != nil || recovered {
			return recovered, err
		}
	}
	return false, nil
}
func transientExperimentCleanupError(message string) bool {
	message = strings.ToLower(message)
	// Never retry ownership, authentication, policy or schema errors automatically.
	for _, permanent := range []string{"ownership", "unauthorized", "forbidden", "access denied", "permission denied", "certificate", "invalid"} {
		if strings.Contains(message, permanent) {
			return false
		}
	}
	for _, transient := range []string{"kubernetes api readiness check failed", "kubernetes api is not ready", "connection refused", "connection reset", "i/o timeout", "context deadline exceeded", "worker lease expired", "worker stopped before the current step completed", "tls handshake timeout", "no route to host", "serviceunavailable", "service unavailable", "too many requests"} {
		if strings.Contains(message, transient) {
			return true
		}
	}
	return false
}
