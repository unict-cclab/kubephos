CREATE TABLE cluster_autoscaler_policies (
 id text PRIMARY KEY,
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 kind text NOT NULL CHECK(kind IN ('pending-pods','custom-image')),
 image text NOT NULL DEFAULT '',
 parameters jsonb NOT NULL DEFAULT '{}' CHECK(jsonb_typeof(parameters)='object'),
 created_by text REFERENCES users(id) ON DELETE SET NULL,
 updated_by text REFERENCES users(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE pool_autoscalers (
 id text PRIMARY KEY,
 cluster_id text NOT NULL REFERENCES managed_resources(id) ON DELETE CASCADE,
 member text NOT NULL DEFAULT '',
 pool text NOT NULL,
 enabled boolean NOT NULL DEFAULT false,
 policy_id text REFERENCES cluster_autoscaler_policies(id) ON DELETE RESTRICT,
 min_nodes integer NOT NULL CHECK(min_nodes>=1),
 max_nodes integer NOT NULL CHECK(max_nodes>=min_nodes AND max_nodes<=12),
 interval_seconds integer NOT NULL CHECK(interval_seconds BETWEEN 30 AND 3600),
 cooldown_seconds integer NOT NULL CHECK(cooldown_seconds BETWEEN 60 AND 86400),
 parameters jsonb NOT NULL DEFAULT '{}' CHECK(jsonb_typeof(parameters)='object'),
 revision bigint NOT NULL DEFAULT 1,
 updated_by text REFERENCES users(id) ON DELETE SET NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 next_check_at timestamptz NOT NULL DEFAULT now(),
 lease_id text NOT NULL DEFAULT '',
 cordoned_node text NOT NULL DEFAULT '',
 cordoned_owner text NOT NULL DEFAULT '',
 lease_until timestamptz,
 status text NOT NULL DEFAULT 'idle',
 message text NOT NULL DEFAULT '',
 last_scaled_at timestamptz,
 empty_since timestamptz,
 UNIQUE(cluster_id,member,pool),
 CHECK(NOT enabled OR policy_id IS NOT NULL)
);
CREATE TABLE pool_scaling_events (
 id text PRIMARY KEY,
 autoscaler_id text NOT NULL REFERENCES pool_autoscalers(id) ON DELETE CASCADE,
 pipeline_run_id text REFERENCES pipeline_runs(id) ON DELETE SET NULL,
 previous_nodes integer NOT NULL,
 desired_nodes integer NOT NULL,
 reason text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pool_autoscalers_due ON pool_autoscalers(next_check_at) WHERE enabled;
CREATE INDEX pool_scaling_events_history ON pool_scaling_events(autoscaler_id,created_at DESC);

-- A running experiment keeps its admission while a pool is being scaled.
-- New runs are still admitted only when the managed lifecycle is ready.
CREATE OR REPLACE FUNCTION guard_cluster_maintenance() RETURNS trigger AS $$
DECLARE cluster managed_resources%ROWTYPE;
BEGIN
 IF NEW.cluster_resource_id IS NULL OR NEW.status NOT IN ('queued','running') THEN RETURN NEW; END IF;
 IF TG_OP='UPDATE' AND OLD.status='running' AND NEW.status='running'
    AND OLD.cluster_resource_id IS NOT DISTINCT FROM NEW.cluster_resource_id THEN RETURN NEW; END IF;
 SELECT * INTO cluster FROM managed_resources WHERE id=NEW.cluster_resource_id FOR UPDATE;
 IF NOT FOUND OR cluster.deleted_at IS NOT NULL OR cluster.recreation_pipeline_run_id IS NOT NULL OR cluster.deletion_pipeline_run_id IS NOT NULL OR cluster.deletion_operation_id IS NOT NULL THEN
  RAISE EXCEPTION 'cluster is undergoing maintenance or is unavailable' USING ERRCODE='23505';
 END IF;
 RETURN NEW;
END;
$$ LANGUAGE plpgsql;
