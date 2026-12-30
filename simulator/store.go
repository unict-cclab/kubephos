package simulator

import (
	"bytes"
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
// simulator_calibrations, simulator_runs and simulator_profiles). Of KubePhos it only reads
// how the experiments ended.
type store struct{ pool *pgxpool.Pool }

// Simulation is a try of autoscalers of the Catalog against a model of a cluster.
type Simulation struct {
	ID string `json:"id"`
	// Name is empty until somebody gives one. A Kept simulation is never deleted by itself.
	Name        string `json:"name"`
	Kept        bool   `json:"kept"`
	RequestedBy string `json:"requestedBy,omitempty"`
	// Status is running, succeeded, failed or stopped.
	Status   string          `json:"status"`
	Settings json.RawMessage `json:"settings"`
	Percent  int             `json:"percent"`
	// Result is only in a simulation read by itself; Outcomes, the name and the repetitions
	// of each autoscaler, only in a list.
	Result     json.RawMessage `json:"result,omitempty"`
	Outcomes   json.RawMessage `json:"outcomes,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
}

// Profile is what the simulator knows of an application on a cluster.
type Profile struct {
	ClusterID     string          `json:"clusterId"`
	ApplicationID string          `json:"applicationId"`
	Profile       json.RawMessage `json:"profile,omitempty"`
	Services      Services        `json:"services,omitempty"`
	CalibratedAt  *time.Time      `json:"calibratedAt,omitempty"`
	// ExperimentID is the latest calibration run asked for from the page, first of those that
	// have not ended.
	ExperimentID     string `json:"experimentId,omitempty"`
	ExperimentStatus string `json:"experimentStatus,omitempty"`
	// Outdated tells that an earlier version of the simulator made the profile, which is left out.
	Outdated bool `json:"outdated,omitempty"`
	// LastProblem tells why the latest run taught nothing.
	LastProblem string `json:"lastProblem,omitempty"`
}

// run is the result of a run of an experiment.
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
	SELECT s.id, s.name, s.kept, COALESCE(u.username, ''), s.status, s.settings, s.percent, s.error, s.started_at, s.finished_at
	FROM simulations s LEFT JOIN users u ON u.id = s.requested_by`

func scanSimulation(row pgx.CollectableRow) (Simulation, error) {
	var simulation Simulation
	err := row.Scan(&simulation.ID, &simulation.Name, &simulation.Kept, &simulation.RequestedBy, &simulation.Status, &simulation.Settings, &simulation.Percent, &simulation.Error, &simulation.StartedAt, &simulation.FinishedAt)
	return simulation, err
}

// simulations returns the latest ones and those kept, newest first, without their results.
func (s store) simulations(ctx context.Context) ([]Simulation, error) {
	rows, err := s.pool.Query(ctx, selectSimulation+` ORDER BY s.started_at DESC`)
	if err != nil {
		return nil, err
	}
	simulations, err := pgx.CollectRows(rows, scanSimulation)
	if err != nil {
		return nil, err
	}
	rows, err = s.pool.Query(ctx, `
		SELECT s.id, jsonb_agg(jsonb_build_object('name', o.value->'name', 'trials', o.value->'trials') ORDER BY o.ordinality)
		FROM simulations s, jsonb_array_elements(s.result->'autoscalers') WITH ORDINALITY o WHERE s.result IS NOT NULL GROUP BY s.id`)
	if err != nil {
		return nil, err
	}
	outcomes := map[string]json.RawMessage{}
	var id string
	var outcome []byte
	_, err = pgx.ForEachRow(rows, []any{&id, &outcome}, func() error {
		outcomes[id] = bytes.Clone(outcome)
		return nil
	})
	for index := range simulations {
		simulations[index].Outcomes = outcomes[simulations[index].ID]
	}
	return simulations, err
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

// tidy deletes the oldest simulations beyond the limit, but not those kept.
func (s store) tidy(ctx context.Context, limit int) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM simulations WHERE id IN (
			SELECT id FROM simulations WHERE NOT kept AND status <> 'running' ORDER BY started_at DESC OFFSET $1)`, limit)
	return err
}

// edit changes the name of a simulation and whether it is kept; nil leaves them as they are.
func (s store) edit(ctx context.Context, simulationID string, name *string, kept *bool) error {
	command, err := s.pool.Exec(ctx, `UPDATE simulations SET name = COALESCE($2, name), kept = COALESCE($3, kept) WHERE id = $1`, simulationID, name, kept)
	if err == nil && command.RowsAffected() == 0 {
		return Problem{http.StatusNotFound, "not_found", "Simulation not found."}
	}
	return err
}

// delete removes simulations, but not one that is running.
func (s store) delete(ctx context.Context, simulationIDs []string) error {
	command, err := s.pool.Exec(ctx, `DELETE FROM simulations WHERE id = ANY($1) AND status <> 'running'`, simulationIDs)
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

// unreadRuns returns the oldest results of the experiments that were not read yet.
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

// forgetRun makes a result unread again.
func (s store) forgetRun(ctx context.Context, run run) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM simulator_runs WHERE artifact_id = $1`, run.ArtifactID)
	return err
}

// usableRuns returns the latest results that teach a cluster and an application, newest
// first: up to a number of calibrations and one of the other experiments, so that many
// experiments never push the calibration out. There are none before the first calibration.
func (s store) usableRuns(ctx context.Context, clusterID, applicationID string, calibrations, experiments int) ([]run, error) {
	rows, err := s.pool.Query(ctx, `
		WITH usable AS (
			SELECT u.artifact_id, u.cluster_resource_id, u.finished_at, EXISTS (
				SELECT 1 FROM experiment_trials t JOIN experiment_variants v ON v.id = t.variant_id
				JOIN simulator_calibrations c ON c.experiment_id = v.experiment_id WHERE t.result_artifact_id = u.artifact_id) AS calibration
			FROM simulator_runs u WHERE u.cluster_resource_id = $1 AND u.application_id = $2 AND u.usable
		), ranked AS (SELECT *, row_number() OVER (PARTITION BY calibration ORDER BY finished_at DESC) AS place FROM usable)
		SELECT artifact_id, cluster_resource_id, finished_at FROM ranked
		WHERE place <= CASE WHEN calibration THEN $3::int ELSE $4::int END
		  AND (EXISTS (SELECT 1 FROM usable WHERE calibration) OR EXISTS (SELECT 1 FROM simulator_profiles WHERE cluster_resource_id = $1 AND application_id = $2))
		ORDER BY finished_at DESC`, clusterID, applicationID, calibrations, experiments)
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

// recordCalibration remembers an experiment made to calibrate a cluster.
func (s store) recordCalibration(ctx context.Context, clusterID, applicationID, experimentID string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO simulator_calibrations (experiment_id, cluster_resource_id, application_id) VALUES ($1, $2, $3)`, experimentID, clusterID, applicationID)
	return err
}

// selectProfile gives a row to every cluster and application with a profile or a calibration.
// A result that could not be read has no application: any of the cluster may be its own.
const selectProfile = `
	SELECT k.cluster_resource_id, k.application_id, p.profile, p.calibrated_at, COALESCE(e.id, ''), COALESCE(e.status, ''),
	       COALESCE((SELECT seen.reason FROM simulator_runs seen WHERE seen.cluster_resource_id = k.cluster_resource_id AND seen.application_id IN (k.application_id, '')
	                 ORDER BY seen.finished_at DESC LIMIT 1), '')
	FROM (SELECT cluster_resource_id, application_id FROM simulator_profiles UNION SELECT cluster_resource_id, application_id FROM simulator_calibrations) k
	LEFT JOIN simulator_profiles p USING (cluster_resource_id, application_id)
	LEFT JOIN LATERAL (
		SELECT x.id, x.status FROM simulator_calibrations c JOIN experiments x ON x.id = c.experiment_id
		WHERE c.cluster_resource_id = k.cluster_resource_id AND c.application_id = k.application_id
		ORDER BY x.status IN ('queued', 'initializing', 'initialized', 'running') DESC, c.created_at DESC LIMIT 1) e ON true`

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
	rows, err := s.pool.Query(ctx, selectProfile+` WHERE k.cluster_resource_id = $1 AND k.application_id = $2`, clusterID, applicationID)
	if err != nil {
		return Profile{}, err
	}
	profile, err := pgx.CollectExactlyOneRow(rows, scanProfile)
	if errors.Is(err, pgx.ErrNoRows) {
		return Profile{ClusterID: clusterID, ApplicationID: applicationID}, nil
	}
	return profile, err
}
