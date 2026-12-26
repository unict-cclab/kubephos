package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/catalog"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/simulator"
)

const boutique = `{"metadata":{"name":"Online Boutique"},"spec":{"interface":{"components":[
	{"id":"node-proxy","traits":["traffic-entrypoint"],"dependencies":["frontend"]},
	{"id":"frontend","traits":["scalable"],"dependencies":["cart"]},
	{"id":"cart","traits":["scalable"],"dependencies":["redis"]},
	{"id":"redis","traits":["scalable","stateful"]}]}}}`

func boutiqueDescriptor(t *testing.T) (application catalog.Descriptor) {
	t.Helper()
	if err := json.Unmarshal([]byte(boutique), &application); err != nil {
		t.Fatal(err)
	}
	return application
}

// deploySettings are the settings of a deployment, and whether Istio spreads its gRPC calls.
var deploySettings = map[string]bool{
	`{}`:                       true,
	`{"istioInjection":true}`:  true,
	`{"istioInjection":false}`: false,
	`{"istioInjectionOverrides":{"redis":false,"node-proxy":false}}`:                                                   true,
	`{"istioInjectionOverrides":{"frontend":false}}`:                                                                   false,
	`{"istioInjection":false,"istioInjectionOverrides":{"frontend":true}}`:                                             true,
	`{"istioDataPlane":"ambient"}`:                                                                                     true,
	`{"istioDataPlane":"ambient","istioWaypoint":{"serviceOverrides":{"frontend":false,"redis":false}}}`:               true,
	`{"istioDataPlane":"ambient","istioWaypoint":{"serviceOverrides":{"cart":false}}}`:                                 false,
	`{"istioDataPlane":"ambient","istioWaypoint":{"allServices":false}}`:                                               false,
	`{"istioDataPlane":"ambient","istioWaypoint":{"replicas":2,"allServices":false,"serviceOverrides":{"cart":true}}}`: true,
}

func TestIstioMustSpreadEveryGRPCCall(t *testing.T) {
	application := boutiqueDescriptor(t)
	for raw, want := range deploySettings {
		var settings istioSettings
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			t.Fatal(err)
		}
		if settings.spreadsCalls(application) != want {
			t.Errorf("%s: want %t", raw, want)
		}
	}
}

func TestACalibrationOfOnlineBoutiqueUsesIstio(t *testing.T) {
	application := boutiqueDescriptor(t)
	cluster := func(spec string) domain.ManagedResource {
		return domain.ManagedResource{Name: "Lab", Spec: json.RawMessage(spec)}
	}
	for spec, plane := range map[string]string{`{"components":["istio-sidecar","istio-ambient"]}`: "", `{"components":["istio-sidecar"]}`: "", `{"components":["istio-ambient"]}`: "ambient"} {
		for raw := range deploySettings {
			var definition experimentConfigurationDefinitionInput
			if err := json.Unmarshal([]byte(raw), &definition); err != nil {
				t.Fatal(err)
			}
			if definition.IstioDataPlane == "ambient" && !strings.Contains(spec, "ambient") {
				continue // The validation of the configuration refuses it.
			}
			if failure := requireIstio(&definition, cluster(spec), application); failure != nil {
				t.Fatalf("%s on %s: %+v", raw, spec, failure)
			}
			settings := istioSettings{definition.IstioDataPlane, definition.IstioWaypoint, defaultIstioInjection(cluster(spec), definition), definition.IstioInjectionOverrides}
			if !settings.spreadsCalls(application) || validateIstioDataPlane(definition) != nil {
				t.Errorf("%s on %s became %+v", raw, spec, definition)
			}
			if raw == `{"istioInjection":false}` && definition.IstioDataPlane != plane {
				t.Errorf("%s uses %q", spec, definition.IstioDataPlane)
			}
		}
	}
	for _, spec := range []string{`{"components":["prometheus"]}`, `{"networking":"cilium"}`} {
		if failure := requireIstio(&experimentConfigurationDefinitionInput{}, cluster(spec), application); failure == nil || !strings.Contains(failure.message, "only with Istio") {
			t.Errorf("%s: %+v", spec, failure)
		}
	}
}

func TestAResultOfOnlineBoutiqueWithoutIstioTeachesNothing(t *testing.T) {
	s, pool := transferServer(t, "")
	run := func(id, cluster, settings string) {
		t.Helper()
		if _, err := pool.Exec(context.Background(), `BEGIN; SET LOCAL session_replication_role = replica;
			INSERT INTO managed_resources(id,workspace_id,name,kind,provider,plugin_id,plugin_version,spec,pipeline_id,pipeline_run_id) VALUES('k3s','ws_default','Lab','kubernetes-cluster','x','x','1','{}','p-with','r-with'),('cilium','ws_default','Edge','kubernetes-cluster','x','x','1','{"networking":"cilium"}','p-with','r-with') ON CONFLICT DO NOTHING;
			INSERT INTO catalog_applications(id,name,origin,descriptor,digest) VALUES('`+simulator.ReferenceApplication+`','Online Boutique','built-in','`+boutique+`','sha256:x') ON CONFLICT (id) DO UPDATE SET descriptor = excluded.descriptor;
			INSERT INTO pipelines(id,workspace_id,name,definition,resolution,validation,pipeline_hash) VALUES('p-`+id+`','ws_default','`+id+`','{"stages":[{"id":"deploy","spec":`+settings+`}]}','{}','{}',repeat('a',64));
			INSERT INTO pipeline_runs(id,pipeline_id,workspace_id,name,status,pipeline_hash,result_type,result_version,cluster_resource_id) VALUES('r-`+id+`','p-`+id+`','ws_default','r','succeeded',repeat('a',64),'x','1','`+cluster+`');
			INSERT INTO experiment_trials(id,variant_id,position,status,pipeline_run_id,result_artifact_id) VALUES('t-`+id+`','v-`+id+`',1,'succeeded','r-`+id+`','`+id+`'); COMMIT`); err != nil {
			t.Fatal(err)
		}
	}
	run("with", "k3s", `{}`)
	run("without", "k3s", `{"istioInjection":false}`)
	run("other", "cilium", `{}`)
	host := simulatorHost{s}
	if err := host.checkIstio(context.Background(), "with", simulator.ReferenceApplication); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"without", "other"} {
		var problem simulator.Problem
		if err := host.checkIstio(context.Background(), id, simulator.ReferenceApplication); !errors.As(err, &problem) || !strings.Contains(problem.Message, "without Istio") {
			t.Fatalf("%s: %v", id, err)
		}
	}
	raw, err := os.ReadFile("../../catalog/applications/online-boutique/application.yaml")
	if err != nil || !strings.Contains(string(raw), "id: "+simulator.ReferenceApplication+"\n") {
		t.Fatalf("the simulator knows Online Boutique by another ID: %v", err)
	}
	if needsIstio("dev.kubephos.bookinfo") {
		t.Fatal("other applications do not need it")
	}
}
