package storage

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"kubephos.dev/kubephos/internal/domain"
)

// ListResourceBenchmarks returns the latest benchmarks of a resource, newest first.
func (s *Store) ListResourceBenchmarks(ctx context.Context, resourceID string, limit int) ([]domain.ResourceBenchmark, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT b.id, b.cluster_resource_id, r.kind, COALESCE(u.username, ''), b.status, b.stage, b.percent, b.result, b.error, b.started_at, b.finished_at
		FROM cluster_benchmarks b JOIN managed_resources r ON r.id=b.cluster_resource_id LEFT JOIN users u ON u.id = b.requested_by
		WHERE b.cluster_resource_id = $1 ORDER BY b.started_at DESC LIMIT $2`, resourceID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.ResourceBenchmark, error) {
		var benchmark domain.ResourceBenchmark
		var result []byte
		var kind string
		err := row.Scan(&benchmark.ID, &benchmark.ResourceID, &kind, &benchmark.RequestedBy, &benchmark.Status, &benchmark.Stage, &benchmark.Percent, &result, &benchmark.Error, &benchmark.StartedAt, &benchmark.FinishedAt)
		benchmark.Result = json.RawMessage(result)
		if kind == "kubernetes-cluster" {
			benchmark.ClusterID = benchmark.ResourceID
		}
		return benchmark, err
	})
}

// StartResourceBenchmark records one benchmark on a ready, idle cluster or VM.
// The historical table and column names are retained for existing installations.
func (s *Store) StartResourceBenchmark(ctx context.Context, benchmarkID, resourceID, userID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// The same row lock serializes benchmarks with deletion and recreation.
	var kind, creationStatus, recreationStatus string
	var unavailable bool
	err = tx.QueryRow(ctx, `SELECT resource.kind,COALESCE(creation.status,creation_run.status,''),COALESCE(recreation.status,''),
 resource.deleted_at IS NOT NULL OR resource.deletion_operation_id IS NOT NULL OR resource.deletion_pipeline_run_id IS NOT NULL
 FROM managed_resources resource LEFT JOIN operations creation ON creation.id=resource.operation_id
 LEFT JOIN pipeline_runs creation_run ON creation_run.id=resource.pipeline_run_id
 LEFT JOIN pipeline_runs recreation ON recreation.id=resource.recreation_pipeline_run_id
 WHERE resource.id=$1 FOR UPDATE OF resource`, resourceID).Scan(&kind, &creationStatus, &recreationStatus, &unavailable)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if kind != "vm" && kind != "kubernetes-cluster" || unavailable || creationStatus != domain.OperationSucceeded || recreationStatus != "" && recreationStatus != domain.OperationSucceeded {
		return ErrConflict
	}
	var active bool
	if err := tx.QueryRow(ctx, clusterBusyQuery, resourceID, domain.OperationQueued, domain.OperationRunning).Scan(&active); err != nil {
		return err
	}
	if active {
		return ErrConflict
	}
	if _, err := tx.Exec(ctx, `INSERT INTO cluster_benchmarks (id, cluster_resource_id, requested_by, status) VALUES ($1, $2, NULLIF($3, ''), 'running')`, benchmarkID, resourceID, userID); err != nil {
		var pgError *pgconn.PgError
		if errors.As(err, &pgError) && pgError.Code == "23505" {
			return ErrConflict
		}
		return err
	}
	return tx.Commit(ctx)
}

// SetResourceBenchmarkProgress records how much of a running benchmark is done and what it
// measures; the share never goes back.
func (s *Store) SetResourceBenchmarkProgress(ctx context.Context, benchmarkID string, percent int, stage string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE cluster_benchmarks SET percent = GREATEST(percent, $2), stage = $3
		WHERE id = $1 AND status = 'running'`, benchmarkID, min(max(percent, 0), 100), stage)
	return err
}

// FinishResourceBenchmark records the result of a benchmark, or why it failed.
func (s *Store) FinishResourceBenchmark(ctx context.Context, benchmarkID string, result json.RawMessage, failure string) error {
	status := "succeeded"
	if failure != "" {
		status, result = "failed", nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE cluster_benchmarks SET status = $2, result = $3, error = $4, stage = '', percent = CASE WHEN $2 = 'succeeded' THEN 100 ELSE percent END, finished_at = $5
		WHERE id = $1 AND status = 'running'`, benchmarkID, status, result, failure, time.Now())
	return err
}

// FailInterruptedResourceBenchmarks marks failed the benchmarks a stopped server left running.
func (s *Store) FailInterruptedResourceBenchmarks(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE cluster_benchmarks SET status = 'failed', error = 'KubePhos restarted while the benchmark was running.', stage = '', finished_at = now()
		WHERE status = 'running'`)
	return err
}
