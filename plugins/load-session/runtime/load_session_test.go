package loadsession

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/externaldestination"
)

func TestLoadSessionStartStopResume(t *testing.T) {
	runner := &fakeRunner{namespaceMarker: "application-marker"}
	plugin := Plugin{Runner: runner}
	start := testStep(t, "start", 2)
	health, err := plugin.Precheck(context.Background(), start, discardLog)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("start precheck failed %#v %v", health, err)
	}
	started, err := plugin.Execute(context.Background(), start, discardLog)
	if err != nil {
		t.Fatal(err)
	}
	health, err = plugin.Verify(context.Background(), start, started, discardLog)
	if err != nil || health.Status != domain.HealthHealthy || runner.state.Spec.Replicas != 2 {
		t.Fatalf("start verify failed %#v %v", health, err)
	}

	stop := testStep(t, "stop", 1)
	health, err = plugin.Precheck(context.Background(), stop, discardLog)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("stop precheck failed %#v %v", health, err)
	}
	stopped, err := plugin.Execute(context.Background(), stop, discardLog)
	if err != nil {
		t.Fatal(err)
	}
	health, err = plugin.Verify(context.Background(), stop, stopped, discardLog)
	if err != nil || health.Status != domain.HealthHealthy || runner.state.Spec.Replicas != 0 {
		t.Fatalf("stop verify failed %#v %v", health, err)
	}

	resume := testStep(t, "resume", 3)
	health, err = plugin.Precheck(context.Background(), resume, discardLog)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("resume precheck failed %#v %v", health, err)
	}
	resumed, err := plugin.Execute(context.Background(), resume, discardLog)
	if err != nil {
		t.Fatal(err)
	}
	health, err = plugin.Verify(context.Background(), resume, resumed, discardLog)
	if err != nil || health.Status != domain.HealthHealthy || runner.state.Spec.Replicas != 3 {
		t.Fatalf("resume verify failed %#v %v", health, err)
	}
}

func TestLoadSessionRejectsInvalidTransition(t *testing.T) {
	runner := &fakeRunner{namespaceMarker: "application-marker", exists: true}
	runner.state.Metadata.Annotations = map[string]string{applicationOwnershipKey: "application-marker", loadProfileKey: "default-load"}
	runner.state.Spec.Replicas = 1
	health, err := (Plugin{Runner: runner}).Precheck(context.Background(), testStep(t, "resume", 1), discardLog)
	if err != nil || health.Status != domain.HealthUnhealthy {
		t.Fatalf("expected invalid transition %#v %v", health, err)
	}
}

func TestLoadManifestBuildsGenericLocustRuntime(t *testing.T) {
	profile := loadProfile{ID: "journey", Engine: "locust", RuntimeImage: "example.test/locust:1.0.0", Script: "from locust import HttpUser\n", Parameters: map[string]string{"tenant": "demo", "api_version": "v2"}, Workload: scenarioWorkload("journey")}
	manifest, err := loadManifest(profile, "owner", Spec{MaxUsers: 25, SpawnRate: 5, Steps: []LoadStep{{Type: "constant", DurationSeconds: 60, RPS: 20}}}, []loadTarget{{URL: "http://node-proxy:80/", Weight: 1}})
	if err != nil {
		t.Fatal(err)
	}
	value := string(manifest)
	if strings.Contains(value, "resources:") {
		t.Fatal("Locust must not receive implicit resource requests or limits")
	}
	for _, expected := range []string{"kind: ConfigMap", "kind: Deployment", "from locust import HttpUser", "--host", "http://node-proxy:80/", "kubephos.dev/role: management", "example.test/locust:1.0.0", "return 0, spawn_rate", "del name, value", "KUBEPHOS_PARAMETERS", "KUBEPHOS_PARAM_TENANT", "KUBEPHOS_PARAM_API_VERSION", "prometheus.io/scrape: \"true\"", "prometheus.io/path: /stats/prometheus", "prometheus.io/port: \"9646\"", "KUBEPHOS_LOAD_METRICS"} {
		if !strings.Contains(value, expected) {
			t.Fatalf("generated runtime is missing %q:\n%s", expected, value)
		}
	}
	if strings.Contains(locustWrapper, "\t") {
		t.Fatal("Locust wrapper must use consistent Python indentation")
	}
}

func TestResolveExternalLoadTargetWithoutKubernetesLookup(t *testing.T) {
	runner := rejectingRunner{}
	endpoint := serviceEndpoint{Protocol: "https", URL: "https://api.example.test/v1", External: true}
	targets, err := resolveLoadTargets(context.Background(), runner, "config", "experiment", endpoint, Spec{})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 1 || targets[0].URL != endpoint.URL || targets[0].Weight != 1 {
		t.Fatalf("unexpected external target %#v", targets)
	}
	_, err = resolveLoadTargets(context.Background(), runner, "config", "experiment", endpoint, Spec{GeographicSteps: []GeographicStep{{Type: "constant", DurationSeconds: 10, Weights: map[string]float64{"zone-a": 1}}}})
	if err == nil {
		t.Fatal("expected geographic workload to be rejected for an external destination")
	}
}

type rejectingRunner struct{}

func (rejectingRunner) Run(context.Context, string, []byte, ...string) (string, error) {
	return "", errors.New("Kubernetes lookup was not expected")
}

func TestResolveLoadTargetsUsesNodeProxyAndZoneWeights(t *testing.T) {
	runner := geographicRunner{}
	targets, err := resolveLoadTargets(context.Background(), runner, "config", "experiment", serviceEndpoint{Service: "node-proxy", Port: 80, Protocol: "http", Path: "/"}, Spec{GeographicSteps: []GeographicStep{{Type: "constant", DurationSeconds: 60, Weights: map[string]float64{"zone-a": 3, "zone-b": 1}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets) != 3 || targets[0].Zone != "zone-a" || targets[0].Weight != 1 || targets[2].Zone != "zone-b" || targets[2].Weight != 1 {
		t.Fatalf("unexpected geographic targets: %#v", targets)
	}
	for _, target := range targets {
		if !strings.Contains(target.URL, ":31234/") {
			t.Fatalf("target does not use the node proxy: %#v", target)
		}
	}
}

func TestLoadSessionCleanupRestoresState(t *testing.T) {
	runner := &fakeRunner{namespaceMarker: "application-marker"}
	plugin := Plugin{Runner: runner}
	start := testStep(t, "start", 2)
	if _, err := plugin.Execute(context.Background(), start, discardLog); err != nil {
		t.Fatal(err)
	}
	start.Cleanup = true
	if health, err := plugin.Precheck(context.Background(), start, discardLog); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("start cleanup precheck failed %#v %v", health, err)
	}
	if err := plugin.Cleanup(context.Background(), start, nil, discardLog); err != nil {
		t.Fatal(err)
	}
	if health, err := plugin.Verify(context.Background(), start, nil, discardLog); err != nil || health.Status != domain.HealthHealthy || runner.exists {
		t.Fatalf("start cleanup verify failed %#v %v", health, err)
	}

	if _, err := plugin.Execute(context.Background(), testStep(t, "start", 2), discardLog); err != nil {
		t.Fatal(err)
	}
	stop := testStep(t, "stop", 1)
	if _, err := plugin.Execute(context.Background(), stop, discardLog); err != nil {
		t.Fatal(err)
	}
	stop.Cleanup = true
	if health, err := plugin.Precheck(context.Background(), stop, discardLog); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("stop cleanup precheck failed %#v %v", health, err)
	}
	if err := plugin.Cleanup(context.Background(), stop, nil, discardLog); err != nil {
		t.Fatal(err)
	}
	if health, err := plugin.Verify(context.Background(), stop, nil, discardLog); err != nil || health.Status != domain.HealthHealthy || runner.state.Spec.Replicas != 2 {
		t.Fatalf("stop cleanup verify failed %#v %v", health, err)
	}
}

func testStep(t *testing.T, action string, replicas int) domain.PlanStep {
	t.Helper()
	spec := Spec{ClusterConnectionRef: "art_cluster", ApplicationDeploymentRef: "art_deployment", LoadScenarioSetRef: "art_scenarios", ScenarioID: "default-load", Action: action, Interactive: true, Replicas: replicas, MaxUsers: 20, SpawnRate: 2}
	raw, _ := json.Marshal(spec)
	plan, err := (Plugin{}).Plan(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	step := plan.Steps[0]
	step.ResolvedInputs = testArtifacts(t)
	return step
}

func testArtifacts(t *testing.T) map[string]domain.ResolvedArtifact {
	t.Helper()
	certificate := base64.StdEncoding.EncodeToString([]byte("certificate"))
	key := base64.StdEncoding.EncodeToString([]byte("private-key"))
	kubeconfig := "apiVersion: v1\nkind: Config\ncurrent-context: managed\nclusters:\n- name: managed\n  cluster:\n    server: https://10.10.0.10:6443\ncontexts:\n- name: managed\n  context:\n    cluster: managed\n    user: admin\nusers:\n- name: admin\n  user:\n    client-certificate-data: " + certificate + "\n    client-key-data: " + key + "\n"
	cluster, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "ClusterConnection", "metadata": map[string]string{"name": "development", "version": "v1.36.0+k3s1"}, "spec": map[string]string{"distribution": "k3s", "server": "https://10.10.0.10:6443", "kubeconfig": kubeconfig}})
	deployment, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "ApplicationDeployment", "metadata": map[string]string{"name": "kubephos-app-one", "version": "v1alpha1", "ownershipMarker": "application-marker"}, "spec": map[string]any{"applicationRef": "app:dev.example.app", "clusterServer": "https://10.10.0.10:6443", "namespace": "kubephos-app-one", "manifestDigest": "sha256:" + strings.Repeat("a", 64), "endpoints": []map[string]any{{"id": "frontend-http", "component": "frontend", "service": "frontend", "port": 80, "protocol": "http"}}}})
	script := "from locust import HttpUser\nclass User(HttpUser):\n    pass\n"
	scriptHash := sha256.Sum256([]byte(script))
	scenarios := []loadProfile{{ID: "default-load", Engine: "locust", TargetEndpoint: "frontend-http", RuntimeImage: "example.invalid/load:1.0.0", Script: script, ScriptDigest: "sha256:" + hex.EncodeToString(scriptHash[:])}}
	digest, err := digestJSON(scenarios)
	if err != nil {
		t.Fatal(err)
	}
	profileSet, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "LoadScenarioSet", "metadata": map[string]string{"applicationRef": "app:dev.example.app", "digest": digest}, "spec": map[string]any{"scenarios": scenarios}})
	return map[string]domain.ResolvedArtifact{"cluster-connection": {Value: cluster}, "application-deployment": {Value: deployment}, "load-scenario-set": {Value: profileSet}}
}

func discardLog(string, string) error { return nil }

type geographicRunner struct{}

func (geographicRunner) Run(_ context.Context, _ string, _ []byte, args ...string) (string, error) {
	command := strings.Join(args, " ")
	if strings.HasPrefix(command, "get service node-proxy ") {
		return `{"spec":{"ports":[{"port":80,"nodePort":31234}]}}`, nil
	}
	if strings.HasPrefix(command, "get nodes ") {
		return `{"items":[{"metadata":{"labels":{"topology.kubernetes.io/zone":"zone-a"}},"status":{"addresses":[{"type":"InternalIP","address":"10.0.0.11"}]}},{"metadata":{"labels":{"topology.kubernetes.io/zone":"zone-a"}},"status":{"addresses":[{"type":"InternalIP","address":"10.0.0.12"}]}},{"metadata":{"labels":{"topology.kubernetes.io/zone":"zone-b"}},"status":{"addresses":[{"type":"InternalIP","address":"10.0.0.21"}]}}]}`, nil
	}
	return "", errors.New("unexpected command: " + command)
}

type fakeRunner struct {
	namespaceMarker  string
	namespacePresent bool
	exists           bool
	state            workloadState
	workers          int
	startClock       string
	// summaries are served per pod by the wrapper's /stats/summary; a missing pod fails.
	summaries map[string]string
	commands  []string
	// taskPlan is served as the wrapper's task plan file; planMisses fail first reads.
	taskPlan   string
	planMisses int
}

var fakeStartPattern = regexp.MustCompile(`printf '%s' (\d+) > /tmp/kubephos-start`)

func fakePodName(index int) string { return "kubephos-load-default-load-" + strconv.Itoa(index) }

func (runner *fakeRunner) Run(_ context.Context, _ string, stdin []byte, args ...string) (string, error) {
	command := strings.Join(args, " ")
	runner.commands = append(runner.commands, command)
	if command == "get --raw=/readyz" {
		return "ok", nil
	}
	if strings.HasPrefix(command, "auth can-i") {
		return "yes\n", nil
	}
	if strings.HasPrefix(command, "get namespace ") {
		if strings.HasSuffix(command, "-o name") {
			if runner.namespacePresent || runner.namespaceMarker != "" {
				return "namespace/kubephos-app-one", nil
			}
			return "", nil
		}
		return runner.namespaceMarker, nil
	}
	if strings.HasPrefix(command, "get deployment/kubephos-load-default-load ") {
		if !runner.exists {
			return "", nil
		}
		value, _ := json.Marshal(runner.state)
		return string(value), nil
	}
	if strings.HasPrefix(command, "apply --dry-run=server") {
		return "accepted", nil
	}
	if strings.HasPrefix(command, "get endpoints frontend ") {
		return "10.42.0.12", nil
	}
	if strings.HasPrefix(command, "apply --namespace ") {
		var resource map[string]any
		if err := yaml.Unmarshal(stdin, &resource); err != nil {
			return "", err
		}
		metadata, _ := resource["metadata"].(map[string]any)
		annotations, _ := metadata["annotations"].(map[string]any)
		runner.exists = true
		runner.state.Metadata.Annotations = map[string]string{applicationOwnershipKey: annotations[applicationOwnershipKey].(string), loadProfileKey: annotations[loadProfileKey].(string)}
		runner.state.Spec.Replicas = 1
		runner.workers = manifestWorkers(string(stdin))
		return "created", nil
	}
	if strings.HasPrefix(command, "set env deployment/kubephos-load-default-load ") {
		runner.workers, runner.startClock = -1, ""
		for _, arg := range args {
			if value, found := strings.CutPrefix(arg, loadWorkersEnv+"="); found {
				workers, err := strconv.Atoi(value)
				if err != nil {
					return "", errors.New("invalid worker environment")
				}
				runner.workers = workers
			}
			if value, found := strings.CutPrefix(arg, startClockEnv+"="); found {
				runner.startClock = value
			}
		}
		if runner.workers < 1 {
			return "", errors.New("invalid worker environment")
		}
		return "updated", nil
	}
	if strings.HasPrefix(command, "scale deployment/kubephos-load-default-load ") {
		value, err := strconv.Atoi(args[len(args)-1])
		if err != nil {
			return "", err
		}
		runner.state.Spec.Replicas = value
		runner.state.Status.ReadyReplicas = value
		return "scaled", nil
	}
	if strings.HasPrefix(command, "annotate deployment/kubephos-load-default-load ") {
		parts := strings.Split(args[4], "=")
		if len(parts) != 2 {
			return "", errors.New("invalid annotation")
		}
		if runner.state.Metadata.Annotations == nil {
			runner.state.Metadata.Annotations = map[string]string{}
		}
		runner.state.Metadata.Annotations[parts[0]] = parts[1]
		return "annotated", nil
	}
	if strings.HasPrefix(command, "rollout status deployment/kubephos-load-default-load ") {
		runner.state.Status.ReadyReplicas = runner.state.Spec.Replicas
		return "ready", nil
	}
	if strings.HasPrefix(command, "get pods ") && strings.HasSuffix(command, "-o json") {
		items := []string{}
		for index := 0; index < runner.state.Spec.Replicas; index++ {
			items = append(items, `{"metadata":{"name":"`+fakePodName(index)+`"},"status":{"phase":"Running","containerStatuses":[{"name":"locust","ready":true,"restartCount":0,"state":{"running":{}}}]}}`)
		}
		return `{"items":[` + strings.Join(items, ",") + `]}`, nil
	}
	if strings.HasPrefix(command, "get pods ") {
		if runner.state.Spec.Replicas == 0 {
			return "", nil
		}
		return "pod/kubephos-load-default-load-one", nil
	}
	if strings.HasPrefix(command, "exec -n kubephos-app-one ") && strings.Contains(command, " -c locust -- /bin/sh -ec ") {
		match := fakeStartPattern.FindStringSubmatch(command)
		if match == nil {
			return "", errors.New("start clock missing")
		}
		return match[1] + " " + strconv.FormatInt(time.Now().Unix(), 10) + "\n", nil
	}
	if strings.HasPrefix(command, "exec -n kubephos-app-one ") && strings.Contains(command, " -c locust -- python3 -c ") {
		if summary, ok := runner.summaries[args[3]]; ok {
			return summary, nil
		}
		return "", errors.New("container exec failed")
	}
	if strings.HasPrefix(command, "exec -n kubephos-app-one ") && strings.HasSuffix(command, " -c locust -- cat "+taskPlanFile) {
		if runner.planMisses > 0 || runner.taskPlan == "" {
			runner.planMisses--
			return "", errors.New("cat: no such file")
		}
		return runner.taskPlan, nil
	}
	if strings.HasPrefix(command, "get --raw=/api/v1/namespaces/kubephos-app-one/pods/") {
		return "", errors.New("proxy unavailable")
	}
	if strings.HasPrefix(command, "delete deployment/kubephos-load-default-load ") {
		runner.exists = false
		return "deleted", nil
	}
	return "", errors.New("unexpected command: " + command)
}

func TestNativeRedisLoadSkipsEnvoyAndExposesMetrics(t *testing.T) {
	profile := loadProfile{ID: "redis", Engine: "locust", RuntimeImage: "locustio/locust:2.42.6", Script: "from locust import User\n", Workload: scenarioWorkload("redis")}
	manifest, err := loadManifest(profile, "owner", Spec{MaxUsers: 50, SpawnRate: 10, Steps: []LoadStep{{Type: "constant", DurationSeconds: 60, RPS: 100}}}, []loadTarget{{URL: "tcp://redis:6379/", Weight: 1}})
	if err != nil {
		t.Fatal(err)
	}
	value := string(manifest)
	for _, expected := range []string{"sidecar.istio.io/inject: \"false\"", "prometheus.io/scrape: \"true\"", "prometheus.io/path: /stats/prometheus", "prometheus.io/port: \"9646\"", "name: KUBEPHOS_LOAD_METRICS", "kubephos_wait_for_request_slot", "kubephos_load_duration_milliseconds_bucket"} {
		if !strings.Contains(value, expected) {
			t.Fatalf("native runtime missing %s", expected)
		}
	}
	targets, err := resolveLoadTargets(context.Background(), rejectingRunner{}, "config", "namespace", serviceEndpoint{Service: "redis", Port: 6379, Protocol: "tcp"}, Spec{})
	if err != nil || len(targets) != 1 || targets[0].URL != "tcp://redis:6379/" {
		t.Fatalf("incorrect native target: %v %v", targets, err)
	}
	_, err = resolveLoadTargets(context.Background(), rejectingRunner{}, "config", "namespace", serviceEndpoint{Service: "redis", Port: 6379, Protocol: "tcp"}, Spec{GeographicSteps: []GeographicStep{{Type: "constant", DurationSeconds: 1}}})
	if err == nil {
		t.Fatal("native requests cannot use HTTP geographic proxies")
	}
}

func TestExternalEndpointDistributionUsesLabelsWithoutNodeLookup(t *testing.T) {
	endpoint := serviceEndpoint{External: true, URL: "https://west.example", Targets: []externaldestination.Endpoint{{Label: "West", URL: "https://west.example"}, {Label: "East", URL: "https://east.example"}}}
	spec := Spec{GeographicSteps: []GeographicStep{{Type: "constant", DurationSeconds: 60, Weights: map[string]float64{"West": 3, "East": 1}}, {Type: "linear", DurationSeconds: 60, StartWeights: map[string]float64{"West": 1, "East": 0}, EndWeights: map[string]float64{"West": 0, "East": 1}}}}
	targets, err := resolveLoadTargets(context.Background(), rejectingRunner{}, "config", "load", endpoint, spec)
	if err != nil || len(targets) != 2 || targets[0].Zone != "West" || targets[1].URL != "https://east.example" {
		t.Fatalf("external distribution: %#v %v", targets, err)
	}
	spec.GeographicSteps[0].Weights["missing"] = 1
	if _, err := resolveLoadTargets(context.Background(), rejectingRunner{}, "config", "load", endpoint, spec); err == nil {
		t.Fatal("unknown endpoint accepted")
	}
}

func TestCleanupAfterNamespaceDeletionIsIdempotent(t *testing.T) {
	for _, action := range []string{"start", "stop", "resume"} {
		t.Run(action, func(t *testing.T) {
			runner := &fakeRunner{}
			plugin := Plugin{Runner: runner}
			step := testStep(t, action, 1)
			step.Cleanup = true
			health, err := plugin.Precheck(context.Background(), step, discardLog)
			if err != nil || health.Status != domain.HealthHealthy {
				t.Fatalf("precheck: %#v %v", health, err)
			}
			if err := plugin.Cleanup(context.Background(), step, nil, discardLog); err != nil {
				t.Fatal(err)
			}
			health, err = plugin.Verify(context.Background(), step, nil, discardLog)
			if err != nil || health.Status != domain.HealthHealthy {
				t.Fatalf("verify: %#v %v", health, err)
			}
			for _, cmd := range runner.commands {
				if strings.HasPrefix(cmd, "delete ") || strings.HasPrefix(cmd, "scale ") || strings.HasPrefix(cmd, "apply ") {
					t.Fatalf("mutation after namespace deletion: %s", cmd)
				}
			}
		})
	}
}
func TestCleanupDoesNotTreatForeignNamespaceAsAbsent(t *testing.T) {
	for _, marker := range []string{"", "another-owner"} {
		runner := &fakeRunner{namespaceMarker: marker, namespacePresent: true}
		step := testStep(t, "start", 1)
		step.Cleanup = true
		health, err := (Plugin{Runner: runner}).Precheck(context.Background(), step, discardLog)
		if err != nil || health.Status != domain.HealthUnhealthy {
			t.Fatalf("foreign namespace accepted: %#v %v", health, err)
		}
	}
}

type unavailableNamespaceRunner struct{ *fakeRunner }

func (runner unavailableNamespaceRunner) Run(ctx context.Context, config string, stdin []byte, args ...string) (string, error) {
	if strings.HasPrefix(strings.Join(args, " "), "get namespace ") && strings.HasSuffix(strings.Join(args, " "), "-o name") {
		return "", errors.New("connection refused")
	}
	return runner.fakeRunner.Run(ctx, config, stdin, args...)
}
func TestCleanupDoesNotMistakeNetworkFailureForNamespaceAbsence(t *testing.T) {
	plugin := Plugin{Runner: unavailableNamespaceRunner{&fakeRunner{}}}
	step := testStep(t, "start", 1)
	step.Cleanup = true
	health, err := plugin.Precheck(context.Background(), step, discardLog)
	if err != nil || health.Status != domain.HealthUnhealthy {
		t.Fatalf("unavailable API treated as absent namespace: %#v %v", health, err)
	}
	if err := plugin.Cleanup(context.Background(), step, nil, discardLog); err == nil {
		t.Fatal("cleanup hid network error")
	}
	health, err = plugin.Verify(context.Background(), step, nil, discardLog)
	if err != nil || health.Status != domain.HealthUnhealthy {
		t.Fatalf("verification hid network error: %#v %v", health, err)
	}
}
