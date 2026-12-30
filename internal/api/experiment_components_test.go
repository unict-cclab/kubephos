package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/simulator"
)

// Whoever has a cluster can save a configuration, so a component must not reach the plugins
// administrators use, such as those that create machines, nor run an image of its own.
func TestAComponentIsOnlyWhatAnExperimentOffers(t *testing.T) {
	object := json.RawMessage(`{"type":"object","properties":{"image":{"type":"string","format":"kubephos-strategy-image"}}}`)
	s, pool := laboratory(t,
		manifestOnlyPlugin{plugins.Manifest{ID: "machines", Version: "1", Provider: "proxmox", Capabilities: []string{"infrastructure.provision"}, Schema: object}},
		manifestOnlyPlugin{plugins.Manifest{ID: "disguised", Version: "1", Provider: "proxmox", Capabilities: []string{"load.machines"}, Schema: object}},
		manifestOnlyPlugin{plugins.Manifest{ID: "platform", Version: "1", Capabilities: []string{"platform.managed.install"}, Schema: object}},
		manifestOnlyPlugin{plugins.Manifest{ID: "scaler", Version: "1", Capabilities: []string{"autoscaler.kubernetes.install"}, Schema: object}},
	)
	if _, err := pool.Exec(context.Background(), `INSERT INTO strategy_catalog(id,workspace_id,name,kind,plugin_id,source_image,default_configuration) VALUES
 ('ready','ws_default','ready','autoscaler','scaler','ghcr.io/x/y:1','{}'), ('empty','ws_default','empty','autoscaler','scaler','','{}')`); err != nil {
		t.Fatal(err)
	}
	mine := json.RawMessage(`{"image":"example.test/mine:1"}`)
	for name, test := range map[string]struct {
		component experimentConfigurationComponentInput
		code      string
	}{
		"machines":             {experimentConfigurationComponentInput{PluginID: "machines", Capability: "infrastructure.provision"}, "invalid_capability"},
		"provider":             {experimentConfigurationComponentInput{PluginID: "disguised", Capability: "load.machines"}, "invalid_capability"},
		"platform":             {experimentConfigurationComponentInput{PluginID: "platform", Capability: "platform.managed.install"}, "invalid_capability"},
		"image out of Catalog": {experimentConfigurationComponentInput{PluginID: "scaler", Capability: "autoscaler.kubernetes.install", Configuration: mine}, "invalid_strategy"},
		"entry without image":  {experimentConfigurationComponentInput{PluginID: "scaler", Capability: "autoscaler.kubernetes.install", StrategyID: "empty", Configuration: mine}, "invalid_strategy"},
		"image of the Catalog": {experimentConfigurationComponentInput{PluginID: "scaler", Capability: "autoscaler.kubernetes.install", StrategyID: "ready", Configuration: mine}, ""},
	} {
		test.component.ID = "component"
		configuration, failure := s.validatedExperimentConfiguration(context.Background(), experimentConfigurationInput{
			WorkspaceID: "ws_default", ClusterResourceID: "lab", Name: name, ApplicationRef: "app:" + simulator.ReferenceApplication,
			Definition: experimentConfigurationDefinitionInput{Components: []experimentConfigurationComponentInput{test.component}},
		})
		code := ""
		if failure != nil {
			code = failure.code
		}
		if code != test.code {
			t.Errorf("%s: %q %+v", name, code, failure)
		}
		var saved experimentConfigurationDefinitionInput
		if test.code == "" && (json.Unmarshal(configuration.Definition, &saved) != nil || string(saved.Components[0].Configuration) != `{"image":"ghcr.io/x/y:1"}`) {
			t.Errorf("%s: %s", name, configuration.Definition)
		}
	}
}

// A new plugin that experiments may use has to be added here on purpose.
func TestThePluginsAnExperimentMayUse(t *testing.T) {
	files, _ := filepath.Glob("../../plugins/*/plugin.yaml")
	nested, _ := filepath.Glob("../../plugins/*/*/plugin.yaml")
	usable := []string{}
	for _, file := range append(files, nested...) {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var definition struct {
			Metadata struct{ ID string }
			Spec     struct {
				Provider     string
				Capabilities []string
			}
		}
		if err := yaml.Unmarshal(raw, &definition); err != nil {
			t.Fatal(err)
		}
		manifest := plugins.Manifest{Provider: definition.Spec.Provider, Capabilities: definition.Spec.Capabilities}
		if slices.ContainsFunc(manifest.Capabilities, func(capability string) bool { return experimentCapability(manifest, capability) }) {
			usable = append(usable, definition.Metadata.ID)
		}
	}
	slices.Sort(usable)
	want := []string{
		"io.kubephos.autoscaler.kubernetes.controller", "io.kubephos.autoscaler.kubernetes.cpa", "io.kubephos.autoscaler.kubernetes.hpa",
		"io.kubephos.chaos.network.zones", "io.kubephos.descheduler.kubernetes.managed", "io.kubephos.load.kubernetes.session",
		"io.kubephos.metrics.prometheus.collect", "io.kubephos.monitoring.mon-agent.profile", "io.kubephos.scheduler.kubernetes.secondary",
	}
	if !slices.Equal(usable, want) {
		t.Fatalf("got %v", usable)
	}
}
