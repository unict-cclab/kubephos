package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"kubephos.dev/kubephos/internal/domain"
)

func (s *Store) CreatePipelineRun(ctx context.Context, run domain.PipelineRun) (domain.PipelineRun, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.PipelineRun{}, err
	}
	defer tx.Rollback(ctx)
	var workspaceID, pipelineHash, resultType, resultVersion string
	err = tx.QueryRow(ctx, `
		SELECT workspace_id, pipeline_hash, resolution->'result'->>'type', resolution->'result'->>'version'
		FROM pipelines
		WHERE id = $1
		FOR SHARE
	`, run.PipelineID).Scan(&workspaceID, &pipelineHash, &resultType, &resultVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PipelineRun{}, ErrNotFound
	}
	if err != nil {
		return domain.PipelineRun{}, err
	}
	if workspaceID != run.WorkspaceID || pipelineHash != run.PipelineHash || resultType != run.ResultType || resultVersion != run.ResultVersion {
		return domain.PipelineRun{}, ErrConflict
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO pipeline_runs (id, pipeline_id, workspace_id, cluster_resource_id, owner_user_id, isolation_mode, name, status, pipeline_hash, result_type, result_version, scheduled_for, pause_before_stage, application_namespace)
		VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), COALESCE(NULLIF($6, ''), 'exclusive'), $7, $8, $9, $10, $11, COALESCE($12, now()), $13, $14)
		RETURNING created_at, queued_at, scheduled_for
	`, run.ID, run.PipelineID, run.WorkspaceID, run.ClusterResourceID, run.OwnerUserID, run.IsolationMode, run.Name, domain.OperationQueued, run.PipelineHash, run.ResultType, run.ResultVersion, run.ScheduledFor, run.PauseBeforeStage, run.ApplicationNamespace).Scan(&run.CreatedAt, &run.QueuedAt, &run.ScheduledFor)
	if err != nil {
		return domain.PipelineRun{}, err
	}
	run.Status = domain.OperationQueued
	for index := range run.Stages {
		stage := &run.Stages[index]
		stage.Status = domain.StepPending
		_, err := tx.Exec(ctx, `
			INSERT INTO pipeline_run_stages (id, run_id, position, stage_id, plugin_id, title, status)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, stage.ID, run.ID, stage.Position, stage.StageID, stage.PluginID, stage.Title, stage.Status)
		if err != nil {
			return domain.PipelineRun{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.PipelineRun{}, err
	}
	return run, nil
}

func (s *Store) CreatePipelineExperiment(ctx context.Context, experiment domain.Experiment, runs map[string]domain.PipelineRun) (domain.Experiment, error) {
	if len(experiment.ConfigurationSnapshot) == 0 {
		experiment.ConfigurationSnapshot = json.RawMessage(`{}`)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Experiment{}, err
	}
	defer tx.Rollback(ctx)
	err = tx.QueryRow(ctx, `
		INSERT INTO experiments (id, workspace_id, configuration_id, owner_user_id, kind, name, description, status, result_type, result_version, scheduled_for, configuration_snapshot, rest_seconds_between_trials, first_trial_pilot)
		VALUES ($1, $2, NULLIF($3, ''), $4, COALESCE(NULLIF($5, ''), 'comparison'), $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING created_at, updated_at
	`, experiment.ID, experiment.WorkspaceID, experiment.ConfigurationID, experiment.OwnerUserID, experiment.Kind, experiment.Name, experiment.Description, domain.OperationQueued, experiment.ResultType, experiment.ResultVersion, experiment.ScheduledFor, experiment.ConfigurationSnapshot, experiment.RestSecondsBetweenTrials, experiment.FirstTrialPilot).Scan(&experiment.CreatedAt, &experiment.UpdatedAt)
	if err != nil {
		return domain.Experiment{}, err
	}
	experiment.Status = domain.OperationQueued
	for variantIndex := range experiment.Variants {
		variant := &experiment.Variants[variantIndex]
		if variant.Alias == "" {
			// An alias is shorter than a name can be.
			name := []rune(variant.Name)
			variant.Alias = string(name[:min(80, len(name))])
		}
		if len(variant.Configuration) == 0 {
			variant.Configuration = json.RawMessage(`{}`)
		}
		var workspaceID, pipelineHash, resultType, resultVersion string
		err := tx.QueryRow(ctx, `
			SELECT workspace_id, pipeline_hash, resolution->'result'->>'type', resolution->'result'->>'version'
			FROM pipelines
			WHERE id = $1
			FOR SHARE
		`, variant.PipelineID).Scan(&workspaceID, &pipelineHash, &resultType, &resultVersion)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Experiment{}, ErrNotFound
		}
		if err != nil {
			return domain.Experiment{}, err
		}
		if workspaceID != experiment.WorkspaceID || pipelineHash != variant.PipelineHash || resultType != experiment.ResultType || resultVersion != experiment.ResultVersion {
			return domain.Experiment{}, ErrConflict
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO experiment_variants (id, experiment_id, position, name, display_alias, plot_color, pipeline_id, pipeline_hash, configuration_id, configuration)
			VALUES ($1, $2, $3, $4, COALESCE(NULLIF($5, ''), $4), NULLIF($6, ''), $7, $8, NULLIF($9, ''), $10)
		`, variant.ID, experiment.ID, variant.Position, variant.Name, variant.Alias, variant.Color, variant.PipelineID, variant.PipelineHash, variant.ConfigurationID, variant.Configuration)
		if err != nil {
			return domain.Experiment{}, err
		}
		for trialIndex := range variant.Trials {
			trial := &variant.Trials[trialIndex]
			run, ok := runs[trial.ID]
			if !ok || run.PipelineID != variant.PipelineID || run.PipelineHash != variant.PipelineHash || run.WorkspaceID != experiment.WorkspaceID {
				return domain.Experiment{}, ErrConflict
			}
			err = tx.QueryRow(ctx, `
				INSERT INTO pipeline_runs (id, pipeline_id, workspace_id, cluster_resource_id, owner_user_id, isolation_mode, name, status, pipeline_hash, result_type, result_version, scheduled_for, pause_before_stage, application_namespace)
				VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), COALESCE(NULLIF($6, ''), 'exclusive'), $7, $8, $9, $10, $11, COALESCE($12, now()), $13, $14)
				RETURNING created_at, queued_at, scheduled_for
			`, run.ID, run.PipelineID, run.WorkspaceID, run.ClusterResourceID, run.OwnerUserID, run.IsolationMode, run.Name, domain.OperationQueued, run.PipelineHash, run.ResultType, run.ResultVersion, run.ScheduledFor, run.PauseBeforeStage, run.ApplicationNamespace).Scan(&run.CreatedAt, &run.QueuedAt, &run.ScheduledFor)
			if err != nil {
				return domain.Experiment{}, err
			}
			for stageIndex := range run.Stages {
				stage := &run.Stages[stageIndex]
				_, err = tx.Exec(ctx, `
					INSERT INTO pipeline_run_stages (id, run_id, position, stage_id, plugin_id, title, status)
					VALUES ($1, $2, $3, $4, $5, $6, $7)
				`, stage.ID, run.ID, stage.Position, stage.StageID, stage.PluginID, stage.Title, domain.StepPending)
				if err != nil {
					return domain.Experiment{}, err
				}
			}
			trial.PipelineRunID = run.ID
			trial.Status = domain.OperationQueued
			err = tx.QueryRow(ctx, `
				INSERT INTO experiment_trials (id, variant_id, position, status, pipeline_run_id, pilot)
				VALUES ($1, $2, $3, $4, $5, $6)
				RETURNING created_at
			`, trial.ID, variant.ID, trial.Position, trial.Status, run.ID, trial.Pilot).Scan(&trial.CreatedAt)
			if err != nil {
				return domain.Experiment{}, err
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Experiment{}, err
	}
	return experiment, nil
}

func (s *Store) ListPipelineRunsForUser(ctx context.Context, userID string, limit int) ([]domain.PipelineRun, error) {
	return s.readListPipelineRunsForUser(ctx, userID, limit, false)
}

func (s *Store) ListPipelineRunsVisibleToUser(ctx context.Context, userID string, limit int) ([]domain.PipelineRun, error) {
	return s.readListPipelineRunsForUser(ctx, userID, limit, true)
}

func (s *Store) readListPipelineRunsForUser(ctx context.Context, userID string, limit int, shared bool) ([]domain.PipelineRun, error) {
	visibility := "$1 = '' OR owner_user_id = $1"
	if shared {
		visibility = "$1 = '' OR can_view_run($1, id)"
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, pipeline_id, workspace_id, COALESCE(cluster_resource_id, ''), COALESCE(owner_user_id, ''), isolation_mode, name, status, pipeline_hash, result_type, result_version,
		       COALESCE(result_artifact_id, ''), cancel_requested, COALESCE(terminal_status, ''), error, created_at, queued_at, scheduled_for, started_at, completed_at, pause_before_stage, execution_requested, initialized_at, application_namespace, cleanup_error
		FROM pipeline_runs
		WHERE `+visibility+`
		ORDER BY created_at DESC
		LIMIT $2
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	result := []domain.PipelineRun{}
	for rows.Next() {
		run, err := scanPipelineRun(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		result = append(result, run)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	runIDs := make([]string, len(result))
	for index := range result {
		runIDs[index] = result[index].ID
	}
	stages, err := s.listPipelineRunStagesForRuns(ctx, runIDs)
	if err != nil {
		return nil, err
	}
	for index := range result {
		result[index].Stages = stages[result[index].ID]
	}
	return result, nil
}

func (s *Store) GetPipelineRun(ctx context.Context, runID string) (domain.PipelineRun, error) {
	run, err := scanPipelineRun(s.pool.QueryRow(ctx, `
		SELECT id, pipeline_id, workspace_id, COALESCE(cluster_resource_id, ''), COALESCE(owner_user_id, ''), isolation_mode, name, status, pipeline_hash, result_type, result_version,
		       COALESCE(result_artifact_id, ''), cancel_requested, COALESCE(terminal_status, ''), error, created_at, queued_at, scheduled_for, started_at, completed_at, pause_before_stage, execution_requested, initialized_at, application_namespace, cleanup_error
		FROM pipeline_runs
		WHERE id = $1
	`, runID))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PipelineRun{}, ErrNotFound
	}
	if err != nil {
		return domain.PipelineRun{}, err
	}
	run.Stages, err = s.listPipelineRunStages(ctx, runID)
	return run, err
}

func (s *Store) ListPipelineRunLogs(ctx context.Context, runID string, after int64, limit int) ([]domain.PipelineRunLogEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT log.sequence, log.operation_id, COALESCE(log.step_id, ''), log.level, log.source, log.message, log.created_at,
		       stage.stage_id, stage.title, stage.position,
		       CASE WHEN log.operation_id = stage.cleanup_operation_id THEN 'cleanup' ELSE 'execution' END
		FROM pipeline_run_stages stage
		JOIN operation_logs log ON log.operation_id = stage.operation_id OR log.operation_id = stage.cleanup_operation_id
		WHERE stage.run_id = $1 AND log.sequence > $2
		ORDER BY log.sequence
		LIMIT $3
	`, runID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.PipelineRunLogEntry{}
	for rows.Next() {
		var entry domain.PipelineRunLogEntry
		if err := rows.Scan(&entry.Sequence, &entry.OperationID, &entry.StepID, &entry.Level, &entry.Source, &entry.Message, &entry.CreatedAt, &entry.StageID, &entry.StageTitle, &entry.StagePosition, &entry.Phase); err != nil {
			return nil, err
		}
		result = append(result, entry)
	}
	return result, rows.Err()
}

// LatestPipelineStageLog is the most recent message of a run's stage that starts with
// prefix, or ErrNotFound when there is none.
func (s *Store) LatestPipelineStageLog(ctx context.Context, runID, stageID, prefix string) (string, error) {
	var message string
	err := s.pool.QueryRow(ctx, `
		SELECT log.message
		FROM pipeline_run_stages stage
		JOIN operation_logs log ON log.operation_id = stage.operation_id
		WHERE stage.run_id = $1 AND stage.stage_id = $2 AND starts_with(log.message, $3)
		ORDER BY log.sequence DESC
		LIMIT 1
	`, runID, stageID, prefix).Scan(&message)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return message, err
}

// GetResultPipeline returns the pipeline and the cluster of the run of an experiment that
// made a result.
func (s *Store) GetResultPipeline(ctx context.Context, artifactID string) (domain.PipelineDefinition, string, error) {
	var definition domain.PipelineDefinition
	var clusterID string
	err := s.pool.QueryRow(ctx, `
		SELECT pipeline.definition, COALESCE(run.cluster_resource_id, '')
		FROM experiment_trials trial
		JOIN pipeline_runs run ON run.id = trial.pipeline_run_id
		JOIN pipelines pipeline ON pipeline.id = run.pipeline_id
		WHERE trial.result_artifact_id = $1
		LIMIT 1
	`, artifactID).Scan(&definition, &clusterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PipelineDefinition{}, "", ErrNotFound
	}
	return definition, clusterID, err
}

func (s *Store) GetPipelineRunArtifact(ctx context.Context, runID, outputName string) (domain.Artifact, error) {
	return s.GetPipelineRunArtifactFromStage(ctx, runID, "", outputName)
}
func (s *Store) GetPipelineRunArtifactFromStage(ctx context.Context, runID, stageID, outputName string) (domain.Artifact, error) {
	var artifact domain.Artifact
	err := s.pool.QueryRow(ctx, `
		SELECT artifact.id, artifact.operation_id, run.workspace_id, COALESCE(artifact.step_id, ''), COALESCE(artifact.output_name, ''), artifact.name,
		       artifact.artifact_type, artifact.artifact_version, artifact.media_type, artifact.storage_key, artifact.digest, artifact.size_bytes,
		       artifact.storage_digest, artifact.stored_size_bytes, artifact.encryption_nonce, artifact.sensitive, artifact.verified_at, artifact.created_at
		FROM pipeline_runs run
		JOIN pipeline_run_stages stage ON stage.run_id = run.id
		JOIN artifacts artifact ON artifact.operation_id = stage.operation_id
		WHERE run.id = $1 AND artifact.output_name = $2 AND ($3 = '' OR stage.stage_id = $3)
		ORDER BY stage.position, artifact.created_at
		LIMIT 1
	`, runID, outputName, stageID).Scan(&artifact.ID, &artifact.OperationID, &artifact.WorkspaceID, &artifact.StepID, &artifact.OutputName, &artifact.Name,
		&artifact.Type, &artifact.Version, &artifact.MediaType, &artifact.StorageKey, &artifact.Digest, &artifact.SizeBytes,
		&artifact.StorageDigest, &artifact.StoredSizeBytes, &artifact.EncryptionNonce, &artifact.Sensitive, &artifact.VerifiedAt, &artifact.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Artifact{}, ErrNotFound
	}
	return artifact, err
}

func (s *Store) ListPipelineRunArtifacts(ctx context.Context, runID string) ([]domain.Artifact, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT artifact.id, artifact.operation_id, run.workspace_id, COALESCE(artifact.step_id, ''), COALESCE(artifact.output_name, ''), artifact.name,
		       artifact.artifact_type, artifact.artifact_version, artifact.media_type, artifact.storage_key, artifact.digest, artifact.size_bytes,
		       artifact.storage_digest, artifact.stored_size_bytes, artifact.encryption_nonce, artifact.sensitive, artifact.verified_at, artifact.created_at
		FROM pipeline_runs run
		JOIN pipeline_run_stages stage ON stage.run_id = run.id
		JOIN artifacts artifact ON artifact.operation_id = stage.operation_id
		WHERE run.id = $1
		ORDER BY stage.position, artifact.created_at
	`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Artifact{}
	for rows.Next() {
		var artifact domain.Artifact
		if err := rows.Scan(&artifact.ID, &artifact.OperationID, &artifact.WorkspaceID, &artifact.StepID, &artifact.OutputName, &artifact.Name,
			&artifact.Type, &artifact.Version, &artifact.MediaType, &artifact.StorageKey, &artifact.Digest, &artifact.SizeBytes,
			&artifact.StorageDigest, &artifact.StoredSizeBytes, &artifact.EncryptionNonce, &artifact.Sensitive, &artifact.VerifiedAt, &artifact.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, artifact)
	}
	return result, rows.Err()
}

func scanPipelineRun(row scanner) (domain.PipelineRun, error) {
	var run domain.PipelineRun
	err := row.Scan(&run.ID, &run.PipelineID, &run.WorkspaceID, &run.ClusterResourceID, &run.OwnerUserID, &run.IsolationMode, &run.Name, &run.Status, &run.PipelineHash, &run.ResultType, &run.ResultVersion, &run.ResultArtifactID, &run.CancelRequested, &run.TerminalStatus, &run.Error, &run.CreatedAt, &run.QueuedAt, &run.ScheduledFor, &run.StartedAt, &run.CompletedAt, &run.PauseBeforeStage, &run.ExecutionRequested, &run.InitializedAt, &run.ApplicationNamespace, &run.CleanupError)
	if run.Status == domain.OperationRunning && run.TerminalStatus == "" && !run.CancelRequested && run.PauseBeforeStage != "" && !run.ExecutionRequested {
		run.Phase = "initializing"
		if run.InitializedAt != nil {
			run.Phase = "initialized"
		}
	}
	return run, err
}

func (s *Store) listPipelineRunStages(ctx context.Context, runID string) ([]domain.PipelineRunStage, error) {
	stages, err := s.listPipelineRunStagesForRuns(ctx, []string{runID})
	return stages[runID], err
}

func (s *Store) listPipelineRunStagesForRuns(ctx context.Context, runIDs []string) (map[string][]domain.PipelineRunStage, error) {
	result := make(map[string][]domain.PipelineRunStage, len(runIDs))
	for _, runID := range runIDs {
		result[runID] = []domain.PipelineRunStage{}
	}
	if len(runIDs) == 0 {
		return result, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, run_id, position, stage_id, plugin_id, title, status, COALESCE(operation_id, ''), spec, error, started_at, completed_at,
		       COALESCE(cleanup_operation_id, ''), cleanup_status, cleanup_error, cleanup_started_at, cleanup_completed_at
		FROM pipeline_run_stages
		WHERE run_id = ANY($1::text[])
		ORDER BY run_id, position
	`, runIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var stage domain.PipelineRunStage
		if err := rows.Scan(&stage.ID, &stage.RunID, &stage.Position, &stage.StageID, &stage.PluginID, &stage.Title, &stage.Status, &stage.OperationID, &stage.Spec, &stage.Error, &stage.StartedAt, &stage.CompletedAt, &stage.CleanupOperationID, &stage.CleanupStatus, &stage.CleanupError, &stage.CleanupStartedAt, &stage.CleanupCompletedAt); err != nil {
			return nil, err
		}
		result[stage.RunID] = append(result[stage.RunID], stage)
	}
	return result, rows.Err()
}

func (s *Store) ClaimPipelineRun(ctx context.Context, owner string) (domain.PipelineRun, bool, error) {
	var runID string
	err := s.pool.QueryRow(ctx, `
		WITH candidate AS (
			SELECT candidate.id
			FROM pipeline_runs candidate
			LEFT JOIN experiment_trials candidate_trial ON candidate_trial.pipeline_run_id = candidate.id
			LEFT JOIN experiment_variants candidate_variant ON candidate_variant.id = candidate_trial.variant_id
			WHERE candidate.status IN ($1, $2)
			  AND candidate.scheduled_for <= now()
              AND (candidate.application_namespace='' OR NOT application_namespace_reserved(candidate.cluster_resource_id,candidate.application_namespace,candidate.id))
			  AND (candidate.lease_until IS NULL OR candidate.lease_until < now())
              -- Active trials keep running during pool scaling. Queued trials
              -- wait for its lifecycle, so they cannot starve the scaling run.
              AND (candidate.status=$2 OR NOT EXISTS (
                SELECT 1 FROM managed_resources m WHERE m.id=candidate.cluster_resource_id
                AND (m.deleted_at IS NOT NULL OR m.recreation_pipeline_run_id IS NOT NULL
                     OR m.deletion_pipeline_run_id IS NOT NULL OR m.deletion_operation_id IS NOT NULL)
              ))
			  AND NOT EXISTS (
				SELECT 1
				FROM experiment_variants earlier_variant
				JOIN experiment_trials earlier_trial ON earlier_trial.variant_id = earlier_variant.id
				WHERE candidate_variant.experiment_id IS NOT NULL
				  AND earlier_variant.experiment_id = candidate_variant.experiment_id
				  AND (earlier_variant.position < candidate_variant.position OR earlier_variant.position = candidate_variant.position AND earlier_trial.position < candidate_trial.position)
				  AND earlier_trial.status NOT IN ($4, $5, $6)
			  )
			  -- An experiment configuration runs once at a time on a cluster, whoever starts it.
			  AND NOT EXISTS (
				SELECT 1
				FROM pipeline_runs active
				JOIN experiment_trials active_trial ON active_trial.pipeline_run_id = active.id
				JOIN experiment_variants active_variant ON active_variant.id = active_trial.variant_id
				WHERE candidate_variant.configuration_id IS NOT NULL
				  AND active_variant.configuration_id = candidate_variant.configuration_id
				  AND active.cluster_resource_id IS NOT DISTINCT FROM candidate.cluster_resource_id
				  AND active.id <> candidate.id
				  AND active.status = $2
			  )
			  -- One run at a time per person on a cluster; on different clusters they run together.
			  AND NOT EXISTS (
				SELECT 1
				FROM pipeline_runs active
				WHERE candidate.owner_user_id IS NOT NULL
				  AND active.owner_user_id = candidate.owner_user_id
				  AND active.cluster_resource_id IS NOT DISTINCT FROM candidate.cluster_resource_id
				  AND active.id <> candidate.id
				  AND active.status = $2
			  )
			  AND NOT EXISTS (
				SELECT 1
				FROM pipeline_runs active
				WHERE candidate.cluster_resource_id IS NOT NULL
				  AND active.cluster_resource_id = candidate.cluster_resource_id
				  AND active.id <> candidate.id
				  AND active.status = $2
				  AND (candidate.isolation_mode = 'exclusive' OR active.isolation_mode = 'exclusive' OR candidate.application_namespace<>'' AND active.application_namespace=candidate.application_namespace)
			  )
              AND (candidate.status <> $1 OR NOT EXISTS (
                SELECT 1 FROM pipeline_runs previous
                JOIN pipeline_run_stages cleanup ON cleanup.run_id=previous.id
                WHERE previous.cluster_resource_id=candidate.cluster_resource_id
                  AND previous.id<>candidate.id AND previous.status IN ($4,$5,$6)
                  AND cleanup.cleanup_status IN ('failed','canceled')
                  AND EXISTS(SELECT 1 FROM experiment_trials t WHERE t.pipeline_run_id=previous.id)
                  AND (candidate.isolation_mode='exclusive' OR previous.isolation_mode='exclusive'
                       OR candidate.application_namespace<>'' AND candidate.application_namespace=previous.application_namespace)
              ))
			ORDER BY candidate.scheduled_for, candidate.created_at
			FOR UPDATE OF candidate SKIP LOCKED
			LIMIT 1
		)
		UPDATE pipeline_runs r
		SET status = $2, started_at = COALESCE(started_at, now()), lease_owner = $3, lease_until = now() + interval '15 seconds'
		FROM candidate
		WHERE r.id = candidate.id
		RETURNING r.id
	`, domain.OperationQueued, domain.OperationRunning, owner, domain.OperationSucceeded, domain.OperationFailed, domain.OperationCanceled).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PipelineRun{}, false, nil
	}
	if duplicate(err) {
		return domain.PipelineRun{}, false, nil
	}
	if err != nil {
		return domain.PipelineRun{}, false, err
	}
	run, err := s.GetPipelineRun(ctx, runID)
	return run, err == nil, err
}

func (s *Store) ReleasePipelineRun(ctx context.Context, runID, owner string, delays ...time.Duration) error {
	delay := time.Duration(0)
	if len(delays) > 0 {
		delay = delays[0]
	}
	_, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET lease_owner = NULL,
 lease_until = CASE WHEN $3::double precision > 0 AND status='running' THEN now()+($3::double precision * interval '1 second') ELSE NULL END
 WHERE id = $1 AND lease_owner = $2`, runID, owner, delay.Seconds())
	return err
}

func (s *Store) CreatePipelineStageOperation(ctx context.Context, runID, runStageID, owner string, operation domain.Operation) (domain.Operation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Operation{}, err
	}
	defer tx.Rollback(ctx)
	var status string
	err = tx.QueryRow(ctx, `
		SELECT s.status
		FROM pipeline_run_stages s
		JOIN pipeline_runs r ON r.id = s.run_id
		WHERE s.id = $1 AND s.run_id = $2 AND r.status = $3 AND r.lease_owner = $4 AND r.lease_until > now()
		FOR UPDATE OF s, r
	`, runStageID, runID, domain.OperationRunning, owner).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Operation{}, ErrConflict
	}
	if err != nil {
		return domain.Operation{}, err
	}
	if status != domain.StepPending {
		return domain.Operation{}, ErrConflict
	}
	plan, err := json.Marshal(operation.Plan)
	if err != nil {
		return domain.Operation{}, err
	}
	validation, err := json.Marshal(operation.Validation)
	if err != nil {
		return domain.Operation{}, err
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO operations (id, workspace_id, plugin_id, plugin_version, plugin_digest, title, status, spec, plan, validation, plan_hash, queued_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now())
		RETURNING created_at, queued_at
	`, operation.ID, operation.WorkspaceID, operation.PluginID, operation.PluginVersion, operation.PluginDigest, operation.Title, domain.OperationQueued, operation.Spec, plan, validation, operation.PlanHash).Scan(&operation.CreatedAt, &operation.QueuedAt)
	if err != nil {
		return domain.Operation{}, err
	}
	operation.Status = domain.OperationQueued
	for position, planned := range operation.Plan.Steps {
		step := domain.OperationStep{ID: operation.ID + "_" + planned.ID, OperationID: operation.ID, Position: position + 1, Name: planned.Name, Status: domain.StepPending, Input: planned.Input}
		_, err = tx.Exec(ctx, `
			INSERT INTO operation_steps (id, operation_id, position, name, status, input)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, step.ID, step.OperationID, step.Position, step.Name, step.Status, step.Input)
		if err != nil {
			return domain.Operation{}, err
		}
		operation.Steps = append(operation.Steps, step)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO operation_logs (operation_id, level, source, message)
		VALUES ($1, 'info', 'pipeline', $2)
	`, operation.ID, fmt.Sprintf("Pipeline run %s queued validated stage %s.", runID, runStageID))
	if err != nil {
		return domain.Operation{}, err
	}
	command, err := tx.Exec(ctx, `
		UPDATE pipeline_run_stages
		SET status = $2, operation_id = $3, spec = $4, started_at = now()
		WHERE id = $1 AND status = $5
	`, runStageID, domain.StepQueued, operation.ID, operation.Spec, domain.StepPending)
	if err != nil || command.RowsAffected() != 1 {
		if err == nil {
			err = ErrConflict
		}
		return domain.Operation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Operation{}, err
	}
	return operation, nil
}

func (s *Store) SyncPipelineRunStage(ctx context.Context, runStageID string, operation domain.Operation) error {
	status := operation.Status
	if status == domain.OperationReady || status == domain.OperationQueued {
		status = domain.StepQueued
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE pipeline_run_stages
		SET status = $2, error = $3,
		    completed_at = CASE WHEN $2 IN ($4, $5, $6) THEN COALESCE(completed_at, now()) ELSE completed_at END
		WHERE id = $1 AND operation_id = $7
	`, runStageID, status, operation.Error, domain.StepSucceeded, domain.StepFailed, domain.StepCanceled, operation.ID)
	return err
}

func (s *Store) CreatePipelineCleanupOperation(ctx context.Context, runID, runStageID, owner string, operation domain.Operation) (domain.Operation, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Operation{}, err
	}
	defer tx.Rollback(ctx)
	var cleanupStatus string
	err = tx.QueryRow(ctx, `
		SELECT s.cleanup_status
		FROM pipeline_run_stages s
		JOIN pipeline_runs r ON r.id = s.run_id
		WHERE s.id = $1 AND s.run_id = $2 AND s.status IN ($3, $4, $5) AND r.status = $6 AND r.lease_owner = $7 AND r.lease_until > now()
		FOR UPDATE OF s, r
	`, runStageID, runID, domain.StepSucceeded, domain.StepFailed, domain.StepCanceled, domain.OperationRunning, owner).Scan(&cleanupStatus)
	if errors.Is(err, pgx.ErrNoRows) || cleanupStatus != domain.StepPending {
		return domain.Operation{}, ErrConflict
	}
	if err != nil {
		return domain.Operation{}, err
	}
	plan, err := json.Marshal(operation.Plan)
	if err != nil {
		return domain.Operation{}, err
	}
	validation, err := json.Marshal(operation.Validation)
	if err != nil {
		return domain.Operation{}, err
	}
	err = tx.QueryRow(ctx, `
		INSERT INTO operations (id, workspace_id, plugin_id, plugin_version, plugin_digest, title, status, spec, plan, validation, plan_hash, queued_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, now())
		RETURNING created_at, queued_at
	`, operation.ID, operation.WorkspaceID, operation.PluginID, operation.PluginVersion, operation.PluginDigest, operation.Title, domain.OperationQueued, operation.Spec, plan, validation, operation.PlanHash).Scan(&operation.CreatedAt, &operation.QueuedAt)
	if err != nil {
		return domain.Operation{}, err
	}
	operation.Status = domain.OperationQueued
	for position, planned := range operation.Plan.Steps {
		step := domain.OperationStep{ID: operation.ID + "_" + planned.ID, OperationID: operation.ID, Position: position + 1, Name: planned.Name, Status: domain.StepPending, Input: planned.Input}
		if _, err = tx.Exec(ctx, `
			INSERT INTO operation_steps (id, operation_id, position, name, status, input)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, step.ID, step.OperationID, step.Position, step.Name, step.Status, step.Input); err != nil {
			return domain.Operation{}, err
		}
		operation.Steps = append(operation.Steps, step)
	}
	if _, err = tx.Exec(ctx, `
		INSERT INTO operation_logs (operation_id, level, source, message)
		VALUES ($1, 'info', 'pipeline', $2)
	`, operation.ID, fmt.Sprintf("Pipeline run %s queued verified cleanup for stage %s.", runID, runStageID)); err != nil {
		return domain.Operation{}, err
	}
	command, err := tx.Exec(ctx, `
		UPDATE pipeline_run_stages
		SET cleanup_status = $2, cleanup_operation_id = $3, cleanup_started_at = now()
		WHERE id = $1 AND cleanup_status = $4
	`, runStageID, domain.StepQueued, operation.ID, domain.StepPending)
	if err != nil || command.RowsAffected() != 1 {
		if err == nil {
			err = ErrConflict
		}
		return domain.Operation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Operation{}, err
	}
	return operation, nil
}

func (s *Store) SyncPipelineRunStageCleanup(ctx context.Context, runStageID string, operation domain.Operation) error {
	status := operation.Status
	if status == domain.OperationReady || status == domain.OperationQueued {
		status = domain.StepQueued
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE pipeline_run_stages
		SET cleanup_status = $2, cleanup_error = $3,
		    cleanup_completed_at = CASE WHEN $2 IN ($4, $5, $6) THEN COALESCE(cleanup_completed_at, now()) ELSE cleanup_completed_at END
		WHERE id = $1 AND cleanup_operation_id = $7
	`, runStageID, status, operation.Error, domain.StepSucceeded, domain.StepFailed, domain.StepCanceled, operation.ID)
	return err
}

func (s *Store) SkipPipelineRunStageCleanup(ctx context.Context, runID, runStageID, owner string) error {
	command, err := s.pool.Exec(ctx, `
		UPDATE pipeline_run_stages s
		SET cleanup_status = 'skipped', cleanup_completed_at = now()
		FROM pipeline_runs r
		WHERE s.id = $1 AND s.run_id = $2 AND s.cleanup_status = $3
		  AND r.id = s.run_id AND r.status = $4 AND r.lease_owner = $5 AND r.lease_until > now()
	`, runStageID, runID, domain.StepPending, domain.OperationRunning, owner)
	if err != nil {
		return err
	}
	if command.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Store) FailPipelineRunStage(ctx context.Context, runStageID, status, message string) error {
	if status != domain.StepFailed && status != domain.StepCanceled {
		return errors.New("pipeline stage terminal status is invalid")
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE pipeline_run_stages
		SET status = $2, error = $3, completed_at = now()
		WHERE id = $1 AND status NOT IN ($4, $5, $6)
	`, runStageID, status, message, domain.StepSucceeded, domain.StepFailed, domain.StepCanceled)
	return err
}

// CompletePipelineRun records a successful run. A non-empty cleanupError keeps
// the verified result but reports that the environment may not be clean: later
// sequential runs of the same experiment are canceled exactly as after a failure,
// and managed resource transitions are not applied.
func (s *Store) CompletePipelineRun(ctx context.Context, runID, owner, artifactID string, cleanupError ...string) error {
	warning := strings.TrimSpace(strings.Join(cleanupError, "; "))
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	command, err := tx.Exec(ctx, `
		UPDATE pipeline_runs
		SET status = $3, result_artifact_id = NULLIF($4, ''), cleanup_error = $7, terminal_status = NULL,
		    completed_at = now(), lease_owner = NULL, lease_until = NULL
		WHERE id = $1 AND lease_owner = $2 AND status = $5
		  AND NOT EXISTS (SELECT 1 FROM pipeline_run_stages WHERE run_id = $1 AND status <> $6)
	`, runID, owner, domain.OperationSucceeded, artifactID, domain.OperationRunning, domain.StepSucceeded, warning)
	if err != nil {
		return err
	}
	if command.RowsAffected() != 1 {
		return ErrConflict
	}
	if warning != "" {
		if err := cancelLaterSequentialTrials(ctx, tx, runID, "Not started because cleanup of an earlier run failed and the environment may not be clean."); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE managed_resources
		SET deleted_at = now(), updated_at = now()
		WHERE deletion_pipeline_run_id = $1 AND deleted_at IS NULL
	`, runID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE managed_resources
		SET pipeline_id = recreation_pipeline_id,
		    pipeline_run_id = recreation_pipeline_run_id,
		    recreation_pipeline_id = NULL,
		    recreation_pipeline_run_id = NULL,
		    updated_at = now()
		WHERE recreation_pipeline_run_id = $1 AND deleted_at IS NULL
	`, runID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) BeginPipelineRunTermination(ctx context.Context, runID, owner, status, message string) error {
	if status != domain.OperationFailed && status != domain.OperationCanceled {
		return errors.New("pipeline terminal status is invalid")
	}
	command, err := s.pool.Exec(ctx, `
		UPDATE pipeline_runs
		SET terminal_status = $3, error = $4
		WHERE id = $1 AND lease_owner = $2 AND status = $5
	`, runID, owner, status, message, domain.OperationRunning)
	if err != nil {
		return err
	}
	if command.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Store) FailPipelineRun(ctx context.Context, runID, owner, status, message string) error {
	if status != domain.OperationFailed && status != domain.OperationCanceled {
		return errors.New("pipeline terminal status is invalid")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	command, err := tx.Exec(ctx, `
		UPDATE pipeline_runs
		SET status = $3, error = $4, completed_at = now(), lease_owner = NULL, lease_until = NULL
		WHERE id = $1 AND lease_owner = $2 AND status = $5
	`, runID, owner, status, message, domain.OperationRunning)
	if err != nil {
		return err
	}
	if command.RowsAffected() != 1 {
		return ErrConflict
	}
	if err := cancelLaterSequentialTrials(ctx, tx, runID, "Not started because an earlier sequential run failed or was canceled."); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Sequential runs never start after an earlier run left the environment in an
// unknown state.
func cancelLaterSequentialTrials(ctx context.Context, tx pgx.Tx, runID, message string) error {
	_, err := tx.Exec(ctx, `
		WITH current_trial AS (
			SELECT variant.experiment_id, variant.position AS variant_position, trial.position AS trial_position
			FROM experiment_trials trial
			JOIN experiment_variants variant ON variant.id = trial.variant_id
			WHERE trial.pipeline_run_id = $1
		), canceled_runs AS (
			UPDATE pipeline_runs pending
			SET status = $2, error = $3, completed_at = now(), lease_owner = NULL, lease_until = NULL
			FROM experiment_trials trial
			JOIN experiment_variants variant ON variant.id = trial.variant_id
			JOIN current_trial current ON current.experiment_id = variant.experiment_id
			WHERE pending.id = trial.pipeline_run_id AND pending.status = $4
			  AND (variant.position > current.variant_position OR variant.position = current.variant_position AND trial.position > current.trial_position)
			RETURNING pending.id
		)
		UPDATE experiment_trials trial
		SET status = $2, error = $3, completed_at = now(), updated_at = now()
		FROM canceled_runs
		WHERE trial.pipeline_run_id = canceled_runs.id AND trial.status = $4
	`, runID, domain.OperationCanceled, message, domain.OperationQueued)
	return err
}

func (s *Store) RequestPipelineRunCancel(ctx context.Context, runID string) error {
	command, err := s.pool.Exec(ctx, `
		UPDATE pipeline_runs
		SET cancel_requested = true
		WHERE id = $1 AND status IN ($2, $3)
	`, runID, domain.OperationQueued, domain.OperationRunning)
	if err != nil {
		return err
	}
	if command.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Store) RequestExperimentCancel(ctx context.Context, experimentID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM experiments WHERE id = $1 FOR UPDATE`, experimentID).Scan(&status); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if !cancelableExperimentStatus(status) {
		return ErrConflict
	}
	const message = "Canceled by user before start."
	queued, err := tx.Exec(ctx, `
		UPDATE pipeline_runs run
		SET status = $2, cancel_requested = true, error = $3, completed_at = now(), lease_owner = NULL, lease_until = NULL
		FROM experiment_trials trial
		JOIN experiment_variants variant ON variant.id = trial.variant_id
		WHERE variant.experiment_id = $1 AND run.id = trial.pipeline_run_id AND run.status = $4
	`, experimentID, domain.OperationCanceled, message, domain.OperationQueued)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE pipeline_run_stages stage
		SET status = $2, error = $3, completed_at = now()
		FROM pipeline_runs run
		JOIN experiment_trials trial ON trial.pipeline_run_id = run.id
		JOIN experiment_variants variant ON variant.id = trial.variant_id
		WHERE variant.experiment_id = $1 AND stage.run_id = run.id AND run.status = $4 AND stage.status = $5
	`, experimentID, domain.StepCanceled, message, domain.OperationCanceled, domain.StepPending); err != nil {
		return err
	}
	running, err := tx.Exec(ctx, `
		UPDATE pipeline_runs run
		SET cancel_requested = true
		FROM experiment_trials trial
		JOIN experiment_variants variant ON variant.id = trial.variant_id
		WHERE variant.experiment_id = $1 AND run.id = trial.pipeline_run_id AND run.status = $2
	`, experimentID, domain.OperationRunning)
	if err != nil {
		return err
	}
	if queued.RowsAffected()+running.RowsAffected() == 0 {
		return ErrConflict
	}
	if _, err := tx.Exec(ctx, `
		UPDATE experiment_trials trial
		SET status = $2, error = $3, completed_at = now(), updated_at = now()
		FROM pipeline_runs run, experiment_variants variant
		WHERE variant.experiment_id = $1 AND trial.variant_id = variant.id AND trial.pipeline_run_id = run.id
		  AND run.status = $2 AND trial.status = $4
	`, experimentID, domain.OperationCanceled, message, domain.OperationQueued); err != nil {
		return err
	}
	nextStatus := domain.OperationCanceled
	if running.RowsAffected() > 0 {
		nextStatus = domain.OperationRunning
	}
	if _, err := tx.Exec(ctx, `UPDATE experiments SET status = $2, updated_at = now() WHERE id = $1`, experimentID, nextStatus); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func cancelableExperimentStatus(status string) bool {
	return status == domain.OperationQueued || status == domain.OperationRunning || status == "initializing" || status == "initialized"
}

func (s *Store) SyncExperimentPipelineRun(ctx context.Context, runID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var experimentID string
	err = tx.QueryRow(ctx, `SELECT e.id FROM experiments e JOIN experiment_variants v ON v.experiment_id=e.id JOIN experiment_trials t ON t.variant_id=v.id WHERE t.pipeline_run_id=$1 FOR UPDATE OF e`, runID).Scan(&experimentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `
		UPDATE experiment_trials t
		SET status = CASE WHEN r.status='running' AND r.terminal_status IS NULL AND NOT r.cancel_requested AND r.pause_before_stage<>'' AND NOT r.execution_requested THEN CASE WHEN r.initialized_at IS NULL THEN 'initializing' ELSE 'initialized' END ELSE r.status END,
		    operation_id = (SELECT operation_id FROM pipeline_run_stages WHERE run_id = r.id AND operation_id IS NOT NULL ORDER BY position DESC LIMIT 1),
		    result_artifact_id = r.result_artifact_id,
		    error = r.error,
		    cleanup_error = r.cleanup_error,
		    updated_at = now(),
		    completed_at = r.completed_at
		FROM pipeline_runs r, experiment_variants v
		WHERE t.pipeline_run_id = r.id AND r.id = $1 AND v.id = t.variant_id
		RETURNING v.experiment_id
	`, runID).Scan(&experimentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		UPDATE experiments e
		SET status = summary.status,
		    updated_at = now()
		FROM (
			SELECT v.experiment_id,
			       CASE
			           WHEN bool_and(t.status = $2) THEN $2
			           WHEN bool_and(t.status IN ($2, $3, $4)) AND bool_or(t.status = $3 OR t.cleanup_error <> '') THEN $3
			           WHEN bool_and(t.status IN ($2, $3, $4)) THEN $4
			           WHEN bool_or(t.status = 'initialized') THEN 'initialized'
                   WHEN bool_or(t.status = 'initializing') THEN 'initializing'
		           WHEN bool_or(t.status <> $5) THEN $6
			           ELSE $5
			       END AS status
			FROM experiment_variants v
			JOIN experiment_trials t ON t.variant_id = v.id
			WHERE v.experiment_id = $1
			GROUP BY v.experiment_id
		) summary
		WHERE e.id = summary.experiment_id
	`, experimentID, domain.OperationSucceeded, domain.OperationFailed, domain.OperationCanceled, domain.OperationQueued, domain.OperationRunning)
	if err != nil {
		return err
	}
	if err := scheduleRestAfterRun(ctx, tx, runID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// scheduleRestAfterRun delays the next sequential run of the experiment by the
// configured rest. It only moves scheduled_for forward, so no worker sleeps and
// repeated synchronizations are idempotent.
func scheduleRestAfterRun(ctx context.Context, tx pgx.Tx, runID string) error {
	_, err := tx.Exec(ctx, `
		WITH finished AS (
			SELECT e.id AS experiment_id, e.rest_seconds_between_trials AS rest, v.position AS variant_position, t.position AS trial_position, r.completed_at
			FROM pipeline_runs r
			JOIN experiment_trials t ON t.pipeline_run_id = r.id
			JOIN experiment_variants v ON v.id = t.variant_id
			JOIN experiments e ON e.id = v.experiment_id
			WHERE r.id = $1 AND r.status IN ($2, $3, $4) AND r.completed_at IS NOT NULL AND e.rest_seconds_between_trials > 0
		), next_run AS (
			SELECT t.pipeline_run_id AS id, finished.completed_at + finished.rest * interval '1 second' AS not_before
			FROM finished
			JOIN experiment_variants v ON v.experiment_id = finished.experiment_id
			JOIN experiment_trials t ON t.variant_id = v.id
			WHERE t.pipeline_run_id IS NOT NULL
			  AND (v.position > finished.variant_position OR v.position = finished.variant_position AND t.position > finished.trial_position)
			ORDER BY v.position, t.position
			LIMIT 1
		)
		UPDATE pipeline_runs r
		SET scheduled_for = GREATEST(r.scheduled_for, next_run.not_before)
		FROM next_run
		WHERE r.id = next_run.id AND r.status = $5
	`, runID, domain.OperationSucceeded, domain.OperationFailed, domain.OperationCanceled, domain.OperationQueued)
	return err
}

// Keep ownership while a final read-only cleanup health gate contacts the cluster.
func (s *Store) RenewPipelineRunLease(ctx context.Context, runID, owner string) error {
	result, err := s.pool.Exec(ctx, `UPDATE pipeline_runs SET lease_until = now() + interval '15 seconds' WHERE id=$1 AND lease_owner=$2 AND lease_until > now() AND status='running'`, runID, owner)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return errors.New("pipeline run lease was lost during cleanup verification")
	}
	return nil
}
