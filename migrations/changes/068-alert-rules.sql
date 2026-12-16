CREATE TABLE alert_rules (
 id text PRIMARY KEY,
 name text NOT NULL CHECK (length(name) BETWEEN 1 AND 120),
 enabled boolean NOT NULL,
 notify_recovery boolean NOT NULL,
 selectors jsonb NOT NULL,
 condition jsonb NOT NULL,
 created_by text REFERENCES users(id) ON DELETE SET NULL,
 updated_by text REFERENCES users(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE alert_rule_recipients (
 rule_id text NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
 user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 PRIMARY KEY(rule_id,user_id)
);
CREATE TABLE alert_rule_states (
 rule_id text PRIMARY KEY REFERENCES alert_rules(id) ON DELETE CASCADE,
 matching_since timestamptz,
 active boolean NOT NULL DEFAULT false,
 sequence bigint NOT NULL DEFAULT 0
);
ALTER TABLE telegram_outbox DROP CONSTRAINT telegram_outbox_event_check;
ALTER TABLE telegram_outbox ADD CONSTRAINT telegram_outbox_event_check CHECK(event IN ('completed','failed','test','alert'));
ALTER TABLE telegram_outbox ADD COLUMN alert_rule_id text REFERENCES alert_rules(id) ON DELETE CASCADE;
ALTER TABLE telegram_outbox ADD COLUMN alert_sequence bigint;
ALTER TABLE telegram_outbox ADD COLUMN alert_body text NOT NULL DEFAULT '';
ALTER TABLE telegram_outbox ADD CONSTRAINT telegram_outbox_alert_payload CHECK(event<>'alert' OR (alert_rule_id IS NOT NULL AND alert_sequence IS NOT NULL AND length(alert_body)>0));
CREATE UNIQUE INDEX telegram_outbox_alert_once ON telegram_outbox(alert_rule_id,alert_sequence,user_id);
