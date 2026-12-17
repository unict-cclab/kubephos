package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"kubephos.dev/kubephos/internal/alerting"
	"kubephos.dev/kubephos/internal/id"
)

type AlertRule struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	Enabled        bool                `json:"enabled"`
	NotifyRecovery bool                `json:"notifyRecovery"`
	Selectors      []alerting.Selector `json:"selectors"`
	Condition      alerting.Condition  `json:"condition"`
	RecipientIDs   []string            `json:"recipientIds"`
	CreatedBy      string              `json:"createdBy"`
	UpdatedBy      string              `json:"modifiedBy"`
	CreatedAt      time.Time           `json:"createdAt"`
	UpdatedAt      time.Time           `json:"updatedAt"`
	Active         bool                `json:"active"`
}
type AlertRecipient struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *Store) AlertRecipients(ctx context.Context) ([]AlertRecipient, error) {
	rows, err := s.pool.Query(ctx, `SELECT u.id,u.username FROM users u JOIN telegram_preferences p ON p.user_id=u.id WHERE u.enabled AND p.enabled AND p.chat_id IS NOT NULL AND EXISTS(SELECT 1 FROM telegram_integration WHERE enabled) ORDER BY u.username`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (AlertRecipient, error) {
		var r AlertRecipient
		err := row.Scan(&r.ID, &r.Name)
		return r, err
	})
}

const alertRuleSelect = `SELECT r.id,r.name,r.enabled,r.notify_recovery,r.selectors,r.condition,
 ARRAY(SELECT user_id FROM alert_rule_recipients WHERE rule_id=r.id ORDER BY user_id),coalesce(c.username,''),coalesce(u.username,''),r.created_at,r.updated_at,coalesce(s.active,false)
 FROM alert_rules r LEFT JOIN users c ON c.id=r.created_by LEFT JOIN users u ON u.id=r.updated_by LEFT JOIN alert_rule_states s ON s.rule_id=r.id`

func scanAlertRule(row pgx.CollectableRow) (AlertRule, error) {
	var r AlertRule
	var selectors, condition []byte
	err := row.Scan(&r.ID, &r.Name, &r.Enabled, &r.NotifyRecovery, &selectors, &condition, &r.RecipientIDs, &r.CreatedBy, &r.UpdatedBy, &r.CreatedAt, &r.UpdatedAt, &r.Active)
	if err != nil {
		return r, err
	}
	if err = json.Unmarshal(selectors, &r.Selectors); err != nil {
		return r, err
	}
	err = json.Unmarshal(condition, &r.Condition)
	return r, err
}
func (s *Store) ListAlertRules(ctx context.Context) ([]AlertRule, error) {
	rows, err := s.pool.Query(ctx, alertRuleSelect+` ORDER BY lower(r.name),r.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanAlertRule)
}
func ValidateAlertRule(r AlertRule) error {
	if strings.TrimSpace(r.Name) == "" || len([]rune(r.Name)) > 120 {
		return errors.New("Name must contain 1–120 characters.")
	}
	if len(r.Selectors) == 0 || len(r.Selectors) > len(alerting.ResourceKinds) {
		return errors.New("Select at least one resource type.")
	}
	seen := map[string]bool{}
	for _, sel := range r.Selectors {
		if !slices.Contains(alerting.ResourceKinds, sel.Kind) || seen[sel.Kind] || len(sel.IDs) > 200 {
			return errors.New("Resource selection is invalid.")
		}
		seen[sel.Kind] = true
		ids := map[string]bool{}
		for _, v := range sel.IDs {
			if v == "" || len(v) > 128 || ids[v] {
				return errors.New("Resource selection is invalid.")
			}
			ids[v] = true
		}
	}
	if len(r.RecipientIDs) == 0 || len(r.RecipientIDs) > 200 {
		return errors.New("Select at least one Telegram recipient.")
	}
	seen = map[string]bool{}
	for _, v := range r.RecipientIDs {
		if v == "" || len(v) > 128 || seen[v] {
			return errors.New("Recipient selection is invalid.")
		}
		seen[v] = true
	}
	if a := r.Condition.Availability; a != nil && a.Match == "at-least" {
		allSpecific, total := true, 0
		for _, sel := range r.Selectors {
			if len(sel.IDs) == 0 {
				allSpecific = false
			}
			total += len(sel.IDs)
		}
		if allSpecific && a.MinimumAffected > total {
			return errors.New("Resource count exceeds the selected resources.")
		}
	}
	return r.Condition.Validate()
}
func (s *Store) SaveAlertRule(ctx context.Context, r AlertRule, actor string, create bool) error {
	if err := ValidateAlertRule(r); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if !create {
		var found string
		err = tx.QueryRow(ctx, `SELECT id FROM alert_rules WHERE id=$1 FOR UPDATE`, r.ID).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
	}
	var count int
	err = tx.QueryRow(ctx, `SELECT count(*) FROM users u JOIN telegram_preferences p ON p.user_id=u.id WHERE u.id=ANY($1) AND u.enabled AND p.enabled AND p.chat_id IS NOT NULL AND EXISTS(SELECT 1 FROM telegram_integration WHERE enabled)`, r.RecipientIDs).Scan(&count)
	if err != nil {
		return err
	}
	if count != len(r.RecipientIDs) {
		return ErrConflict
	}
	for _, sel := range r.Selectors {
		for _, target := range sel.IDs {
			var exists bool
			if sel.Kind == "proxmox-connection" {
				err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM provider_connections WHERE id=$1 AND provider='proxmox')`, target).Scan(&exists)
			} else {
				err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM managed_resources WHERE id=$1 AND kind=$2 AND deleted_at IS NULL)`, target, sel.Kind).Scan(&exists)
			}
			if err != nil {
				return err
			}
			if !exists {
				return ErrConflict
			}
		}
	}
	selectors, _ := json.Marshal(r.Selectors)
	condition, _ := json.Marshal(r.Condition)
	if create {
		_, err = tx.Exec(ctx, `INSERT INTO alert_rules(id,name,enabled,notify_recovery,selectors,condition,created_by,updated_by) VALUES($1,$2,$3,$4,$5,$6,$7,$7)`, r.ID, strings.TrimSpace(r.Name), r.Enabled, r.NotifyRecovery, selectors, condition, actor)
	} else {
		// Changed scope/condition starts a fresh observation; changing a name or recipients does not reopen incidents.
		_, err = tx.Exec(ctx, `UPDATE alert_rule_states SET matching_since=NULL,active=false,sequence=sequence+1 WHERE rule_id=$1 AND EXISTS(SELECT 1 FROM alert_rules WHERE id=$1 AND (selectors<>$2::jsonb OR condition<>$3::jsonb));
`, r.ID, selectors, condition)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE alert_rules SET name=$2,enabled=$3,notify_recovery=$4,selectors=$5,condition=$6,updated_by=$7,updated_at=now() WHERE id=$1`, r.ID, strings.TrimSpace(r.Name), r.Enabled, r.NotifyRecovery, selectors, condition, actor)
		}
	}
	if err != nil {
		return err
	}
	// Cancel queued messages from the previous definition before changing recipients.
	if !create {
		if _, err = tx.Exec(ctx, `DELETE FROM telegram_outbox WHERE alert_rule_id=$1 AND status IN ('pending','sending')`, r.ID); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM alert_rule_recipients WHERE rule_id=$1`, r.ID); err != nil {
			return err
		}
	}
	for _, user := range r.RecipientIDs {
		if _, err = tx.Exec(ctx, `INSERT INTO alert_rule_recipients(rule_id,user_id) VALUES($1,$2)`, r.ID, user); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
func (s *Store) DeleteAlertRule(ctx context.Context, rule string) error {
	result, err := s.pool.Exec(ctx, `DELETE FROM alert_rules WHERE id=$1`, rule)
	if err == nil && result.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ReconcileAlertRules atomically advances incident state and queues notifications.
// Only the evaluator depends on the condition type. Row locks protect multiple workers.
func (s *Store) ReconcileAlertRules(ctx context.Context, evaluate func(AlertRule) (alerting.Observation, error)) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, alertRuleSelect+` WHERE r.enabled ORDER BY r.id FOR UPDATE OF r SKIP LOCKED`)
	if err != nil {
		return err
	}
	rules, err := pgx.CollectRows(rows, scanAlertRule)
	if err != nil {
		return err
	}
	var now time.Time
	if err = tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	for _, r := range rules {
		observation, err := evaluate(r)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO alert_rule_states(rule_id) VALUES($1) ON CONFLICT DO NOTHING`, r.ID); err != nil {
			return err
		}
		var since *time.Time
		var active bool
		var sequence int64
		if err = tx.QueryRow(ctx, `SELECT matching_since,active,sequence FROM alert_rule_states WHERE rule_id=$1 FOR UPDATE`, r.ID).Scan(&since, &active, &sequence); err != nil {
			return err
		}
		event := ""
		if !observation.Known {
			if !active {
				since = nil
			}
		} else if observation.Matched {
			if since == nil {
				since = &now
			}
			if !active && now.Sub(*since) >= time.Duration(r.Condition.ForSeconds)*time.Second {
				active = true
				sequence++
				event = "Alert"
			}
		} else {
			since = nil
			if active {
				active = false
				sequence++
				if r.NotifyRecovery {
					event = "Resolved"
				}
			}
		}
		if _, err = tx.Exec(ctx, `UPDATE alert_rule_states SET matching_since=$2,active=$3,sequence=$4 WHERE rule_id=$1`, r.ID, since, active, sequence); err != nil {
			return err
		}
		// For an ongoing incident, newly selected eligible recipients receive it once too.
		if event == "" && active && observation.Known && observation.Matched {
			event = "Alert"
		}
		if event != "" {
			body := fmt.Sprintf("KubePhos · %s\n%s\n%s\n%s", event, r.Name, observation.Summary, now.UTC().Format(time.RFC3339))
			if len(body) > 3500 {
				body = string([]rune(body)[:min(3000, len([]rune(body)))]) + "…"
			}
			_, err = tx.Exec(ctx, `INSERT INTO telegram_outbox(id,user_id,event,alert_rule_id,alert_sequence,alert_body)
 SELECT $1||'_'||p.user_id,p.user_id,'alert',$2,$3,$4 FROM alert_rule_recipients a JOIN users u ON u.id=a.user_id AND u.enabled JOIN telegram_preferences p ON p.user_id=u.id AND p.enabled AND p.chat_id IS NOT NULL
 WHERE a.rule_id=$2 AND EXISTS(SELECT 1 FROM telegram_integration WHERE enabled)
 ON CONFLICT(alert_rule_id,alert_sequence,user_id) DO NOTHING`, id.New("alert"), r.ID, sequence, body)
			if err != nil {
				return err
			}
		}
	}
	return tx.Commit(ctx)
}

// QueueAlertRuleTest uses the delivery queue without advancing incident state.
func (s *Store) QueueAlertRuleTest(ctx context.Context, rule string) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var name string
	err = tx.QueryRow(ctx, `SELECT name FROM alert_rules WHERE id=$1 FOR UPDATE`, rule).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	var recent bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM telegram_outbox WHERE alert_rule_id=$1 AND event='test' AND created_at>now()-interval '30 seconds')`, rule).Scan(&recent); err != nil {
		return 0, err
	}
	if recent {
		return 0, ErrConflict
	}
	result, err := tx.Exec(ctx, `INSERT INTO telegram_outbox(id,user_id,event,alert_rule_id,alert_body)
 SELECT $1||'_'||p.user_id,p.user_id,'test',$2,$3
 FROM alert_rule_recipients a JOIN users u ON u.id=a.user_id AND u.enabled
 JOIN telegram_preferences p ON p.user_id=u.id AND p.enabled AND p.chat_id IS NOT NULL
 WHERE a.rule_id=$2 AND EXISTS(SELECT 1 FROM telegram_integration WHERE enabled)`, id.New("alerttest"), rule, fmt.Sprintf("KubePhos · Test\n%s\nThis is a test notification.", name))
	if err != nil {
		return 0, err
	}
	if result.RowsAffected() == 0 {
		return 0, ErrConflict
	}
	return result.RowsAffected(), tx.Commit(ctx)
}
