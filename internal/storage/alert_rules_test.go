package storage

import (
	"context"
	"errors"
	"kubephos.dev/kubephos/internal/alerting"
	"kubephos.dev/kubephos/internal/testutil"
	"strings"
	"sync"
	"testing"
)

func alertStore(t *testing.T) (*Store, AlertRule) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, testutil.Database(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	_, err = s.pool.Exec(ctx, `INSERT INTO users(id,username,role) VALUES('admin','admin','admin'),('alice','alice','user'),('bob','bob','user');
 INSERT INTO telegram_integration(id,bot_id,username,token_nonce,token_ciphertext) VALUES(1,77,'FakeBot','n','c');
 INSERT INTO telegram_preferences(user_id,chat_id) VALUES('alice',101);
 INSERT INTO provider_connections(id,name,provider,plugin_id,configuration) VALUES('conn','Proxmox','proxmox','test','{}')`)
	if err != nil {
		t.Fatal(err)
	}
	rule := AlertRule{ID: "rule", Name: "Availability", Enabled: true, NotifyRecovery: true, Selectors: []alerting.Selector{{Kind: "proxmox-connection", IDs: []string{}}}, RecipientIDs: []string{"alice"}, Condition: alerting.Condition{Type: "availability", ForSeconds: 60, Availability: &alerting.Availability{States: []string{"unreachable"}, Match: "any", MinimumAffected: 1}}}
	return s, rule
}
func TestAlertsPersistDeduplicateRecoverAndRespectTelegram(t *testing.T) {
	s, r := alertStore(t)
	ctx := context.Background()
	if err := s.SaveAlertRule(ctx, r, "admin", true); err != nil {
		t.Fatal(err)
	}
	matched := func(AlertRule) (alerting.Observation, error) {
		return alerting.Observation{Known: true, Matched: true, Summary: "Proxmox: Not reachable"}, nil
	}
	run := func(fn func(AlertRule) (alerting.Observation, error)) {
		t.Helper()
		if err := s.ReconcileAlertRules(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM telegram_outbox WHERE event='alert'`).Scan(&n); err != nil || n != want {
			t.Fatalf("outbox=%d expected=%d error=%v", n, want, err)
		}
	}
	run(matched)
	count(0)
	if _, err := s.pool.Exec(ctx, `UPDATE alert_rule_states SET matching_since=now()-interval '61 seconds'`); err != nil {
		t.Fatal(err)
	}
	run(matched)
	run(matched)
	count(1)
	d, err := s.ClaimTelegramDelivery(ctx, "worker", 77)
	if err != nil || d.Event != "alert" || !strings.Contains(d.AlertBody, "Proxmox") {
		t.Fatal(d, err)
	}
	if err = s.FinishTelegramDelivery(ctx, d, "", 0, false); err != nil {
		t.Fatal(err)
	}
	// Unknown observations do not produce a false recovery, even after a worker restart.
	run(func(AlertRule) (alerting.Observation, error) { return alerting.Observation{}, nil })
	count(1)
	run(func(AlertRule) (alerting.Observation, error) {
		return alerting.Observation{Known: true, Summary: "Resources recovered"}, nil
	})
	count(2)
	d, err = s.ClaimTelegramDelivery(ctx, "worker", 77)
	if err != nil || !strings.Contains(d.AlertBody, "Resolved") {
		t.Fatal(d, err)
	}
	if err = s.FinishTelegramDelivery(ctx, d, "", 0, false); err != nil {
		t.Fatal(err)
	}
	// A changed definition uses a new sequence, not a reused notification key.
	r.Condition.ForSeconds = 0
	if err = s.SaveAlertRule(ctx, r, "admin", false); err != nil {
		t.Fatal(err)
	}
	run(matched)
	count(3)
	// Eligibility is checked again when claiming, not just when creating the rule.
	if err = s.UpdateTelegramPreferences(ctx, "alice", false, true, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimTelegramDelivery(ctx, "worker", 77); !errors.Is(err, ErrNotFound) {
		t.Fatal("disabled recipient received alert", err)
	}
	options, err := s.AlertRecipients(ctx)
	if err != nil || len(options) != 0 {
		t.Fatal(options, err)
	}
	r.RecipientIDs = []string{"bob"}
	if err = s.SaveAlertRule(ctx, r, "admin", false); !errors.Is(err, ErrConflict) {
		t.Fatal("unlinked recipient accepted", err)
	}
	if err = s.DeleteAlertRule(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	count(0)
}
func TestConcurrentAlertEvaluatorsQueueOneIncident(t *testing.T) {
	s, r := alertStore(t)
	ctx := context.Background()
	r.Condition.ForSeconds = 0
	if err := s.SaveAlertRule(ctx, r, "admin", true); err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			errs <- s.ReconcileAlertRules(ctx, func(AlertRule) (alerting.Observation, error) {
				return alerting.Observation{Known: true, Matched: true}, nil
			})
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM telegram_outbox`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	rules, err := s.ListAlertRules(ctx)
	if err != nil || len(rules) != 1 || !rules[0].Active || rules[0].CreatedBy != "admin" {
		t.Fatal(rules, err)
	}
}
func TestAlertScopeAndRecipientValidation(t *testing.T) {
	s, r := alertStore(t)
	ctx := context.Background()
	r.Selectors[0].IDs = []string{"missing"}
	if err := s.SaveAlertRule(ctx, r, "admin", true); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	r.Selectors[0].IDs = []string{"conn"}
	r.Condition.Availability.Match = "at-least"
	r.Condition.Availability.MinimumAffected = 2
	if ValidateAlertRule(r) == nil {
		t.Fatal("impossible fixed threshold accepted")
	}
	r.Condition.Availability.MinimumAffected = 1
	r.RecipientIDs = []string{"alice", "alice"}
	if ValidateAlertRule(r) == nil {
		t.Fatal("duplicate recipient accepted")
	}
}

func TestAlertRuleTestIsRateLimitedAndDoesNotChangeIncident(t *testing.T) {
	s, r := alertStore(t)
	ctx := context.Background()
	r.Enabled = false // A disabled rule can be tested before it is activated.
	if err := s.SaveAlertRule(ctx, r, "admin", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueAlertRuleTest(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	n, err := s.QueueAlertRuleTest(ctx, r.ID)
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err = s.QueueAlertRuleTest(ctx, r.ID); !errors.Is(err, ErrConflict) {
		t.Fatal("test not rate limited", err)
	}
	var states int
	if err = s.pool.QueryRow(ctx, `SELECT count(*) FROM alert_rule_states`).Scan(&states); err != nil || states != 0 {
		t.Fatal("test changed incident state", states, err)
	}
	d, err := s.ClaimTelegramDelivery(ctx, "worker", 77)
	if err != nil || d.Event != "test" || !strings.Contains(d.AlertBody, r.Name) || !strings.Contains(d.AlertBody, "Test") {
		t.Fatal(d, err)
	}
	if err = s.FinishTelegramDelivery(ctx, d, "", 0, false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.pool.Exec(ctx, `UPDATE telegram_outbox SET created_at=now()-interval '31 seconds'`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.QueueAlertRuleTest(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.UpdateTelegramPreferences(ctx, "alice", false, true, true); err != nil {
		t.Fatal(err)
	}
	if _, err = s.ClaimTelegramDelivery(ctx, "worker", 77); !errors.Is(err, ErrNotFound) {
		t.Fatal("disabled recipient received test", err)
	}
	if err = s.DeleteAlertRule(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if err = s.pool.QueryRow(ctx, `SELECT count(*) FROM telegram_outbox`).Scan(&states); err != nil || states != 0 {
		t.Fatal("test queue not deleted with rule", states, err)
	}
}
