-- A simulation tries autoscalers of the Catalog against a model of a cluster. One runs at
-- a time; the others stay until an administrator deletes them.
CREATE TABLE simulations (
    id text PRIMARY KEY,
    requested_by text REFERENCES users(id) ON DELETE SET NULL,
    status text NOT NULL CHECK (status IN ('running', 'succeeded', 'failed', 'stopped')),
    settings jsonb NOT NULL,
    percent integer NOT NULL DEFAULT 0 CHECK (percent BETWEEN 0 AND 100),
    result jsonb,
    error text NOT NULL DEFAULT '',
    started_at timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz
);

CREATE INDEX simulations_latest ON simulations (started_at DESC);
CREATE UNIQUE INDEX simulations_one_running ON simulations ((true)) WHERE status = 'running';
