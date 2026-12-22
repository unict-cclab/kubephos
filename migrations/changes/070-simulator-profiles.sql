-- What the simulator learned of each cluster and application from their real runs. The
-- experiment is the latest calibration run an administrator asked for.
CREATE TABLE simulator_profiles (
    cluster_resource_id text NOT NULL REFERENCES managed_resources(id) ON DELETE CASCADE,
    application_id text NOT NULL,
    profile jsonb,
    calibrated_at timestamptz,
    experiment_id text REFERENCES experiments(id) ON DELETE SET NULL,
    PRIMARY KEY (cluster_resource_id, application_id)
);

-- The results already read for a calibration, and why those that taught nothing did not.
CREATE TABLE simulator_runs (
    artifact_id text PRIMARY KEY REFERENCES artifacts(id) ON DELETE CASCADE,
    cluster_resource_id text NOT NULL REFERENCES managed_resources(id) ON DELETE CASCADE,
    application_id text NOT NULL DEFAULT '',
    usable boolean NOT NULL,
    reason text NOT NULL DEFAULT '',
    finished_at timestamptz NOT NULL
);

CREATE INDEX simulator_runs_latest ON simulator_runs (cluster_resource_id, application_id, finished_at DESC) WHERE usable;
