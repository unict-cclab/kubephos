package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVMBenchmarkPermissionsAndResourceValidation(t *testing.T) {
	if userMutationAllowed("/api/v1/infrastructure-services/vm/benchmarks") {
		t.Fatal("members may start a VM benchmark")
	}
	s, pool := transferServer(t, "")
	_, err := pool.Exec(context.Background(), `INSERT INTO operations(id,workspace_id,plugin_id,title,status,spec,plan,validation,plan_hash) VALUES('vm_op','ws_default','test','VM','succeeded','{}','{}','{}',repeat('a',64));INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,operation_id) VALUES('vm','ws_default','VM','vm','proxmox','test','1','{}','vm_op'),('harbor','ws_default','Harbor','harbor','proxmox','test','1','{}','vm_op');`)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"absent", "harbor"} {
		r := httptest.NewRequest("GET", "/api/v1/infrastructure-services/"+id+"/benchmarks", nil)
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		s.listVMBenchmarks(w, r)
		if w.Code != 404 {
			t.Fatalf("wrong VM accepted: %d %s", w.Code, w.Body)
		}
	}
	r := httptest.NewRequest("GET", "/api/v1/infrastructure-services/vm/benchmarks", nil)
	r.SetPathValue("id", "vm")
	w := httptest.NewRecorder()
	s.listVMBenchmarks(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"benchmarks":[]`) {
		t.Fatalf("empty VM history: %d %s", w.Code, w.Body)
	}
	r = httptest.NewRequest("POST", "/api/v1/infrastructure-services/vm/benchmarks", strings.NewReader("{}"))
	r.SetPathValue("id", "vm")
	w = httptest.NewRecorder()
	s.startVMBenchmark(w, r)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "Verified SSH access") {
		t.Fatalf("VM with no verified target accepted: %d %s", w.Code, w.Body)
	}
	if _, err := pool.Exec(context.Background(), `UPDATE operations SET status='running' WHERE id='vm_op'`); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	s.startVMBenchmark(w, r)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "ready VM") {
		t.Fatalf("unready VM accepted: %d %s", w.Code, w.Body)
	}
}
