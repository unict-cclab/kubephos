-- The experiments that calibrate the simulator for the first time, apart from those of the users,
-- which refine what they taught.
CREATE TABLE simulator_calibrations (
    experiment_id text PRIMARY KEY REFERENCES experiments(id) ON DELETE CASCADE,
    cluster_resource_id text NOT NULL REFERENCES managed_resources(id) ON DELETE CASCADE,
    application_id text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO simulator_calibrations (experiment_id, cluster_resource_id, application_id)
SELECT experiment_id, cluster_resource_id, application_id FROM simulator_profiles WHERE experiment_id IS NOT NULL;

DELETE FROM simulator_profiles WHERE profile IS NULL;
ALTER TABLE simulator_profiles DROP COLUMN experiment_id;
ALTER TABLE simulator_profiles ALTER COLUMN profile SET NOT NULL;
ALTER TABLE simulator_profiles ALTER COLUMN calibrated_at SET NOT NULL;

-- Online Boutique teaches the simulator only when it runs with Istio: its results are read again.
DELETE FROM simulator_runs WHERE application_id = 'dev.kubephos.online-boutique';
DELETE FROM simulator_profiles WHERE application_id = 'dev.kubephos.online-boutique';
UPDATE simulations SET settings = jsonb_set(settings, '{application,id}', '"dev.kubephos.online-boutique"') WHERE settings->'application'->>'id' = 'online-boutique';

-- The latest simulations stay by themselves; the kept ones until an administrator deletes them.
ALTER TABLE simulations ADD COLUMN name text NOT NULL DEFAULT '';
ALTER TABLE simulations ADD COLUMN kept boolean NOT NULL DEFAULT false;
