package storage

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestOverviewCountsVisibleExperimentsWithoutLoadingTrialHistory(t *testing.T) {
	ctx, store, exec, _ := reuseFixture(t)
	exec(`INSERT INTO users(id,username,role) VALUES('alice','alice','user'),('bob','bob','user');
 INSERT INTO experiments(id,workspace_id,owner_user_id,name,status,result_type,result_version,updated_at) VALUES
 ('alice-active','ws_default','alice','Manual run','initialized','','',now()),
 ('alice-done','ws_default','alice','Completed','succeeded','','',now()-interval '10 days'),
 ('bob-private','ws_default','bob','Private','succeeded','','',now()),
 ('bob-shared','ws_default','bob','Shared','succeeded','','',now());
 INSERT INTO experiment_shares(experiment_id,user_id) VALUES('bob-shared','alice');
 INSERT INTO experiment_configurations(id,workspace_id,cluster_resource_id,owner_user_id,name,application_ref,application_digest,definition,validation) VALUES
 ('alice-config','ws_default','cluster','alice','My configuration','app','digest','{"privateHugeDescription":"not-in-summary"}','{"valid":true}'),
 ('bob-config','ws_default','cluster','bob','Private configuration','app','digest','{}','{"valid":true}'),
 ('shared-config','ws_default','cluster','bob','Shared configuration','app','digest','{}','{"valid":true}');
 INSERT INTO configuration_shares(configuration_id,user_id) VALUES('shared-config','alice');`)
	alice, err := store.GetOverview(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if alice.ActiveExperiments != 1 || alice.CompletedExperiments != 2 || len(alice.RecentExperiments) != 2 {
		t.Fatal(alice)
	}
	for _, item := range alice.RecentExperiments {
		if item.OwnerUserID != "alice" {
			t.Fatal("activity exposed another owner's work", item)
		}
	}
	if alice.ConfigurationCount != 2 || len(alice.RecentConfigurations) != 1 || alice.RecentConfigurations[0].ID != "alice-config" {
		t.Fatal(alice)
	}
	payload, _ := json.Marshal(alice)
	if strings.Contains(string(payload), "not-in-summary") {
		t.Fatal("full configuration leaked into overview")
	}
	// The feed uses update time, including old experiments that just completed.
	exec(`UPDATE experiments SET updated_at=now()+interval '1 minute' WHERE id='alice-done'`)
	alice, err = store.GetOverview(ctx, "alice")
	if err != nil || alice.RecentExperiments[0].ID != "alice-done" {
		t.Fatal(alice, err)
	}
	// More than the history API's page size: counters must remain exact.
	for i := range 205 {
		exec(`INSERT INTO experiments(id,workspace_id,owner_user_id,name,status,result_type,result_version) VALUES($1,'ws_default','bob',$1,'succeeded','','')`, fmt.Sprintf("extra-%03d", i))
	}
	admin, err := store.GetOverview(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if admin.ActiveExperiments != 1 || admin.CompletedExperiments != 208 || len(admin.RecentExperiments) != 6 || admin.ConfigurationCount != 3 {
		t.Fatal(admin)
	}
	empty, err := store.GetOverview(ctx, "missing-user")
	if err != nil || empty.ActiveExperiments != 0 || empty.CompletedExperiments != 0 || len(empty.RecentExperiments) != 0 {
		t.Fatal(empty, err)
	}
}
