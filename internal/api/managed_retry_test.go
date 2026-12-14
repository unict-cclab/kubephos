package api

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

func TestOnlyAServiceWhoseSetupFailedIsRetried(t *testing.T) {
	s, pool := transferServer(t, "")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO pipelines(id,workspace_id,name,definition,resolution,validation,pipeline_hash) VALUES('p','ws_default','service','{"stages":[]}','{}','{}',repeat('a',64));
 INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version) VALUES('done','p','ws_default','done','succeeded',repeat('a',64),'',''),('broken','p','ws_default','broken','failed',repeat('a',64),'','');
 INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES
 ('svc_ready','ws_default','angelo-ai','ai-server','proxmox','test','1','{}','p','done'),
 ('svc_failed','ws_default','angelo-ai-2','ai-server','proxmox','test','1','{"templateId":"tpl_missing"}','p','broken'),
 ('cluster','ws_default','k3s','kubernetes-cluster','proxmox','test','1','{}','p','broken');`); err != nil {
		t.Fatal(err)
	}
	retry := func(id string) (int, string) {
		r := httptest.NewRequest("POST", "/api/v1/infrastructure-services/"+id+"/retry", strings.NewReader("{}"))
		r.SetPathValue("id", id)
		r = r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: "admin", Role: "admin"}))
		w := httptest.NewRecorder()
		s.retryInfrastructureService(w, r)
		return w.Code, w.Body.String()
	}
	for _, refused := range []struct {
		id, code string
		status   int
	}{
		{"svc_ready", "retry_unavailable", 409},
		{"cluster", "not_found", 404},
		{"svc_missing", "not_found", 404},
		// A retry recreates the machine from its template, so the template must still exist.
		{"svc_failed", "invalid_dependency", 422},
	} {
		if status, body := retry(refused.id); status != refused.status || !strings.Contains(body, refused.code) {
			t.Fatalf("%s: %d %s", refused.id, status, body)
		}
	}
}

func TestARetryProvisionsWithoutTheCleanupOfTheAttemptBefore(t *testing.T) {
	got := serviceProvisioningStages(domain.PipelineDefinition{Stages: []domain.PipelineStage{
		{ID: "cleanup-service"},
		{ID: "cleanup-machine", DependsOn: []string{"cleanup-service"}},
		{ID: "machine", DependsOn: []string{"cleanup-machine"}},
		{ID: "service", DependsOn: []string{"machine"}},
	}})
	want := []domain.PipelineStage{{ID: "machine", DependsOn: []string{}}, {ID: "service", DependsOn: []string{"machine"}}}
	if !reflect.DeepEqual(got.Stages, want) {
		t.Fatalf("stages = %#v", got.Stages)
	}
}
