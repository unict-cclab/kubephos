package engine

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5/pgxpool"
	"kubephos.dev/kubephos/internal/alerting"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/storage"
	"kubephos.dev/kubephos/internal/testutil"
	"testing"
	"time"
)

func TestAvailabilityAlertsSelectResourcesAndIncludeFutureTargets(t *testing.T) {
	ctx := context.Background()
	database := testutil.Database(t)
	store, err := storage.Open(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	pool, err := pgxpool.New(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `INSERT INTO users(id,username,role) VALUES('admin','admin','admin'),('alice','alice','user'); INSERT INTO telegram_integration(id,bot_id,username,token_nonce,token_ciphertext) VALUES(1,77,'FakeBot','n','c'); INSERT INTO telegram_preferences(user_id,chat_id) VALUES('alice',101)`)
	if err != nil {
		t.Fatal(err)
	}
	set := func(id, status string) {
		t.Helper()
		raw, _ := json.Marshal(domain.Connectivity{Status: status, CheckedAt: time.Now().UTC()})
		_, err := pool.Exec(ctx, `INSERT INTO provider_connections(id,name,provider,plugin_id,configuration,connectivity) VALUES($1,$1,'proxmox','test','{}',$2) ON CONFLICT(id) DO UPDATE SET connectivity=$2`, id, raw)
		if err != nil {
			t.Fatal(err)
		}
	}
	set("a", "reachable")
	set("b", "unreachable")
	r := storage.AlertRule{ID: "rule", Name: "Network", Enabled: true, NotifyRecovery: true, Selectors: []alerting.Selector{{Kind: "proxmox-connection", IDs: []string{"a"}}}, RecipientIDs: []string{"alice"}, Condition: alerting.Condition{Type: "availability", Availability: &alerting.Availability{States: []string{"unreachable"}, Match: "any", MinimumAffected: 1}}}
	if err = store.SaveAlertRule(ctx, r, "admin", true); err != nil {
		t.Fatal(err)
	}
	w := &Worker{store: store}
	check := func(expected int) {
		t.Helper()
		if err := w.evaluateAlerts(ctx); err != nil {
			t.Fatal(err)
		}
		var n int
		err := pool.QueryRow(ctx, `SELECT count(*) FROM telegram_outbox`).Scan(&n)
		if err != nil || n != expected {
			t.Fatalf("notifications=%d expected=%d: %v", n, expected, err)
		}
	}
	check(0)
	set("a", "unreachable")
	check(1)
	set("a", "reachable")
	check(2)
	r.Selectors[0].IDs = []string{}
	r.Condition.Availability.Match = "at-least"
	r.Condition.Availability.MinimumAffected = 2
	if err = store.SaveAlertRule(ctx, r, "admin", false); err != nil {
		t.Fatal(err)
	}
	// Editing cancels unsent notifications from the previous definition.
	check(0)
	set("c", "unreachable")
	check(1)
	set("b", "unknown")
	check(1) // unknown does not falsely resolve the incident
	set("b", "reachable")
	check(2)
}
