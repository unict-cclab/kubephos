package simulator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// store keeps the records of the simulator in its own tables (simulations,
// simulator_profiles and simulator_runs). Of KubePhos it only reads which runs ended.
type store struct{ pool *pgxpool.Pool }

// Simulation is a try of autoscalers of the Catalog against a model of a cluster.
type Simulation struct {
	ID          string `json:"id"`
	RequestedBy string `json:"requestedBy,omitempty"`
	// Status is running, succeeded, failed or stopped.
	Status     string          `json:"status"`
	Settings   json.RawMessage `json:"settings"`
	Percent    int             `json:"percent"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
}

// Profile is what the simulator knows of an application on a cluster.
type Profile struct {
	ClusterID     string          `json:"clusterId"`
	ApplicationID string          `json:"applicationId"`
	Profile       json.RawMessage `json:"profile,omitempty"`
	CalibratedAt  *time.Time      `json:"calibratedAt,omitempty"`
	// ExperimentID is the latest calibration run asked for from the page.
	ExperimentID     string `json:"experimentId,omitempty"`
	ExperimentStatus string `json:"experimentStatus,omitempty"`
	// LastProblem tells why the latest run taught nothing.
	LastProblem string `json:"lastProblem,omitempty"`
}

// run is the result of an experiment on a cluster, which may calibrate the simulator.
type run struct {
	ArtifactID string
	ClusterID  string
	FinishedAt time.Time
}

func newID() string {
	value := make([]byte, 12)
	_, _ = rand.Read(value) // It never fails.
	return "sim_" + hex.EncodeToString(value)
}

const selectSimulation = `
	SELECT s.id, COALESCE(u.username, ''), s.status, s.settings, s.percent, s.error, s.started_at, s.finished_at
	FROM simulations s LEFT JOIN users u ON u.id = s.requested_by`

func scanSimulation(row pgx.CollectableRow) (Simulation, error) {
	var simulation Simulation
	err := row.Scan(&simulation.ID, &simulation.RequestedBy, &simulation.Status, &simulation.Settings, &simulation.Percent, &simulation.Error, &simulation.StartedAt, &simulation.FinishedAt)
	return simulation, err
}

// simulations returns the latest ones, newest first, without their results.
func (s store) simulations(ctx context.Context, limit int) ([]Simulation, error) {
	rows, err := s.pool.Query(ctx, selectSimulation+` ORDER BY s.started_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSimulation)
}

// simulation returns one with its result.
func (s store) simulation(ctx context.Context, simulationID string) (Simulation, error) {
	rows, err := s.pool.Query(ctx, selectSimulation+` WHERE s.id = $1`, simulationID)
	if err != nil {
		return Simulation{}, err
	}
	simulation, err := pgx.CollectExactlyOneRow(rows, scanSimulation)
	if errors.Is(err, pgx.ErrNoRows) {
		return simulation, Problem{http.StatusNotFound, "not_found", "Simulation not found."}
	}
	if err != nil {
		return simulation, err
	}
	var result []byte
	err = s.pool.QueryRow(ctx, `SELECT result FROM simulations WHERE id = $1`, simulationID).Scan(&result)
	simulation.Result = result
	return simulation, err
}

// start records a running simulation. The database lets only one run at a time.
func (s store) start(ctx context.Context, simulationID, userID string, asked json.RawMessage) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO simulations (id, requested_by, status, settings) VALUES ($1, NULLIF($2, ''), 'running', $3)`, simulationID, userID, asked)
	var conflict *pgconn.PgError
	if errors.As(err, &conflict) && conflict.Code == "23505" {
		return Problem{http.StatusConflict, "simulator_busy", "Another simulation is running. Wait for it or stop it."}
	}
	return err
}

func (s store) progress(ctx context.Context, simulationID string, percent int) error {
	_, err := s.pool.Exec(ctx, `UPDATE simulations SET percent = $2 WHERE id = $1 AND status = 'running'`, simulationID, min(max(percent, 0), 100))
	return err
}

// finish records how a simulation ended: succeeded with its result, failed with the reason,
// or stopped. asked replaces the initial settings, with the commits that ran.
func (s store) finish(ctx context.Context, simulationID, status string, asked, result json.RawMessage, failure string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE simulations SET status = $2, settings = $3, result = $4, error = $5, finished_at = now()
		WHERE id = $1 AND status = 'running'`, simulationID, status, asked, result, failure)
	return err
}

// delete removes a simulation that is not running.
func (s store) delete(ctx context.Context, simulationID string) error {
	command, err := s.pool.Exec(ctx, `DELETE FROM simulations WHERE id = $1 AND status <> 'running'`, simulationID)
	if err == nil && command.RowsAffected() == 0 {
		return Problem{http.StatusConflict, "not_deletable", "The simulation is running or no longer exists."}
	}
	return err
}

// failInterrupted marks failed the simulation a stopped server left running.
func (s store) failInterrupted(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE simulations SET status = 'failed', error = 'KubePhos restarted while the simulation was running.', finished_at = now()
		WHERE status = 'running'`)
	return err
}

// unreadRuns returns the oldest results that no calibration has read yet.
func (s store) unreadRuns(ctx context.Context, limit int) ([]run, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT a.id, r.cluster_resource_id, a.verified_at
		FROM experiment_trials t
		JOIN pipeline_runs r ON r.id = t.pipeline_run_id
		JOIN managed_resources c ON c.id = r.cluster_resource_id AND c.deleted_at IS NULL
		JOIN artifacts a ON a.id = t.result_artifact_id
		WHERE t.status = 'succeeded' AND a.artifact_type = 'TimeSeriesDataset' AND a.verified_at IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM simulator_runs seen WHERE seen.artifact_id = a.id)
		ORDER BY a.verified_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[run])
}

// recordRun remembers that a result was read, and the reason when it is no use.
func (s store) recordRun(ctx context.Context, run run, applicationID, reason string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO simulator_runs (artifact_id, cluster_resource_id, application_id, usable, reason, finished_at)
		VALUES ($1, $2, $3, $4::text = '', $4, $5)
		ON CONFLICT (artifact_id) DO UPDATE SET application_id = excluded.application_id, usable = excluded.usable, reason = excluded.reason`,
		run.ArtifactID, run.ClusterID, applicationID, reason, run.FinishedAt)
	return err
}

// usableRuns returns the latest results that calibrate a cluster and an application,
// newest first.
func (s store) usableRuns(ctx context.Context, clusterID, applicationID string, limit int) ([]run, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT artifact_id, cluster_resource_id, finished_at FROM simulator_runs
		WHERE cluster_resource_id = $1 AND application_id = $2 AND usable ORDER BY finished_at DESC LIMIT $3`, clusterID, applicationID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[run])
}

func (s store) saveProfile(ctx context.Context, clusterID, applicationID string, profile json.RawMessage) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO simulator_profiles (cluster_resource_id, application_id, profile, calibrated_at) VALUES ($1, $2, $3, now())
		ON CONFLICT (cluster_resource_id, application_id) DO UPDATE SET profile = excluded.profile, calibrated_at = excluded.calibrated_at`, clusterID, applicationID, profile)
	return err
}

// followCalibration remembers the experiment that will calibrate a cluster.
func (s store) followCalibration(ctx context.Context, clusterID, applicationID, experimentID string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO simulator_profiles (cluster_resource_id, application_id, experiment_id) VALUES ($1, $2, $3)
		ON CONFLICT (cluster_resource_id, application_id) DO UPDATE SET experiment_id = excluded.experiment_id`, clusterID, applicationID, experimentID)
	return err
}

const selectProfile = `
	SELECT p.cluster_resource_id, p.application_id, p.profile, p.calibrated_at, COALESCE(p.experiment_id, ''), COALESCE(e.status, ''),
	       COALESCE((SELECT seen.reason FROM simulator_runs seen WHERE seen.cluster_resource_id = p.cluster_resource_id AND seen.application_id = p.application_id
	                 ORDER BY seen.finished_at DESC LIMIT 1), '')
	FROM simulator_profiles p LEFT JOIN experiments e ON e.id = p.experiment_id`

func scanProfile(row pgx.CollectableRow) (Profile, error) {
	var profile Profile
	var raw []byte
	err := row.Scan(&profile.ClusterID, &profile.ApplicationID, &raw, &profile.CalibratedAt, &profile.ExperimentID, &profile.ExperimentStatus, &profile.LastProblem)
	profile.Profile = raw
	return profile, err
}

func (s store) profiles(ctx context.Context) ([]Profile, error) {
	rows, err := s.pool.Query(ctx, selectProfile)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanProfile)
}

// profile returns an empty one when the cluster and the application have none.
func (s store) profile(ctx context.Context, clusterID, applicationID string) (Profile, error) {
	rows, err := s.pool.Query(ctx, selectProfile+` WHERE p.cluster_resource_id = $1 AND p.application_id = $2`, clusterID, applicationID)
	if err != nil {
		return Profile{}, err
	}
	profile, err := pgx.CollectExactlyOneRow(rows, scanProfile)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{ClusterID: clusterID, ApplicationID: applicationID}, nil
	}
	return profile, err
}
