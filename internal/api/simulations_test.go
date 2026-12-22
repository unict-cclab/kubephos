package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/simulator"
)

func simulationCall(handler http.HandlerFunc, role, id, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/api/v1/administration/simulations", strings.NewReader(body))
	r.SetPathValue("id", id)
	r = r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: "admin", Role: role}))
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func TestTheSimulatorIsForAdministratorsOnly(t *testing.T) {
	s := &Server{}
	for _, handler := range []http.HandlerFunc{s.simulatorStatus, s.listSimulations, s.getSimulation, s.startSimulation, s.stopSimulation, s.deleteSimulation} {
		if w := simulationCall(handler, "user", "sim_1", `{}`); w.Code != 403 {
			t.Fatalf("a user got %d", w.Code)
		}
	}
	if !adminReadPath("/api/v1/administration/simulator") || !adminReadPath("/api/v1/administration/simulations/sim_1") || userMutationAllowed("/api/v1/administration/simulations") {
		t.Fatal("the middleware lets users through")
	}
}

func TestASimulationTriesCatalogAutoscalersOneAtATime(t *testing.T) {
	s, pool := transferServer(t, "")
	socket := filepath.Join(t.TempDir(), "k.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	requests, release := make(chan simulator.Request, 1), make(chan string)
	service := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/reference" {
			_, _ = w.Write([]byte(`{"description":"real runs"}`))
			return
		}
		var request simulator.Request
		_ = json.NewDecoder(r.Body).Decode(&request)
		_, _ = w.Write([]byte(`{"done":1,"total":2}` + "\n"))
		w.(http.Flusher).Flush()
		requests <- request
		select {
		case answer := <-release:
			_, _ = w.Write([]byte(answer))
		case <-r.Context().Done():
		}
	}))
	service.Listener.Close()
	service.Listener = listener
	service.Start()
	t.Cleanup(service.Close)
	s.simulator = simulator.New(socket)

	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,username,role) VALUES('admin','admin','admin');
 INSERT INTO strategy_catalog(id,workspace_id,name,kind,plugin_id,source_image,default_configuration) VALUES
 ('hpa','ws_default','hpa-50','autoscaler','io.kubephos.autoscaler.kubernetes.hpa','','{"cpuUtilization":50,"minReplicas":2,"maxReplicas":20}'),
 ('image','ws_default','packed','autoscaler','io.kubephos.autoscaler.kubernetes.cpa','ghcr.io/x/y:1','{}'),
 ('sched','ws_default','packer','scheduler','x','ghcr.io/x/y:1','{}')`); err != nil {
		t.Fatal(err)
	}
	var state struct {
		Available   bool              `json:"available"`
		Autoscalers []simulatorOption `json:"autoscalers"`
	}
	if w := simulationCall(s.simulatorStatus, "admin", "", ""); json.Unmarshal(w.Body.Bytes(), &state) != nil || !state.Available || len(state.Autoscalers) != 2 {
		t.Fatalf("status %s", w.Body)
	}
	body := func(ids string) string {
		return `{"load":"wave","hours":2,"trials":4,"appChanges":false,"sharedNodes":true,"otherApps":false,"hpa":{"cpuUtilization":70,"minReplicas":1,"maxReplicas":10},"autoscalerIds":` + ids + `}`
	}
	for _, refused := range []string{body(`[]`), body(`["image"]`), body(`["sched"]`), body(`["hpa","hpa"]`), body(`["missing"]`), strings.Replace(body(`["hpa"]`), "wave", "storm", 1), strings.Replace(body(`["hpa"]`), `"trials":4`, `"trials":400`, 1)} {
		if w := simulationCall(s.startSimulation, "admin", "", refused); w.Code != 422 {
			t.Fatalf("%s: %d %s", refused, w.Code, w.Body)
		}
	}

	start := func() string {
		t.Helper()
		w := simulationCall(s.startSimulation, "admin", "", body(`["hpa"]`))
		var started struct{ ID string }
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &started) != nil {
			t.Fatalf("start: %d %s", w.Code, w.Body)
		}
		return started.ID
	}
	ended := func(id string) domain.Simulation {
		t.Helper()
		for range 200 {
			if simulation, err := s.store.GetSimulation(ctx, id); err != nil {
				t.Fatal(err)
			} else if simulation.Status != "running" {
				return simulation
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatal("the simulation did not end")
		return domain.Simulation{}
	}

	id := start()
	request := <-requests
	if len(request.Autoscalers) != 2 || request.Autoscalers[0].Name != comparisonName || *request.Autoscalers[1].HPA != (simulator.HPA{CPUUtilization: 50, MinReplicas: 2, MaxReplicas: 20}) || !request.SharedNodes {
		t.Fatalf("request %+v", request)
	}
	if w := simulationCall(s.startSimulation, "admin", "", body(`["hpa"]`)); w.Code != 409 {
		t.Fatalf("two simulations ran together: %d", w.Code)
	}
	if w := simulationCall(s.deleteSimulation, "admin", id, ""); w.Code != 409 {
		t.Fatalf("a running simulation was deleted: %d", w.Code)
	}
	release <- `{"result":{"load":[1],"autoscalers":[{"name":"a"},{"name":"b"}]}}`
	if done := ended(id); done.Status != "succeeded" || done.Percent != 50 || !strings.Contains(string(done.Result), `"load": [1]`) || done.RequestedBy != "admin" {
		t.Fatalf("%+v", done)
	}

	id = start()
	<-requests
	release <- `{"error":"hpa-50 stopped with an error"}`
	if done := ended(id); done.Status != "failed" || done.Error != "hpa-50 stopped with an error" {
		t.Fatalf("%+v", done)
	}

	id = start()
	<-requests
	if w := simulationCall(s.stopSimulation, "admin", id, ""); w.Code != 204 {
		t.Fatalf("stop: %d", w.Code)
	}
	if done := ended(id); done.Status != "stopped" || done.Error != "" {
		t.Fatalf("%+v", done)
	}
	if w := simulationCall(s.deleteSimulation, "admin", id, ""); w.Code != 204 {
		t.Fatalf("delete: %d", w.Code)
	}

	// A restart leaves no simulation running.
	if err := s.store.StartSimulation(ctx, "sim_lost", "admin", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.store.FailInterruptedSimulations(ctx); err != nil {
		t.Fatal(err)
	}
	items, err := s.store.ListSimulations(ctx, 10)
	if err != nil || len(items) != 3 || items[0].ID != "sim_lost" || items[0].Status != "failed" || items[1].Result != nil {
		t.Fatalf("%+v %v", items, err)
	}
}
