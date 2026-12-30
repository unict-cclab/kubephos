package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"kubephos.dev/kubephos/internal/catalog"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/placement"
	"kubephos.dev/kubephos/internal/plugins"
	hpa "kubephos.dev/kubephos/plugins/autoscalers/hpa/runtime"
	loadsession "kubephos.dev/kubephos/plugins/load-session/runtime"
	metricscollector "kubephos.dev/kubephos/plugins/metrics-collector/runtime"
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
	if got, _, _, ok := auditTarget(httptest.NewRequest("PATCH", simulatorPath+"simulations/sim_1", nil)); !ok || got != "simulation.edit" {
		t.Fatalf("an edit is audited as %q", got)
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

func TestACalibrationRunHasItsOwnComponents(t *testing.T) {
	run := simulator.CalibrationRuns{HPA: simulator.HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 15}, Phases: []simulator.Phase{{From: 50, To: 50, Minutes: 4}, {From: 50, To: 400, Minutes: 8}}}
	var descriptor catalog.Descriptor
	descriptor.Spec.Interface.LoadScenarios = []catalog.LoadScenario{{ID: "browse"}, {ID: "shop"}}
	for name, test := range map[string]struct {
		before   []experimentConfigurationComponentInput
		scenario string
	}{
		"never configured": {nil, `"scenarioId":"browse"`},
		"configured": {[]experimentConfigurationComponentInput{
			{ID: "load", Capability: "load.session.control", Configuration: json.RawMessage(`{"replicas":2,"scenarioId":"shop","taskWeights":{"buy":3},"geographicSteps":[1]}`)},
			{ID: "cb", Capability: "autoscaler.kubernetes.install", PluginID: "another"},
		}, `"taskWeights":{"buy":3}`},
	} {
		components, err := calibrationComponents(test.before, descriptor, run)
		if err != nil || len(components) != 3 || components[0].PluginID != hpaPluginID || components[1].PluginID != loadPluginID || components[2].PluginID != metricsPluginID {
			t.Fatalf("%s: %+v %v", name, components, err)
		}
		load := string(components[1].Configuration)
		for _, want := range []string{test.scenario, `"replicas":3`, `"durationSeconds":240,"rps":50`, `"endRps":400,"startRps":50`} {
			if !strings.Contains(load, want) {
				t.Fatalf("%s: %s is not in %s", name, want, load)
			}
		}
		if strings.Contains(load, "geographicSteps") || !strings.Contains(string(components[0].Configuration), `"maxReplicas":15`) {
			t.Fatalf("%s: %+v", name, components)
		}
	}
	if _, err := calibrationComponents(nil, catalog.Descriptor{}, run); err == nil {
		t.Fatal("an application without load was accepted")
	}
}

func TestThePluginsAcceptTheComponentsOfACalibration(t *testing.T) {
	var descriptor catalog.Descriptor
	descriptor.Spec.Interface.LoadScenarios = []catalog.LoadScenario{{ID: "browse"}}
	components, err := calibrationComponents(nil, descriptor, simulator.CalibrationRuns{HPA: simulator.HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 15}, Phases: []simulator.Phase{{From: 1, To: 9, Minutes: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	schemas := map[string]json.RawMessage{hpaPluginID: hpa.Plugin{}.Manifest().Schema, loadPluginID: loadsession.Plugin{}.Manifest().Schema, metricsPluginID: metricscollector.Plugin{}.Manifest().Schema}
	for _, component := range components {
		var schema struct{ Properties map[string]any }
		var configuration map[string]any
		if json.Unmarshal(schemas[component.PluginID], &schema) != nil || json.Unmarshal(component.Configuration, &configuration) != nil {
			t.Fatalf("%+v", component)
		}
		for name := range configuration {
			if _, ok := schema.Properties[name]; !ok {
				t.Errorf("%s does not know %s", component.PluginID, name)
			}
		}
	}
}

func TestACalibrationDeploysTheApplicationAsItWasLastConfigured(t *testing.T) {
	configured := func(cluster, application string, day int, definition string) domain.ExperimentConfiguration {
		name := strings.TrimSuffix(definition[strings.LastIndex(definition, ":\"")+2:], "\"}]}")
		return domain.ExperimentConfiguration{Name: name, WorkspaceID: "w", ClusterResourceID: cluster, ApplicationRef: application, Definition: json.RawMessage(definition), UpdatedAt: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC)}
	}
	pilot := func(name string) string {
		return `{"twoPhaseStart":true,"restSecondsBetweenTrials":60,"applicationPlacement":{"nodeSelector":{"disk":"fast"}},"components":[{"id":"` + name + `"}]}`
	}
	configurations := []domain.ExperimentConfiguration{
		configured("lab", "shop", 1, pilot("old")), configured("lab", "shop", 2, pilot("here")), configured("edge", "shop", 9, pilot("newer elsewhere")),
		configured("lab", "other", 9, pilot("another application")), configured("lab", "shop", 9, `{"destinationMode":"external"}`)}
	for cluster, want := range map[string]string{"lab": "here", "new": "newer elsewhere"} {
		name, definition := latestDefinition(configurations, domain.ManagedResource{ID: cluster, WorkspaceID: "w"}, "shop")
		if name != want || (definition.ApplicationPlacement != nil) != (cluster == "lab") || len(definition.Components) != 1 || definition.Components[0].ID != want || definition.TwoPhaseStart || definition.RestSecondsBetweenTrials != 0 {
			t.Fatalf("%s: %+v", cluster, definition)
		}
	}
	if name, definition := latestDefinition(nil, domain.ManagedResource{ID: "lab"}, "shop"); name != "" || len(definition.Components) != 0 {
		t.Fatalf("%+v", definition)
	}
}

// bareApplication materializes an application whose only service has no CPU request.
type bareApplication struct{ manifestOnlyPlugin }

func (bareApplication) Plan(context.Context, json.RawMessage) (domain.Plan, error) {
	return domain.Plan{Steps: []domain.PlanStep{{}}}, nil
}
func (bareApplication) Precheck(context.Context, domain.PlanStep, plugins.Logger) (domain.HealthReport, error) {
	return domain.HealthReport{Status: domain.HealthHealthy}, nil
}
func (bareApplication) Execute(context.Context, domain.PlanStep, plugins.Logger) (json.RawMessage, error) {
	return json.RawMessage(`{"manifestSet":{"metadata":{"digest":"sha256:x"},"spec":{"content":"kind: Deployment\nmetadata: {name: web}\nspec: {template: {spec: {containers: [{}]}}}\n"}},
		"workloadTargets":[{"id":"frontend","apiVersion":"apps/v1","kind":"Deployment","name":"web","traits":["scalable"]}]}`), nil
}
func (bareApplication) Verify(context.Context, domain.PlanStep, json.RawMessage, plugins.Logger) (domain.HealthReport, error) {
	return domain.HealthReport{Status: domain.HealthHealthy}, nil
}

// laboratory is a server with the catalog, these plugins and a ready cluster, lab.
func laboratory(t *testing.T, components ...plugins.Plugin) (*Server, *pgxpool.Pool) {
	t.Helper()
	s, pool := transferServer(t, "")
	s.registry = plugins.NewRegistry(components...)
	ctx := context.Background()
	applications, err := catalog.LoadDirectory("../../catalog/applications")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SyncCatalogApplications(ctx, applications); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `BEGIN; SET LOCAL session_replication_role = replica;
		INSERT INTO users(id,username,role) VALUES('admin','admin','admin');
		INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id)
			VALUES('lab','ws_default',repeat('long ',20),'kubernetes-cluster','x','x','1','{"components":["istio-sidecar"]}','p','ready');
		INSERT INTO pipelines(id,workspace_id,name,definition,resolution,validation,pipeline_hash) VALUES('p','ws_default','p','{}','{"result":{"type":"T","version":"1"}}','{}',repeat('a',64));
		INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version) VALUES('ready','p','ws_default','ready','succeeded',repeat('a',64),'T','1');
		COMMIT`); err != nil {
		t.Fatal(err)
	}
	return s, pool
}

func TestACalibrationIsQueuedWithoutASavedConfiguration(t *testing.T) {
	s, _ := laboratory(t, manifestOnlyPlugin{hpa.Plugin{}.Manifest()}, manifestOnlyPlugin{loadsession.Plugin{}.Manifest()}, manifestOnlyPlugin{metricscollector.Plugin{}.Manifest()},
		bareApplication{manifestOnlyPlugin{plugins.Manifest{ID: "inspector", Version: "1", Capabilities: []string{"applications.inspect"}, Schema: json.RawMessage(`{"type":"object"}`)}}})
	ctx := context.Background()
	configurations, failure := simulatorHost{s}.calibrationConfigurations(ctx, simulator.CalibrationRuns{
		Cluster: simulator.Cluster{ID: "lab"}, ApplicationID: simulator.ReferenceApplication, CPURequests: []float64{1},
		HPA: simulator.HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 15}, Phases: []simulator.Phase{{From: 1, To: 9, Minutes: 1}},
	})
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	configuration := configurations[0]
	if len(configurations) != 1 || !strings.Contains(string(configuration.Definition), `"packageResources":true,"resourceOverrides":{"frontend":{"cpuRequest":"100m"}}`) {
		t.Fatalf("the HPA would have no CPU requests: %+v", configurations)
	}
	nodePool := "fast"
	chosen, failure := simulatorHost{s}.calibrationConfigurations(ctx, simulator.CalibrationRuns{
		Cluster: simulator.Cluster{ID: "lab"}, ApplicationID: simulator.ReferenceApplication, CPURequests: []float64{0.5},
		HPA: simulator.HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 15}, Phases: []simulator.Phase{{From: 1, To: 9, Minutes: 1}},
		Resources: map[string]simulator.Resources{"cartservice": {CPURequest: 200, CPULimit: 1000, MemoryRequest: 64}}, NodePool: &nodePool, StatefulNodePool: "data",
	})
	if failure != nil {
		t.Fatalf("%+v", failure)
	}
	for _, want := range []string{`"packageResources":false`, `"cartservice":{"cpuLimit":"1000m","cpuRequest":"200m","memoryRequest":"64Mi"}`, `"redis-cart":{"nodeSelectorMode":"custom","nodeSelector":{"kubephos.dev/pool":"data"}`, `"node-proxy":{"nodeSelectorMode":"none"`} {
		if !strings.Contains(string(chosen[0].Definition), want) {
			t.Fatalf("%s is not in %s", want, chosen[0].Definition)
		}
	}
	hash := strings.Repeat("a", 64)
	_, err := s.store.CreatePipelineExperiment(ctx, domain.Experiment{
		ID: "e", WorkspaceID: "ws_default", OwnerUserID: "admin", Kind: "instance", Name: configuration.Name, ConfigurationID: configuration.ID, ResultType: "T", ResultVersion: "1",
		Variants: []domain.ExperimentVariant{{ID: "v", Position: 1, Name: configuration.Name, ConfigurationID: configuration.ID, Configuration: configuration.Definition, PipelineID: "p", PipelineHash: hash, Trials: []domain.ExperimentTrial{{ID: "t", Position: 1}}}},
	}, map[string]domain.PipelineRun{"t": {ID: "run", PipelineID: "p", WorkspaceID: "ws_default", ClusterResourceID: "lab", OwnerUserID: "admin", Name: configuration.Name + " · Run 1", PipelineHash: hash, ResultType: "T", ResultVersion: "1"}})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheRunsOfACalibrationChangeOnlyTheCPURequests(t *testing.T) {
	workload := func(name, resources string) string {
		return "---\nkind: Deployment\nmetadata: {name: " + name + "}\nspec: {template: {spec: {containers: [{resources: " + resources + "}]}}}\n"
	}
	usual := applicationPreview{
		Content: workload("web", "{requests: {cpu: 100m, memory: 64Mi}, limits: {cpu: 1}}") + workload("cart", "{requests: {cpu: 0.2}}") + workload("free", "{}") + workload("capped", "{limits: {cpu: 400m}}") + workload("db", "{requests: {cpu: 1}}"),
		WorkloadTargets: []applicationWorkloadPreview{{ID: "front", Kind: "Deployment", Name: "web", Traits: []string{"scalable"}}, {ID: "cart", Kind: "Deployment", Name: "cart", Traits: []string{"scalable"}},
			{ID: "free", Kind: "Deployment", Name: "free", Traits: []string{"scalable"}}, {ID: "capped", Kind: "Deployment", Name: "capped", Traits: []string{"scalable"}}, {ID: "db", Kind: "Deployment", Name: "db", Traits: []string{"stateful"}}},
	}
	values := map[string]any{"packageResources": true, "resourceOverrides": map[string]any{"front": map[string]any{"memoryRequest": "64Mi"}}}
	before := string(marshalRaw(values))
	for share, want := range map[float64]string{
		.5:  `{"packageResources":true,"resourceOverrides":{"capped":{"cpuLimit":"400m","cpuRequest":"200m"},"cart":{"cpuRequest":"100m"},"free":{"cpuRequest":"50m"},"front":{"cpuLimit":"1000m","cpuRequest":"50m","memoryRequest":"64Mi"}}}`,
		1:   `{"packageResources":true,"resourceOverrides":{"free":{"cpuRequest":"100m"},"front":{"memoryRequest":"64Mi"}}}`,
		1.5: `{"packageResources":true,"resourceOverrides":{"capped":{"cpuLimit":"600m","cpuRequest":"600m"},"cart":{"cpuRequest":"300m"},"free":{"cpuRequest":"150m"},"front":{"cpuLimit":"1500m","cpuRequest":"150m","memoryRequest":"64Mi"}}}`,
	} {
		changed, err := withCPURequests(values, usual, share)
		if got := string(marshalRaw(changed)); err != nil || got != want {
			t.Fatalf("%v: %s %v", share, got, err)
		}
	}
	if after := string(marshalRaw(values)); after != before {
		t.Fatalf("the settings of the first run changed: %s", after)
	}
	if _, err := withCPURequests(values, applicationPreview{Content: workload("db", "{}"), WorkloadTargets: usual.WorkloadTargets}, .5); err == nil {
		t.Fatal("an application without services that scale was accepted")
	}
}

func TestRecommendedResourcesGoToTheSimulatorByWorkload(t *testing.T) {
	recommended := recommendedResources(describedApplication(t, `{"spec":{"interface":{"components":[{"id":"front","workload":{"name":"frontend"}},{"id":"db","workload":{"name":"db"}}]},
		"recommendedResources":{"front":{"cpuRequest":"0.1","cpuLimit":"1","memoryRequest":"64Mi","memoryLimit":"1Gi"}}}}`))
	if want := (simulator.Resources{CPURequest: 100, CPULimit: 1000, MemoryRequest: 64, MemoryLimit: 1024}); len(recommended) != 1 || recommended["frontend"] != want {
		t.Fatalf("%+v", recommended)
	}
}

func describedApplication(t *testing.T, raw string) (descriptor catalog.Descriptor) {
	t.Helper()
	if err := json.Unmarshal([]byte(raw), &descriptor); err != nil {
		t.Fatal(err)
	}
	return descriptor
}

func TestACalibrationGivesThePodsOnlyTheChosenResources(t *testing.T) {
	descriptor := describedApplication(t, `{"spec":{"interface":{"components":[{"id":"front","workload":{"name":"web"}},{"id":"db","workload":{"name":"db"}}]}}}`)
	values := map[string]any{"replicas": 2, "packageResources": true, "cpuLimit": "100m", "resourceOverrides": map[string]any{"db": map[string]any{"cpuLimit": "50m"}}}
	if err := setResources(values, descriptor, map[string]simulator.Resources{"web": {CPURequest: 100, MemoryRequest: 64, MemoryLimit: 128}}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(marshalRaw(values)), `{"packageResources":false,"replicas":2,"resourceOverrides":{"front":{"cpuRequest":"100m","memoryLimit":"128Mi","memoryRequest":"64Mi"}}}`; got != want {
		t.Fatalf("%s, not %s", got, want)
	}
	if setResources(values, descriptor, map[string]simulator.Resources{"cart": {CPURequest: 100, MemoryRequest: 64}}) == nil {
		t.Fatal("an unknown service was accepted")
	}
}

func TestACalibrationRunsOnTheChosenNodes(t *testing.T) {
	application := describedApplication(t, `{"spec":{"interface":{"components":[{"id":"web","traits":["scalable"]},{"id":"db","traits":["stateful"]},{"id":"proxy","traits":["traffic-entrypoint"]}]}}}`)
	pools := []managedNodePoolInput{{Name: "slow"}, {Name: "data", Taints: []placement.Taint{{Key: "dedicated", Value: "data", Effect: "NoSchedule"}}}}
	const tolerations = `"tolerations":[{"key":"dedicated","operator":"Equal","value":"data","effect":"NoSchedule"}]`
	const proxy = `"proxy":{"nodeSelectorMode":"none","tolerationsMode":"custom",` + tolerations + `}`
	for _, test := range []struct{ name, stateful, want string }{
		{"slow", "", `{"nodeSelector":{"kubephos.dev/pool":"slow"},"serviceOverrides":{` + proxy + `}}`},
		{"slow", "data", `{"nodeSelector":{"kubephos.dev/pool":"slow"},"serviceOverrides":{"db":{"nodeSelectorMode":"custom","nodeSelector":{"kubephos.dev/pool":"data"},"tolerationsMode":"custom",` + tolerations + `},` + proxy + `}}`},
		{"", "", `{` + tolerations + `}`},
	} {
		settings := poolPlacement(pools, application, test.name, test.stateful)
		if got := string(marshalRaw(settings)); got != test.want || placement.ValidateApplication(settings) != nil {
			t.Fatalf("%q %q: %s, not %s", test.name, test.stateful, got, test.want)
		}
	}
	if settings := poolPlacement(pools[:1], application, "", ""); settings != nil {
		t.Fatalf("%+v", settings)
	}
}
