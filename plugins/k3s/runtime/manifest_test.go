package k3s

import (
	"encoding/json"
	"os"
	"testing"

	"gopkg.in/yaml.v3"
	"kubephos.dev/kubephos/internal/schema"
)

func TestPackagedSchemaAcceptsAutoscalingWorkflow(t *testing.T) {
	raw, err := os.ReadFile("../plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var descriptor struct {
		Spec struct {
			Schema map[string]any `yaml:"configurationSchema"`
		} `yaml:"spec"`
	}
	if err = yaml.Unmarshal(raw, &descriptor); err != nil {
		t.Fatal(err)
	}
	packaged, _ := json.Marshal(descriptor.Spec.Schema)
	value, _ := json.Marshal(Spec{MachineSetRef: "art_machines", MachineAccessRef: "art_access", ClusterName: "test", ControlPlanes: 1, Reconcile: true, Autoscaling: true, PreviousMachineSetRef: "art_previous"})
	for _, definition := range []json.RawMessage{packaged, (Plugin{}).Manifest().Schema} {
		issues, err := schema.Validate(definition, value)
		if err != nil || len(issues) != 0 {
			t.Fatal("autoscaling workflow rejected by installed plugin schema", issues, err)
		}
	}
}
