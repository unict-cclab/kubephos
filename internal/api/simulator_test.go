package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/simulator"
)

func TestTheSimulatorIsForAdministratorsOnly(t *testing.T) {
	handler := simulatorHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/simulations/sim_1" {
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	for role, code := range map[string]int{"user": 403, "admin": 200} {
		r := httptest.NewRequest("GET", simulatorPath+"simulations/sim_1", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: "x", Role: role})))
		if w.Code != code {
			t.Fatalf("%s got %d", role, w.Code)
		}
	}
	if !adminReadPath(simulatorPath+"simulations") || userMutationAllowed(simulatorPath+"calibrations") {
		t.Fatal("the middleware lets users through")
	}
	for path, action := range map[string]string{"calibrations": "simulator.calibrate", "simulations": "simulation.start", "simulations/sim_1/stop": "simulation.stop"} {
		if got, _, _, ok := auditTarget(httptest.NewRequest("POST", simulatorPath+path, nil)); !ok || got != action {
			t.Fatalf("%s is audited as %q", path, got)
		}
	}
}

func TestTheSimulatorGetsReadyAutoscalersWithTheirSettings(t *testing.T) {
	s, pool := transferServer(t, "")
	if _, err := pool.Exec(context.Background(), `INSERT INTO strategy_catalog(id,workspace_id,name,kind,plugin_id,source_image,default_configuration) VALUES
 ('hpa','ws_default','hpa-50','autoscaler','io.kubephos.autoscaler.kubernetes.hpa','','{"cpuUtilization":50,"minReplicas":2,"maxReplicas":20}'),
 ('image','ws_default','packed','autoscaler','io.kubephos.autoscaler.kubernetes.cpa','ghcr.io/x/y:1','{}'),
 ('sched','ws_default','packer','scheduler','x','ghcr.io/x/y:1','{}')`); err != nil {
		t.Fatal(err)
	}
	host := simulatorHost{s}
	options, err := host.Autoscalers(context.Background())
	if err != nil || len(options) != 2 {
		t.Fatalf("%+v %v", options, err)
	}
	for _, option := range options {
		if (option.Unavailable == "") != (option.ID == "hpa") {
			t.Fatalf("%+v", option)
		}
	}
	autoscaler, _, err := host.Prepare(context.Background(), "hpa")
	if err != nil || *autoscaler.HPA != (simulator.HPA{CPUUtilization: 50, MinReplicas: 2, MaxReplicas: 20}) {
		t.Fatalf("%+v %v", autoscaler, err)
	}
}

func TestTheSimulatorKnowsTheSizeOfSingleClusters(t *testing.T) {
	hardware, ok := simulatorHardware(domain.ManagedResource{Spec: json.RawMessage(`{"applicationPools":[{"count":2,"capacity":{"cores":6,"memoryMiB":12288}},{"count":1,"capacity":{"cores":4,"memoryMiB":8192}}]}`)})
	if !ok || hardware != (simulator.Hardware{Nodes: 3, Cores: 16, MemoryGiB: 32}) {
		t.Fatalf("%+v", hardware)
	}
	if _, ok := simulatorHardware(domain.ManagedResource{Spec: json.RawMessage(`{}`)}); ok {
		t.Fatal("a cluster without nodes was accepted")
	}
}

func TestACalibrationRunKeepsHowTheApplicationIsLoaded(t *testing.T) {
	run := simulator.CalibrationRun{HPA: simulator.HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 10}, Phases: []simulator.Phase{{From: 50, To: 50, Minutes: 4}, {From: 50, To: 400, Minutes: 8}}}
	before := []experimentConfigurationComponentInput{
		{ID: "load", Capability: "load.session.control", Configuration: json.RawMessage(`{"replicas":2,"scenario":"shop","steps":[{"type":"constant","rps":100,"durationSeconds":60}],"geographicSteps":[1]}`)},
		{ID: "cb", Capability: "autoscaler.kubernetes.install", PluginID: "another"},
		{ID: "metrics", Capability: "metrics.timeseries.collect"},
	}
	components, err := calibrationComponents(before, run)
	if err != nil || len(components) != 3 || components[0].PluginID != hpaPluginID || components[2].ID != "metrics" {
		t.Fatalf("%+v %v", components, err)
	}
	load := string(components[1].Configuration)
	for _, want := range []string{`"scenario":"shop"`, `"replicas":8`, `"durationSeconds":240,"rps":50`, `"endRps":400,"startRps":50`} {
		if !strings.Contains(load, want) {
			t.Fatalf("%s is not in %s", want, load)
		}
	}
	if strings.Contains(load, "geographicSteps") {
		t.Fatal(load)
	}
	if _, err := calibrationComponents(before[1:], run); err == nil {
		t.Fatal("a configuration without load was accepted")
	}
}
