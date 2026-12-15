-- A benchmark measures the application nodes of a cluster and scores them from 1 to 100.
-- One runs at a time on a cluster; results stay until the cluster is deleted.
CREATE TABLE cluster_benchmarks (
    id text PRIMARY KEY,
    cluster_resource_id text NOT NULL REFERENCES managed_resources(id) ON DELETE CASCADE,
    requested_by text REFERENCES users(id) ON DELETE SET NULL,
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed')),
    stage text NOT NULL DEFAULT '',
    percent integer NOT NULL DEFAULT 0 CHECK (percent BETWEEN 0 AND 100),
    result jsonb,
    error text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);

CREATE INDEX cluster_benchmarks_cluster ON cluster_benchmarks (cluster_resource_id, started_at DESC);
CREATE UNIQUE INDEX cluster_benchmarks_one_running ON cluster_benchmarks (cluster_resource_id) WHERE status = 'running';
