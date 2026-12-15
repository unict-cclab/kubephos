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

// ListClusterBenchmarks returns the latest benchmarks of a cluster, newest first.
func (s *Store) ListClusterBenchmarks(ctx context.Context, clusterID string, limit int) ([]domain.ClusterBenchmark, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT b.id, b.cluster_resource_id, COALESCE(u.username, ''), b.status, b.stage, b.percent, b.result, b.error, b.started_at, b.finished_at
		FROM cluster_benchmarks b LEFT JOIN users u ON u.id = b.requested_by
		WHERE b.cluster_resource_id = $1 ORDER BY b.started_at DESC LIMIT $2`, clusterID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.ClusterBenchmark, error) {
		var benchmark domain.ClusterBenchmark
		var result []byte
		err := row.Scan(&benchmark.ID, &benchmark.ClusterID, &benchmark.RequestedBy, &benchmark.Status, &benchmark.Stage, &benchmark.Percent, &result, &benchmark.Error, &benchmark.StartedAt, &benchmark.FinishedAt)
		benchmark.Result = json.RawMessage(result)
		return benchmark, err
	})
}

// StartClusterBenchmark records a running benchmark, unless the cluster runs one already
// or another operation or experiment.
func (s *Store) StartClusterBenchmark(ctx context.Context, benchmarkID, clusterID, userID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Lock the cluster so that no operation starts between the check and the insert.
	if _, err := tx.Exec(ctx, `SELECT 1 FROM managed_resources WHERE id = $1 FOR UPDATE`, clusterID); err != nil {
		return err
	}
	var active bool
	if err := tx.QueryRow(ctx, clusterBusyQuery, clusterID, domain.OperationQueued, domain.OperationRunning).Scan(&active); err != nil {
		return err
	}
	if active {
		return ErrConflict
	}
	if _, err := tx.Exec(ctx, `INSERT INTO cluster_benchmarks (id, cluster_resource_id, requested_by, status) VALUES ($1, $2, NULLIF($3, ''), 'running')`, benchmarkID, clusterID, userID); err != nil {
		var pgError *pgconn.PgError
		if errors.As(err, &pgError) && pgError.Code == "23505" {
			return ErrConflict
		}
		return err
	}
	return tx.Commit(ctx)
}

// SetClusterBenchmarkProgress records how much of a running benchmark is done and what it
// measures; the share never goes back.
func (s *Store) SetClusterBenchmarkProgress(ctx context.Context, benchmarkID string, percent int, stage string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE cluster_benchmarks SET percent = GREATEST(percent, $2), stage = $3
		WHERE id = $1 AND status = 'running'`, benchmarkID, min(max(percent, 0), 100), stage)
	return err
}

// FinishClusterBenchmark records the result of a benchmark, or why it failed.
func (s *Store) FinishClusterBenchmark(ctx context.Context, benchmarkID string, result json.RawMessage, failure string) error {
	status := "succeeded"
	if failure != "" {
		status, result = "failed", nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE cluster_benchmarks SET status = $2, result = $3, error = $4, stage = '', percent = CASE WHEN $2 = 'succeeded' THEN 100 ELSE percent END, finished_at = $5
		WHERE id = $1 AND status = 'running'`, benchmarkID, status, result, failure, time.Now())
	return err
}

// FailInterruptedClusterBenchmarks marks failed the benchmarks a stopped server left running.
func (s *Store) FailInterruptedClusterBenchmarks(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE cluster_benchmarks SET status = 'failed', error = 'KubePhos restarted while the benchmark was running.', stage = '', finished_at = now()
		WHERE status = 'running'`)
	return err
}
