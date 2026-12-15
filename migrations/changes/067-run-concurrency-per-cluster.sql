-- A person runs one experiment at a time on a cluster; on different clusters they run
-- together. An experiment configuration runs once at a time on a cluster, whoever starts
-- it. The worker admits runs by the same rules; this guard keeps them under concurrency.
CREATE OR REPLACE FUNCTION guard_pipeline_run_concurrency() RETURNS trigger AS $$
BEGIN
    IF NEW.status <> 'running' OR (TG_OP = 'UPDATE' AND OLD.status = 'running') THEN
        RETURN NEW;
    END IF;
    IF NEW.owner_user_id IS NOT NULL THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('user:' || NEW.owner_user_id, 0));
        IF EXISTS (
            SELECT 1 FROM pipeline_runs active
            WHERE active.owner_user_id = NEW.owner_user_id AND active.id <> NEW.id AND active.status = 'running'
              AND active.cluster_resource_id IS NOT DISTINCT FROM NEW.cluster_resource_id
        ) THEN
            RAISE EXCEPTION 'user already has an active experiment on this cluster' USING ERRCODE = '23505';
        END IF;
    END IF;
    IF NEW.cluster_resource_id IS NOT NULL THEN
        PERFORM pg_advisory_xact_lock(hashtextextended('cluster:' || NEW.cluster_resource_id, 0));
        IF EXISTS (
            SELECT 1 FROM pipeline_runs active
            WHERE active.cluster_resource_id = NEW.cluster_resource_id AND active.id <> NEW.id AND active.status = 'running'
              AND (NEW.isolation_mode = 'exclusive' OR active.isolation_mode = 'exclusive')
        ) THEN
            RAISE EXCEPTION 'cluster has a conflicting active experiment' USING ERRCODE = '23505';
        END IF;
        IF EXISTS (
            SELECT 1
            FROM experiment_trials new_trial
            JOIN experiment_variants new_variant ON new_variant.id = new_trial.variant_id
            JOIN experiment_variants active_variant ON active_variant.configuration_id = new_variant.configuration_id
            JOIN experiment_trials active_trial ON active_trial.variant_id = active_variant.id
            JOIN pipeline_runs active ON active.id = active_trial.pipeline_run_id
            WHERE new_trial.pipeline_run_id = NEW.id
              AND active.cluster_resource_id = NEW.cluster_resource_id AND active.id <> NEW.id AND active.status = 'running'
        ) THEN
            RAISE EXCEPTION 'the experiment already runs on this cluster' USING ERRCODE = '23505';
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
