package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
	"kubephos.dev/kubephos/internal/provisioning"
	"kubephos.dev/kubephos/internal/storage"
)

func TestNodeAutoscalingMutationsRequireAdministrator(t *testing.T) {
	s := &Server{}
	for _, handler := range []http.HandlerFunc{s.saveClusterAutoscaler, s.deleteClusterAutoscaler, s.poolAutoscaling} {
		r := httptest.NewRequest("PUT", "/", nil)
		r = r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: "user", Role: "user"}))
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != 403 {
			t.Fatalf("status=%d", w.Code)
		}
	}
}
func TestCustomNodePolicyHasNoCredentialsAndRunsOnManagement(t *testing.T) {
	job := nodePolicyJob("policy-test", nodeautoscaling.Policy{Image: "registry/policy:v1"}, nodeautoscaling.Snapshot{Pool: "apps", Parameters: json.RawMessage(`{}`)})
	spec := job["spec"].(map[string]any)
	pod := spec["template"].(map[string]any)["spec"].(map[string]any)
	if pod["automountServiceAccountToken"] != false {
		t.Fatal("Kubernetes token exposed")
	}
	if pod["nodeSelector"].(map[string]string)["kubephos.dev/role"] != "management" {
		t.Fatal("custom policy targets application nodes")
	}
	if spec["activeDeadlineSeconds"] != 90 || spec["ttlSecondsAfterFinished"] != 120 {
		t.Fatal("unbounded custom job")
	}
	containers := pod["containers"].([]any)
	c := containers[0].(map[string]any)
	if c["securityContext"].(map[string]any)["allowPrivilegeEscalation"] != false {
		t.Fatal("privilege escalation permitted")
	}
	if len(c["env"].([]any)) != 1 {
		t.Fatal("unexpected secret environment")
	}
}

func TestAutoscalingCordonUsesNodeVersionAndOwnership(t *testing.T) {
	node := nodeautoscaling.Node{Name: "demo-apps-2", ResourceVersion: "42", Ready: true, Annotations: map[string]string{"external": "retained"}}
	raw, err := autoscalingCordonPatch(node, "binding")
	if err != nil {
		t.Fatal(err)
	}
	var patch []map[string]any
	if json.Unmarshal(raw, &patch) != nil || patch[0]["path"] != "/metadata/resourceVersion" || patch[0]["value"] != "42" {
		t.Fatal(string(raw))
	}
	if patch[len(patch)-1]["path"] != "/metadata/annotations/kubephos.dev~1autoscaling-owner" {
		t.Fatal("external annotations overwritten", string(raw))
	}
	node.Unschedulable = true
	if _, err = autoscalingCordonPatch(node, "binding"); err == nil {
		t.Fatal("already cordoned node adopted")
	}
	node.Unschedulable = false
	node.ResourceVersion = ""
	if _, err = autoscalingCordonPatch(node, "binding"); err == nil {
		t.Fatal("unversioned node accepted")
	}
}

func TestPoolAutoscalingOptionsRespectOtherPoolBudgets(t *testing.T) {
	raw := json.RawMessage(`{"controlPlanes":1,"managementPool":{"count":1},"applicationPools":[{"name":"cloud","count":2},{"name":"edge","count":1}]}`)
	settings := []storage.PoolAutoscaler{{Settings: nodeautoscaling.Settings{Pool: "edge", Enabled: true, MaxNodes: 6}}}
	options := poolAutoscalingOptions(raw, settings)
	if len(options) != 2 || options[0].Pool != "cloud" || options[0].Maximum != 4 || options[1].Maximum != 8 {
		t.Fatal(options)
	}
}
func TestPoolScalingReservesNonConsecutiveIdentities(t *testing.T) {
	inventory := provisioning.NewInventory()
	var spec map[string]any
	if err := json.Unmarshal([]byte(`{"machineAllocations":{"demo-apps-1":{"vmid":100,"address":"192.0.2.10"},"demo-apps-2":{"vmid":900,"address":"192.0.2.50"}}}`), &spec); err != nil {
		t.Fatal(err)
	}
	if !reserveMachineAllocations(inventory, spec) || !inventory.VMIDs[100] || !inventory.VMIDs[900] || !inventory.Addresses["192.0.2.50"] {
		t.Fatal(inventory)
	}
}

func TestCatalogCannotCreateBuiltInPendingPodsPolicy(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest(http.MethodPost, "/catalog/cluster-autoscalers", strings.NewReader(`{"name":"Pending pods","kind":"pending-pods","parameters":{}}`))
	r = r.WithContext(context.WithValue(r.Context(), authenticatedUserKey{}, domain.User{ID: "admin", Role: "admin"}))
	w := httptest.NewRecorder()
	s.saveClusterAutoscaler(w, r)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Pending Pods (Default)") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
