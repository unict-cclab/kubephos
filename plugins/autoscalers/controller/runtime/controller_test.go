package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/strategysource"
)

const testImage = "ghcr.io/example/autoscaler:v0.4.0"

func TestValidationAcceptsAControllerAndItsParameters(t *testing.T) {
	spec := Spec{ClusterConnectionRef: "art_cluster", ApplicationDeploymentRef: "art_application", TargetBindingRef: "art_binding", Image: testImage, Settings: Settings{IntervalSeconds: 15, MinReplicas: 1, MaxReplicas: 10, Parameters: `{"EPSILON":0.1,"CB_EXPLORATION":"softmax"}`}}
	if report := (Plugin{}).Validate(context.Background(), Invocation{Input: marshal(t, spec)}); !report.Valid {
		t.Fatalf("validation failed %#v", report.Issues)
	}
	for name, change := range map[string]func(*Spec){
		"image outside the Harbor proxy": func(spec *Spec) { spec.Image = "example.org/autoscaler:v1" },
		"inverted replica bounds":        func(spec *Spec) { spec.MinReplicas = 20 },
		"too many replicas":              func(spec *Spec) { spec.MaxReplicas = 1001 },
		"too short an interval":          func(spec *Spec) { spec.IntervalSeconds = 4 },
		"a reserved parameter":           func(spec *Spec) { spec.Parameters = `{"KUBEPHOS_NAMESPACE":"other"}` },
		"a nested parameter":             func(spec *Spec) { spec.Parameters = `{"TUNING":{"epsilon":0.1}}` },
	} {
		invalid := spec
		change(&invalid)
		if report := (Plugin{}).Validate(context.Background(), Invocation{Input: marshal(t, invalid)}); report.Valid {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestParametersBecomeEnvironmentVariables(t *testing.T) {
	variables, err := parameterVariables(`{"SHADOW_MODE":true,"EPSILON":0.10,"CB_EXPLORATION":"softmax"}`)
	if err != nil {
		t.Fatal(err)
	}
	expected := []map[string]string{{"name": "CB_EXPLORATION", "value": "softmax"}, {"name": "EPSILON", "value": "0.10"}, {"name": "SHADOW_MODE", "value": "true"}}
	if string(marshal(t, variables)) != string(marshal(t, expected)) {
		t.Fatalf("unexpected variables %v", variables)
	}
	for _, raw := range []string{`[]`, `{"HOME":"/root"}`, `{"kubephos_targets":"x"}`, `{"NOT-A-NAME":1}`, `{"EMPTY":null}`, `{"LIST":[1]}`} {
		if _, err := parameterVariables(raw); err == nil {
			t.Fatalf("parameters %s were accepted", raw)
		}
	}
}

func TestResourcesConfineTheController(t *testing.T) {
	input, application, binding := fixture()
	raw, err := resources(input, application, binding, network{API: []endpoint{{IP: "10.0.0.10", Port: 6443}}})
	if err != nil {
		t.Fatal(err)
	}
	objects := documents(t, raw)
	kinds := []string{}
	for _, object := range objects {
		kinds = append(kinds, object["kind"].(string))
		metadata := object["metadata"].(map[string]any)
		name, namespace := input.Name, application.Spec.Namespace
		if strings.HasPrefix(object["kind"].(string), "ValidatingAdmissionPolicy") {
			name, namespace = policyName(application.Spec.Namespace, input.Name), ""
		}
		if metadata["name"] != name || (metadata["namespace"] != nil) != (namespace != "") || namespace != "" && metadata["namespace"] != namespace || metadata["annotations"].(map[string]any)[ownershipKey] != input.Marker {
			t.Fatalf("%s is not named, placed and marked for the run: %v", object["kind"], metadata)
		}
	}
	if strings.Join(kinds, ",") != "ValidatingAdmissionPolicy,ValidatingAdmissionPolicyBinding,ServiceAccount,Role,RoleBinding,NetworkPolicy,Deployment" {
		t.Fatalf("unexpected resources %v", kinds)
	}
	text := string(raw)
	for _, forbidden := range []string{"ClusterRole", "cluster-admin", `"privileged":true`} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("the controller may reach beyond an autoscaler: %s", forbidden)
		}
	}
	if role := string(marshal(t, kind(t, objects, "Role")["rules"])); strings.Contains(role, "secrets") {
		t.Fatalf("the controller may read secrets: %s", role)
	}

	policy := string(marshal(t, kind(t, objects, "NetworkPolicy")["spec"]))
	for _, expected := range []string{`"ingress":[]`, `"cidr":"10.0.0.10/32"`, `"port":6443`, `"port":53`, `"kubernetes.io/metadata.name":"kube-system"`, `"kubernetes.io/metadata.name":"kubephos-observability"`, `"port":9090`, `"policyTypes":["Ingress","Egress"]`} {
		if !strings.Contains(policy, expected) {
			t.Fatalf("network policy is missing %s: %s", expected, policy)
		}
	}

	var deployment struct {
		Spec struct {
			Replicas int `json:"replicas"`
			Strategy struct {
				Type string `json:"type"`
			} `json:"strategy"`
			Template struct {
				Metadata struct {
					Labels      map[string]string `json:"labels"`
					Annotations map[string]string `json:"annotations"`
				} `json:"metadata"`
				Spec struct {
					NodeSelector    map[string]string `json:"nodeSelector"`
					SecurityContext struct {
						RunAsNonRoot bool `json:"runAsNonRoot"`
					} `json:"securityContext"`
					Containers []struct {
						Image           string              `json:"image"`
						Env             []map[string]string `json:"env"`
						SecurityContext struct {
							AllowPrivilegeEscalation bool `json:"allowPrivilegeEscalation"`
							ReadOnlyRootFilesystem   bool `json:"readOnlyRootFilesystem"`
							Capabilities             struct {
								Drop []string `json:"drop"`
							} `json:"capabilities"`
						} `json:"securityContext"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(marshal(t, kind(t, objects, "Deployment")), &deployment); err != nil {
		t.Fatal(err)
	}
	pod := deployment.Spec.Template
	container := pod.Spec.Containers[0]
	if deployment.Spec.Replicas != 1 || deployment.Spec.Strategy.Type != "Recreate" || pod.Spec.NodeSelector["kubephos.dev/role"] != "management" || pod.Metadata.Labels[controllerLabel] != input.Name || pod.Metadata.Annotations["sidecar.istio.io/inject"] != "false" || pod.Metadata.Labels["istio.io/dataplane-mode"] != "none" {
		t.Fatalf("the controller does not run once, on management nodes, outside the mesh: %+v", deployment.Spec)
	}
	if !pod.Spec.SecurityContext.RunAsNonRoot || container.SecurityContext.AllowPrivilegeEscalation || !container.SecurityContext.ReadOnlyRootFilesystem || strings.Join(container.SecurityContext.Capabilities.Drop, ",") != "ALL" || container.Image != testImage {
		t.Fatalf("the controller is not unprivileged: %+v", pod.Spec)
	}
	environment := map[string]string{}
	for _, variable := range container.Env {
		environment[variable["name"]] = variable["value"]
	}
	for name, value := range map[string]string{"KUBEPHOS_NAMESPACE": "online-boutique", "KUBEPHOS_TARGETS": "frontend,cartservice", "KUBEPHOS_INTERVAL_SECONDS": "15", "KUBEPHOS_MIN_REPLICAS": "1", "KUBEPHOS_MAX_REPLICAS": "10", "KUBEPHOS_PROMETHEUS_URL": prometheusURL, "EPSILON": "0.1"} {
		if environment[name] != value {
			t.Fatalf("%s is %q, not %q", name, environment[name], value)
		}
	}
}

func TestABuiltImageRunsWithOnlyThePermissionsItsDescriptorAsksFor(t *testing.T) {
	input, application, binding := fixture()
	input.Image, input.BuildRef, input.Parameters = "", "art_build", `{"EPSILON":0.2}`
	if report := (Plugin{}).Validate(context.Background(), Invocation{Input: marshal(t, input.Spec)}); !report.Valid {
		t.Fatalf("validation failed %#v", report.Issues)
	}
	both := input.Spec
	both.Image = testImage
	if report := (Plugin{}).Validate(context.Background(), Invocation{Input: marshal(t, both)}); report.Valid {
		t.Fatal("an image and a build were accepted together")
	}
	commit := "0123456789abcdef0123456789abcdef01234567"
	built := strategysource.Artifact{APIVersion: artifactAPI, Kind: autoscalersource.Kind.ArtifactType,
		Metadata: strategysource.ArtifactMetadata{Name: "example", Version: commit[:12]},
		Spec: strategysource.ArtifactSpec{Image: "harbor.example/development/autoscalers/example@sha256:" + strings.Repeat("a", 64),
			Source:     strategysource.Source{RepositoryURL: "https://github.com/example/autoscaler", Branch: "main", Commit: commit},
			Parameters: `{"EPSILON":"0.1","TARGET":"0.7"}`, Permissions: []string{"scale-workloads"}}}
	step := planStep(t, input, application, binding)
	step.ResolvedInputs["autoscaler-image"] = domain.ResolvedArtifact{Value: marshal(t, built)}
	resolved, _, _, _, err := resolve(step)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Image != built.Spec.Image || resolved.Source == nil || resolved.Source.Commit != commit {
		t.Fatalf("the built image was not used: %+v", resolved)
	}
	raw, err := resources(resolved, application, binding, network{API: []endpoint{{IP: "10.0.0.10", Port: 6443}}})
	if err != nil {
		t.Fatal(err)
	}
	role := string(marshal(t, kind(t, documents(t, raw), "Role")["rules"]))
	for _, expected := range []string{"deployments/scale", `"pods"`} {
		if !strings.Contains(role, expected) {
			t.Fatalf("the role is missing %s: %s", expected, role)
		}
	}
	for _, forbidden := range []string{"horizontalpodautoscalers", "metrics.k8s.io", "pods/resize"} {
		if strings.Contains(role, forbidden) {
			t.Fatalf("the role grants %s, which the descriptor did not ask for: %s", forbidden, role)
		}
	}
	text := string(raw)
	for _, expected := range []string{`{"name":"EPSILON","value":"0.2"}`, `{"name":"TARGET","value":"0.7"}`} {
		if !strings.Contains(text, expected) {
			t.Fatalf("parameter %s is missing: the configured value overrides the default of the descriptor", expected)
		}
	}
}

func TestReplicaBoundsLeftOutAreNotPassed(t *testing.T) {
	input, application, binding := fixture()
	input.MinReplicas, input.MaxReplicas = 0, 0
	if report := (Plugin{}).Validate(context.Background(), Invocation{Input: marshal(t, input.Spec)}); !report.Valid {
		t.Fatalf("validation failed %#v", report.Issues)
	}
	raw, err := resources(input, application, binding, network{API: []endpoint{{IP: "10.0.0.10", Port: 6443}}})
	if err != nil {
		t.Fatal(err)
	}
	if text := string(raw); strings.Contains(text, "KUBEPHOS_MIN_REPLICAS") || strings.Contains(text, "KUBEPHOS_MAX_REPLICAS") || !strings.Contains(text, "KUBEPHOS_INTERVAL_SECONDS") {
		t.Fatal("bounds left out reached the autoscaler")
	}
	input.MaxReplicas = 8
	raw, _ = resources(input, application, binding, network{API: []endpoint{{IP: "10.0.0.10", Port: 6443}}})
	if text := string(raw); strings.Contains(text, "KUBEPHOS_MIN_REPLICAS") || !strings.Contains(text, `{"name":"KUBEPHOS_MAX_REPLICAS","value":"8"}`) {
		t.Fatal("only the maximum set should reach the autoscaler")
	}
}

func TestCiliumLetsTheControllerReachTheKubernetesAPI(t *testing.T) {
	input, application, binding := fixture()
	raw, err := resources(input, application, binding, network{API: []endpoint{{IP: "fd00::10", Port: 6443}}, Cilium: true})
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, `"kind":"CiliumNetworkPolicy"`) || !strings.Contains(text, `"toEntities":["kube-apiserver"]`) || !strings.Contains(text, `"cidr":"fd00::10/128"`) {
		t.Fatalf("missing the Cilium policy for the API: %s", text)
	}
}

func TestLifecycleInstallsVerifiesAndRemovesOnlyItsOwnResources(t *testing.T) {
	input, application, binding := fixture()
	runner := &clusterRunner{marker: input.Marker}
	plugin := Plugin{Runner: runner}
	step := planStep(t, input, application, binding)
	silent := func(string, string) error { return nil }

	if report, err := plugin.Precheck(context.Background(), step, silent); err != nil || report.Status != domain.HealthHealthy {
		t.Fatalf("precheck failed %#v: %v", report, err)
	}
	if !runner.ran("apply --dry-run=server -f -") || !strings.Contains(runner.lastManifest, `"cidr":"10.0.0.10/32"`) {
		t.Fatalf("precheck did not admit the resources against the cluster: %v", runner.commands)
	}

	raw, err := plugin.Execute(context.Background(), step, silent)
	if err != nil {
		t.Fatal(err)
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil || value.StrategyDeployment.Spec.StrategyKind != "autoscaler" || value.StrategyDeployment.Spec.Runtime != "controller" || value.StrategyDeployment.Metadata.Version != "v0.4.0" || strings.Join(value.StrategyDeployment.Spec.Targets, ",") != "frontend,cart" {
		t.Fatalf("unexpected result %s: %v", raw, err)
	}
	if !runner.ran("rollout status deployment/" + input.Name + " -n online-boutique --timeout=5m") {
		t.Fatalf("execute did not wait for the controller: %v", runner.commands)
	}
	if report, err := plugin.Verify(context.Background(), step, raw, silent); err != nil || report.Status != domain.HealthHealthy {
		t.Fatalf("verify failed %#v: %v", report, err)
	}

	runner.commands = nil
	if err := plugin.Cleanup(context.Background(), step, raw, silent); err != nil {
		t.Fatal(err)
	}
	deleted := []string{}
	for _, command := range runner.commands {
		if strings.HasPrefix(command, "delete ") {
			if !strings.HasSuffix(command, " -n online-boutique --ignore-not-found --wait=true --cascade=foreground") {
				t.Fatalf("unexpected deletion %s", command)
			}
			deleted = append(deleted, strings.Fields(command)[1])
		}
	}
	if strings.Join(deleted, ",") != "deployment,networkpolicy,rolebinding,role,validatingadmissionpolicybinding,validatingadmissionpolicy,serviceaccount" {
		t.Fatalf("resources were not removed controller first: %v", deleted)
	}

	runner.marker = "another-run"
	if report, _ := plugin.Precheck(context.Background(), cleanupStep(step), silent); report.Status == domain.HealthHealthy {
		t.Fatal("cleanup was allowed on resources of another run")
	}
}

func TestTheControllerMayChangeOnlyReplicasAndResourcesOfItsApplication(t *testing.T) {
	input, application, binding := fixture()
	raw, err := resources(input, application, binding, network{API: []endpoint{{IP: "10.0.0.10", Port: 6443}}})
	if err != nil {
		t.Fatal(err)
	}
	objects := documents(t, raw)
	policy, policyBinding := kind(t, objects, "ValidatingAdmissionPolicy"), kind(t, objects, "ValidatingAdmissionPolicyBinding")
	spec := policy["spec"].(map[string]any)
	condition := marshal(t, spec["matchConditions"])
	scope := marshal(t, spec["matchConstraints"])
	if spec["failurePolicy"] != "Fail" || !strings.Contains(string(condition), `system:serviceaccount:online-boutique:`+input.Name) || !strings.Contains(string(scope), `"kubernetes.io/metadata.name":"online-boutique"`) || !strings.Contains(string(scope), `"resources":["deployments","statefulsets","deployments/scale","statefulsets/scale"]`) || !strings.Contains(string(scope), `"resources":["horizontalpodautoscalers"]`) {
		t.Fatalf("the policy does not bind the controller of the run to its namespace: %s %s", condition, scope)
	}
	if binding := policyBinding["spec"].(map[string]any); binding["policyName"] != policyName("online-boutique", input.Name) || fmt.Sprint(binding["validationActions"]) != "[Deny]" {
		t.Fatalf("binding = %v", binding)
	}
	rules := string(marshal(t, spec["validations"]))
	for _, kept := range []string{"image", "command", "volumes", "serviceAccountName", "hostNetwork", "securityContext", "envFrom", "initContainers"} {
		if !strings.Contains(rules, "."+kept+")") {
			t.Fatalf("the policy lets the controller change %s", kept)
		}
	}
	if strings.Contains(rules, "has(c.resources)") || strings.Contains(rules, "has(c.resizePolicy)") {
		t.Fatalf("the policy keeps the controller from changing container resources: %s", rules)
	}
	if !strings.Contains(rules, `object.metadata.name != \"`+input.Name+`\"`) || !strings.Contains(rules, `object.spec.scaleTargetRef.name == \"`+input.Name+`\"`) {
		t.Fatalf("the controller may change or scale its own deployment: %s", rules)
	}
}

func kind(t *testing.T, objects []map[string]any, name string) map[string]any {
	t.Helper()
	for _, object := range objects {
		if object["kind"] == name {
			return object
		}
	}
	t.Fatalf("%s is missing", name)
	return nil
}

func fixture() (stepInput, applicationDeployment, targetBinding) {
	input := stepInput{Spec: Spec{ClusterConnectionRef: "art_cluster", ApplicationDeploymentRef: "art_application", TargetBindingRef: "art_binding", Image: testImage, Settings: Settings{IntervalSeconds: 15, MinReplicas: 1, MaxReplicas: 10, Parameters: `{"EPSILON":0.1}`}}, Name: "kubephos-autoscaler-0123456789", Marker: "0123456789abcdef", Permissions: autoscalersource.Permissions}
	application := applicationDeployment{APIVersion: artifactAPI, Kind: "ApplicationDeployment"}
	application.Metadata.OwnershipMarker = "application-owner"
	application.Spec.ClusterServer = "https://10.0.0.10:6443"
	application.Spec.Namespace = "online-boutique"
	binding := targetBinding{APIVersion: artifactAPI, Kind: "TargetBinding"}
	binding.Spec.RequiredTrait = scalableTrait
	binding.Spec.Targets = []workloadTarget{
		{ID: "frontend", APIVersion: "apps/v1", Kind: "Deployment", Name: "frontend", Traits: []string{scalableTrait}},
		{ID: "cart", APIVersion: "apps/v1", Kind: "Deployment", Name: "cartservice", Traits: []string{scalableTrait}},
	}
	return input, application, binding
}

func planStep(t *testing.T, input stepInput, application applicationDeployment, binding targetBinding) domain.PlanStep {
	cluster := clusterConnection{APIVersion: artifactAPI, Kind: "ClusterConnection"}
	cluster.Spec.Server = application.Spec.ClusterServer
	cluster.Spec.Kubeconfig = "kubeconfig"
	return domain.PlanStep{Input: marshal(t, input), ResolvedInputs: map[string]domain.ResolvedArtifact{
		"cluster-connection":     {Value: marshal(t, cluster)},
		"application-deployment": {Value: marshal(t, application)},
		"target-binding":         {Value: marshal(t, binding)},
	}}
}

func cleanupStep(step domain.PlanStep) domain.PlanStep {
	step.Cleanup = true
	return step
}

// clusterRunner answers as a cluster without Cilium whose resources carry marker.
type clusterRunner struct {
	marker       string
	commands     []string
	lastManifest string
}

func (runner *clusterRunner) Run(_ context.Context, _ string, stdin []byte, args ...string) (string, error) {
	command := strings.Join(args, " ")
	runner.commands = append(runner.commands, command)
	if stdin != nil {
		runner.lastManifest = string(stdin)
	}
	switch {
	case strings.HasPrefix(command, "get endpointslices"):
		return `{"items":[{"endpoints":[{"addresses":["10.0.0.10"]}],"ports":[{"port":6443}]}]}`, nil
	case strings.HasPrefix(command, "get customresourcedefinition"):
		return "", nil
	case strings.HasPrefix(command, "get ") && strings.Contains(command, "jsonpath"):
		return runner.marker, nil
	}
	return "", nil
}

func (runner *clusterRunner) ran(command string) bool {
	for _, value := range runner.commands {
		if value == command {
			return true
		}
	}
	return false
}

func documents(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var objects []map[string]any
	for _, document := range strings.Split(string(raw), "\n---\n") {
		object := map[string]any{}
		if err := json.Unmarshal([]byte(document), &object); err != nil {
			t.Fatal(err)
		}
		objects = append(objects, object)
	}
	return objects
}

func marshal(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestTheControllerRunsInItsOwnUserNamespaceAndBoundsReplicas(t *testing.T) {
	input, application, binding := fixture()
	raw, err := resources(input, application, binding, network{API: []endpoint{{IP: "10.0.0.10", Port: 6443}}})
	if err != nil {
		t.Fatal(err)
	}
	objects := documents(t, raw)
	pod := kind(t, objects, "Deployment")["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	if pod["hostUsers"] != false || pod["enableServiceLinks"] != false {
		t.Fatalf("the controller shares the users of the node or sees the services: %v", pod)
	}
	if mounts := string(marshal(t, pod["containers"].([]any)[0].(map[string]any)["volumeMounts"])); !strings.Contains(mounts, `"mountPath":"/tmp"`) || !strings.Contains(mounts, `"mountPath":"/data"`) {
		t.Fatalf("the controller cannot write to /tmp and /data: %s", mounts)
	}
	rules := string(marshal(t, kind(t, objects, "ValidatingAdmissionPolicy")["spec"]))
	if !strings.Contains(rules, `variables.replicas \u003c= 100 ||`) {
		t.Fatalf("the replicas are not bounded by the ceiling: %s", rules)
	}
	// The maximum of the run is the autoscaler's to keep: it only raises the ceiling.
	for settings, expected := range map[Settings]int{{MaxReplicas: 10}: replicaCeiling, {}: replicaCeiling, {MaxReplicas: 500}: 500} {
		if limit := replicaLimit(settings); limit != expected {
			t.Fatalf("replicaLimit(%+v) = %d, want %d", settings, limit, expected)
		}
	}
}
