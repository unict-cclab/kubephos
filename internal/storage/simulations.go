package storage

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"kubephos.dev/kubephos/internal/domain"
)

const selectSimulationSQL = `
	SELECT s.id, COALESCE(u.username, ''), s.status, s.settings, s.percent, s.error, s.started_at, s.finished_at
	FROM simulations s LEFT JOIN users u ON u.id = s.requested_by`

func scanSimulation(row pgx.CollectableRow) (domain.Simulation, error) {
	var simulation domain.Simulation
	err := row.Scan(&simulation.ID, &simulation.RequestedBy, &simulation.Status, &simulation.Settings, &simulation.Percent, &simulation.Error, &simulation.StartedAt, &simulation.FinishedAt)
	return simulation, err
}

// ListSimulations returns the latest simulations, newest first, without their results.
func (s *Store) ListSimulations(ctx context.Context, limit int) ([]domain.Simulation, error) {
	rows, err := s.pool.Query(ctx, selectSimulationSQL+` ORDER BY s.started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSimulation)
}

// GetSimulation returns a simulation with its result.
func (s *Store) GetSimulation(ctx context.Context, simulationID string) (domain.Simulation, error) {
	rows, err := s.pool.Query(ctx, selectSimulationSQL+` WHERE s.id = $1`, simulationID)
	if err != nil {
		return domain.Simulation{}, err
	}
	simulation, err := pgx.CollectExactlyOneRow(rows, scanSimulation)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Simulation{}, ErrNotFound
	}
	if err != nil {
		return domain.Simulation{}, err
	}
	var result []byte
	err = s.pool.QueryRow(ctx, `SELECT result FROM simulations WHERE id = $1`, simulationID).Scan(&result)
	simulation.Result = result
	return simulation, err
}

// StartSimulation records a running simulation; ErrConflict tells that another one runs.
func (s *Store) StartSimulation(ctx context.Context, simulationID, userID string, settings json.RawMessage) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO simulations (id, requested_by, status, settings) VALUES ($1, NULLIF($2, ''), 'running', $3)`, simulationID, userID, settings)
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) && pgError.Code == "23505" {
		return ErrConflict
	}
	return err
}

func (s *Store) SetSimulationProgress(ctx context.Context, simulationID string, percent int) error {
	_, err := s.pool.Exec(ctx, `UPDATE simulations SET percent = $2 WHERE id = $1 AND status = 'running'`, simulationID, min(max(percent, 0), 100))
	return err
}

// FinishSimulation records how a simulation ended: succeeded with its result, failed with
// the reason, or stopped. settings replaces the initial ones, with the commits that ran.
func (s *Store) FinishSimulation(ctx context.Context, simulationID, status string, settings, result json.RawMessage, failure string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE simulations SET status = $2, settings = $3, result = $4, error = $5, finished_at = now()
		WHERE id = $1 AND status = 'running'`, simulationID, status, settings, result, failure)
	return err
}

// DeleteSimulation removes a simulation that is not running.
func (s *Store) DeleteSimulation(ctx context.Context, simulationID string) error {
	command, err := s.pool.Exec(ctx, `DELETE FROM simulations WHERE id = $1 AND status <> 'running'`, simulationID)
	if err == nil && command.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// FailInterruptedSimulations marks failed the simulation a stopped server left running.
func (s *Store) FailInterruptedSimulations(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE simulations SET status = 'failed', error = 'KubePhos restarted while the simulation was running.', finished_at = now()
		WHERE status = 'running'`)
	return err
}
