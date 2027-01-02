package nodeautoscaling

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestPoliciesAndBounds(t *testing.T) {
	valid := Policy{Name: "Pending", Kind: "pending-pods", Parameters: json.RawMessage(`{}`)}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	custom := Policy{Name: "Custom", Kind: "custom-image", Image: "registry.example/scaler:v1", Parameters: json.RawMessage(`{}`)}
	if err := custom.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Policy{{Kind: "pending-pods", Parameters: json.RawMessage(`{}`)}, {Name: "x", Kind: "other", Parameters: json.RawMessage(`{}`)}, {Name: "x", Kind: "custom-image", Image: "image;command", Parameters: json.RawMessage(`{}`)}, {Name: "x", Kind: "custom-image", Image: "registry.example/scaler", Parameters: json.RawMessage(`{}`)}, {Name: "x", Kind: "pending-pods", Parameters: json.RawMessage(`[]`)}} {
		if bad.Validate() == nil {
			t.Fatalf("invalid policy accepted: %+v", bad)
		}
	}
	base := Settings{Pool: "apps", Enabled: true, PolicyID: "p", MinNodes: 1, MaxNodes: 4, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}
	if err := base.Validate(2); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Settings){func(s *Settings) { s.MinNodes = 0 }, func(s *Settings) { s.MaxNodes = 13 }, func(s *Settings) { s.MinNodes = 5 }, func(s *Settings) { s.MaxNodes = 1 }, func(s *Settings) { s.IntervalSeconds = 0 }, func(s *Settings) { s.CooldownSeconds = 0 }, func(s *Settings) { s.PolicyID = "" }, func(s *Settings) { s.Parameters = json.RawMessage(`null`) }} {
		s := base
		change(&s)
		if s.Validate(2) == nil {
			t.Fatalf("invalid settings accepted: %+v", s)
		}
	}
}
func TestMinimumAboveCurrentSizeDoesNotRequirePendingPods(t *testing.T) {
	settings := Settings{Pool: "apps", Enabled: true, PolicyID: DefaultPolicyID, MinNodes: 4, MaxNodes: 5, IntervalSeconds: 60, CooldownSeconds: 300, Parameters: json.RawMessage(`{}`)}
	for _, current := range []int{1, 2, 3} {
		if err := settings.Validate(current); err != nil {
			t.Fatal(current, err)
		}
		snapshot := Snapshot{Pool: "apps", CurrentNodes: current, MinNodes: 4, MaxNodes: 5}
		decision := PendingDecision(snapshot)
		if decision.DesiredNodes != 4 {
			t.Fatal("minimum was not enforced without demand", decision)
		}
	}
}
func TestPendingPolicyHonorsPoolAndLimits(t *testing.T) {
	s := Snapshot{Cluster: "demo", Pool: "apps", CurrentNodes: 2, MinNodes: 1, MaxNodes: 3, Nodes: []Node{{Name: "demo-apps-2", Ready: true}}}
	if d := PendingDecision(s); d.DesiredNodes != 1 {
		t.Fatal(d)
	}
	s.Nodes[0].WorkloadPods = 1
	if d := PendingDecision(s); d.DesiredNodes != 2 {
		t.Fatal(d)
	}
	s.PendingPods = []PendingPod{{Unschedulable: true, NodeSelector: map[string]string{"kubephos.dev/pool": "another"}}}
	if d := PendingDecision(s); d.DesiredNodes != 2 {
		t.Fatal(d)
	}
	s.PendingPods[0].NodeSelector["kubephos.dev/pool"] = "apps"
	if d := PendingDecision(s); d.DesiredNodes != 3 {
		t.Fatal(d)
	}
	s.MaxNodes = 2
	if d := PendingDecision(s); d.DesiredNodes != 2 {
		t.Fatal(d)
	}
}
func TestDecisionsRejectInvalidAndOutOfBoundsOutput(t *testing.T) {
	s := Snapshot{MinNodes: 1, MaxNodes: 4}
	for _, raw := range []string{`{}`, `{"desiredNodes":0}`, `{"desiredNodes":5}`, `{"desiredNodes":2.5}`, `log\n{"desiredNodes":2}`, `[]`, `{"desiredNodes":2} {}`} {
		if _, err := DecodeDecision([]byte(raw), s); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	if d, err := DecodeDecision([]byte(`{"desiredNodes":3,"reason":"Capacity needed"}`), s); err != nil || d.DesiredNodes != 3 {
		t.Fatal(d, err)
	}
}
func TestSnapshotCountsUnmanagedPodsAndProtectsSystemNodes(t *testing.T) {
	nodes := []byte(`{"items":[{"metadata":{"name":"demo-apps-2","labels":{"kubephos.dev/role":"application","kubephos.dev/pool":"apps"}},"status":{"conditions":[{"type":"Ready","status":"True"}]}},{"metadata":{"name":"management","labels":{"kubephos.dev/role":"management","kubephos.dev/pool":"apps"}}}]}`)
	pods := []byte(`{"items":[{"metadata":{"name":"ds","ownerReferences":[{"kind":"DaemonSet"}]},"spec":{"nodeName":"demo-apps-2"},"status":{"phase":"Running"}},{"metadata":{"name":"unmanaged"},"spec":{"nodeName":"demo-apps-2"},"status":{"phase":"Running"}},{"metadata":{"name":"completed"},"spec":{"nodeName":"demo-apps-2"},"status":{"phase":"Succeeded"}},{"metadata":{"namespace":"app","name":"waiting"},"spec":{"nodeSelector":{"kubephos.dev/pool":"apps"}},"status":{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable"}]}}]}`)
	s, err := SnapshotFromKubernetes(nodes, pods, "demo", "apps")
	if err != nil || s.CurrentNodes != 1 || s.Nodes[0].WorkloadPods != 1 || len(s.PendingPods) != 1 {
		t.Fatal(fmt.Sprintf("%+v", s), err)
	}
	if CanRemove(s, "demo-apps-2") || CanRemove(s, "management") {
		t.Fatal("unsafe removal accepted")
	}
}
