package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

func TestOnlyAReadyHarborOrNFSServerMovesToAValidProxmoxServer(t *testing.T) {
	s, pool := transferServer(t, "")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO pipelines(id,workspace_id,name,definition,resolution,validation,pipeline_hash) VALUES('p','ws_default','service','{"stages":[{"id":"machine","pluginId":"topology","title":"Provision dedicated machine","spec":{"node":"pve"}}]}','{}','{}',repeat('a',64));
 INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version) VALUES('done','p','ws_default','done','succeeded',repeat('a',64),'',''),('busy','p','ws_default','busy','running',repeat('a',64),'','');
 INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES
 ('svc_harbor','ws_default','registry','harbor','proxmox','test','1','{"node":"pve"}','p','done'),
 ('svc_nfs','ws_default','shared','nfs','proxmox','test','1','{"node":"pve"}','p','busy'),
 ('svc_ai','ws_default','angelo-ai','ai-server','proxmox','test','1','{"node":"pve"}','p','done');`); err != nil {
		t.Fatal(err)
	}
	move := func(id, body string) (int, string) {
		r := httptest.NewRequest("POST", "/api/v1/infrastructure-services/"+id+"/move", strings.NewReader(body))
		r.SetPathValue("id", id)
		r = r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: "admin", Role: "admin"}))
		w := httptest.NewRecorder()
		s.moveInfrastructureService(w, r)
		return w.Code, w.Body.String()
	}
	for _, refused := range []struct {
		id, body, code string
		status         int
	}{
		{"svc_ai", `{"node":"pve-2"}`, "move_unavailable", 422},
		{"svc_nfs", `{"node":"pve-2"}`, "service_not_ready", 409},
		{"svc_harbor", `{"node":"pve 2; rm"}`, "invalid_node", 422},
		{"svc_missing", `{"node":"pve-2"}`, "not_found", 404},
		// A move starts from the verified VM, never from what the form or the spec claims.
		{"svc_harbor", `{"node":"pve-2"}`, "topology_unavailable", 409},
	} {
		if status, body := move(refused.id, refused.body); status != refused.status || !strings.Contains(body, refused.code) {
			t.Fatalf("%s %s: %d %s", refused.id, refused.body, status, body)
		}
	}
}
