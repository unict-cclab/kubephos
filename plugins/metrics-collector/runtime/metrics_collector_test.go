package metricscollector

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/domain"
)

func TestCollectorPrecheckExecuteAndVerify(t *testing.T) {
	now := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	runner := &fakeRunner{now: now}
	plugin := Plugin{Runner: runner, Clock: func() time.Time { return now }}
	step := testStep(t)
	health, err := plugin.Precheck(context.Background(), step, discardLog)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("precheck failed %#v %v", health, err)
	}
	raw, err := plugin.Execute(context.Background(), step, discardLog)
	if err != nil {
		t.Fatal(err)
	}
	health, err = plugin.Verify(context.Background(), step, raw, discardLog)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify failed %#v %v", health, err)
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	// 33 queried metrics (13 Locust, 6 Istio, 1 nginx, 10 resource, 3 network),
	// the configured load and the SLO: two samples each, five configured samples.
	if value.Dataset.Spec.Summary.Metrics != 35 || value.Dataset.Spec.Summary.Series != 35 || value.Dataset.Spec.Summary.Samples != 73 {
		t.Fatalf("unexpected dataset summary %#v", value.Dataset.Spec.Summary)
	}
	if value.Dataset.Spec.SLOMilliseconds != 250 {
		t.Fatalf("unexpected response time objective %d", value.Dataset.Spec.SLOMilliseconds)
	}
	if runner.maximumConcurrency() < 2 {
		t.Fatal("expected concurrent metrics queries")
	}
}

func TestCollectorRejectsCrossClusterCapabilityBeforeQuery(t *testing.T) {
	step := testStep(t)
	var capability observabilityCapability
	if err := json.Unmarshal(step.ResolvedInputs["observability-capability"].Value, &capability); err != nil {
		t.Fatal(err)
	}
	capability.Spec.ClusterServer = "https://10.10.0.20:6443"
	value, _ := json.Marshal(capability)
	step.ResolvedInputs["observability-capability"] = domain.ResolvedArtifact{Value: value}
	runner := &fakeRunner{}
	health, err := (Plugin{Runner: runner}).Precheck(context.Background(), step, discardLog)
	if err != nil || health.Status != domain.HealthUnhealthy || runner.callCount() != 0 {
		t.Fatalf("expected artifact rejection before external calls %#v %v", health, err)
	}
}

func TestDecodeMatrixRejectsUnorderedSamples(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	end := time.Unix(200, 0).UTC()
	raw := `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"pod":"one"},"values":[[150,"1"],[140,"2"]]}]}}`
	if _, err := decodeMatrix(raw, metricDefinition{ID: "cpu.cores", Unit: "cores"}, start, end); err == nil {
		t.Fatal("expected unordered samples to fail")
	}
}

func testStep(t *testing.T) domain.PlanStep {
	t.Helper()
	spec := Spec{ClusterConnectionRef: "art_cluster", ApplicationDeploymentRef: "art_deployment", ObservabilityCapabilityRef: "art_observability", LoadSessionRef: "art_load", Window: "5m", Resolution: "15s", SLOMilliseconds: 250}
	raw, _ := json.Marshal(spec)
	plan, err := (Plugin{}).Plan(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	step := plan.Steps[0]
	step.ResolvedInputs = testArtifacts()
	return step
}

func TestCollectorOmitsSLOMetricsWhenObjectiveIsNotConfigured(t *testing.T) {
	now := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	runner := &fakeRunner{now: now}
	plugin := Plugin{Runner: runner, Clock: func() time.Time { return now }}
	step := testStep(t)
	var spec Spec
	if err := json.Unmarshal(step.Input, &spec); err != nil {
		t.Fatal(err)
	}
	spec.SLOMilliseconds = 0
	step.Input, _ = json.Marshal(spec)
	raw, err := plugin.Execute(context.Background(), step, discardLog)
	if err != nil {
		t.Fatal(err)
	}
	health, err := plugin.Verify(context.Background(), step, raw, discardLog)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify failed %#v %v", health, err)
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	if value.Dataset.Spec.SLOMilliseconds != 0 || value.Dataset.Spec.Summary.Metrics != 33 {
		t.Fatalf("unexpected dataset without SLO %#v", value.Dataset.Spec)
	}
	for _, series := range value.Dataset.Spec.Series {
		if series.Metric == "load.slo_violation_percentage" || series.Metric == slowRequestsMetric {
			t.Fatal("dataset unexpectedly contains SLO violation metrics")
		}
	}
	if strings.Contains(string(raw), `"sloMilliseconds"`) {
		t.Fatal("disabled SLO should be omitted from the dataset contract")
	}
}

func testArtifacts() map[string]domain.ResolvedArtifact {
	certificate := base64.StdEncoding.EncodeToString([]byte("certificate"))
	key := base64.StdEncoding.EncodeToString([]byte("private-key"))
	kubeconfig := "apiVersion: v1\nkind: Config\ncurrent-context: managed\nclusters:\n- name: managed\n  cluster:\n    server: https://10.10.0.10:6443\ncontexts:\n- name: managed\n  context:\n    cluster: managed\n    user: admin\nusers:\n- name: admin\n  user:\n    client-certificate-data: " + certificate + "\n    client-key-data: " + key + "\n"
	cluster, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "ClusterConnection", "metadata": map[string]string{"name": "development", "version": "v1.36.0+k3s1"}, "spec": map[string]string{"distribution": "k3s", "server": "https://10.10.0.10:6443", "kubeconfig": kubeconfig}})
	deployment, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "ApplicationDeployment", "metadata": map[string]string{"name": "kubephos-app-one", "version": "v1alpha1", "ownershipMarker": "application-marker"}, "spec": map[string]any{"applicationRef": "app:dev.example.app", "clusterServer": "https://10.10.0.10:6443", "namespace": "kubephos-app-one", "workloads": []map[string]any{{"name": "gateway", "traits": []string{"traffic-entrypoint"}}}}})
	capability, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "ObservabilityCapability", "metadata": map[string]string{"name": "managed-observability", "version": "86.0.0"}, "spec": map[string]any{"clusterServer": "https://10.10.0.10:6443", "namespace": "kubephos-observability", "scrapeInterval": "15s", "retention": "7d", "metricsAPI": "prometheus-v1", "endpoints": []map[string]any{{"name": "prometheus", "serviceName": "kubephos-prometheus", "port": 9090, "scheme": "http"}}}})
	started := time.Date(2026, 9, 10, 9, 59, 0, 0, time.UTC)
	completed := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	load, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "LoadSession", "metadata": map[string]string{"name": "kubephos-app-one/journey", "version": "v1alpha1"}, "spec": map[string]any{"applicationRef": "app:dev.example.app", "clusterServer": "https://10.10.0.10:6443", "namespace": "kubephos-app-one", "scenarioId": "journey", "state": "completed", "durationSeconds": 60, "startedAt": started, "completedAt": completed, "steps": []map[string]any{{"type": "constant", "durationSeconds": 60, "rps": 20}}}})
	return map[string]domain.ResolvedArtifact{"cluster-connection": {Value: cluster}, "application-deployment": {Value: deployment}, "observability-capability": {Value: capability}, "load-session": {Value: load}}
}

func TestConfiguredLoadSeriesPreservesTimeline(t *testing.T) {
	start := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Second)
	var value loadSession
	value.Spec.ScenarioID = "journey"
	value.Spec.Steps = append(value.Spec.Steps,
		loadStep{Type: "constant", DurationSeconds: 15, RPS: 10},
		loadStep{Type: "constant", DurationSeconds: 15, RPS: 30},
	)
	series := configuredLoadSeries(value, start, end, 15*time.Second)
	// The sample at completedAt still belongs to the last step (it used to read 0).
	if len(series.Points) != 3 || series.Points[0].Value != 10 || series.Points[1].Value != 30 || series.Points[2].Value != 30 {
		t.Fatalf("unexpected configured load series %#v", series.Points)
	}
}

func TestConfiguredLoadSeriesDoesNotAliasSinusoidalProfile(t *testing.T) {
	start := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Second)
	var value loadSession
	value.Spec.ScenarioID = "journey"
	value.Spec.Steps = append(value.Spec.Steps, loadStep{Type: "sinusoidal", DurationSeconds: 30, BaselineRPS: 15, AmplitudeRPS: 5, PeriodSeconds: 30})
	series := configuredLoadSeries(value, start, end, 15*time.Second)
	values := make([]float64, 0, len(series.Points))
	for _, point := range series.Points {
		values = append(values, point.Value)
	}
	if len(values) != 31 || slices.Max(values) < 19.8 || slices.Min(values) > 10.2 {
		t.Fatalf("sinusoidal input was aliased: %#v", values)
	}
}

func TestLoadMetricsUseLocustClient(t *testing.T) {
	definitions := metricDefinitions("experiment", "^(?:gateway)$")
	for _, definition := range definitions {
		if !strings.HasPrefix(definition.ID, "load.") {
			continue
		}
		if !strings.Contains(definition.Query, "kubephos_load_") || !strings.Contains(definition.Query, `namespace="experiment"`) || strings.Contains(definition.Query, "istio_") {
			t.Fatalf("load query must use the Locust client: %s", definition.Query)
		}
	}
}

func TestApplicationMetricsRemainSeparatedByDestinationWorkload(t *testing.T) {
	definitions := metricDefinitions("experiment", "^(?:gateway)$")
	for _, definition := range definitions {
		if !strings.HasPrefix(definition.ID, "application.") {
			continue
		}
		if !strings.Contains(definition.Query, serviceReporter) || !strings.Contains(definition.Query, `destination_workload_namespace="experiment"`) || !strings.Contains(definition.Query, "destination_workload") {
			t.Fatalf("application query must retain the destination workload label: %s", definition.Query)
		}
	}
}

func TestExternalDeploymentOmitsDestinationApplicationMetrics(t *testing.T) {
	var deployment applicationDeployment
	deployment.Spec.External = true
	definitions := deploymentMetricDefinitions(deployment)
	if len(definitions) == 0 {
		t.Fatal("expected load-driver metrics for an external destination")
	}
	for _, definition := range definitions {
		if strings.HasPrefix(definition.ID, "application.") {
			t.Fatalf("external destination unexpectedly includes per-service metric %q", definition.ID)
		}
	}
}

func TestSLOViolationSeriesMarksOnlyExceededWindows(t *testing.T) {
	start := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	response := metricSeries{Points: []metricPoint{{Timestamp: start, Value: 200}, {Timestamp: start.Add(time.Minute), Value: 251}, {Timestamp: start.Add(2 * time.Minute), Value: 250}}}
	series := sloViolationSeries(response, 250)
	if series.Metric != "load.slo_violation_percentage" || series.Unit != "percent" || len(series.Points) != 3 || series.Points[0].Value != 0 || series.Points[1].Value != 100 || series.Points[2].Value != 0 {
		t.Fatalf("unexpected SLO violation series %#v", series)
	}
}

func TestTrafficEntryPointMatcherUsesApplicationContract(t *testing.T) {
	var deployment applicationDeployment
	deployment.Spec.Workloads = append(deployment.Spec.Workloads,
		struct {
			Name   string   `json:"name"`
			Traits []string `json:"traits"`
		}{Name: "node.proxy", Traits: []string{"traffic-entrypoint"}},
		struct {
			Name   string   `json:"name"`
			Traits []string `json:"traits"`
		}{Name: "frontend", Traits: []string{"scalable"}},
	)
	if matcher := trafficEntryPointMatcher(deployment); matcher != `^(?:node\.proxy)$` {
		t.Fatalf("unexpected matcher %q", matcher)
	}
}

func TestDecodeMatrixSkipsPrometheusWarmupNaN(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	end := time.Unix(130, 0).UTC()
	raw := `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{},"values":[[100,"NaN"],[115,"12.5"]]}]}}`
	series, err := decodeMatrix(raw, metricDefinition{ID: "load.p95_response_time", Unit: "milliseconds", Aggregation: "mean"}, start, end)
	if err != nil || len(series) != 1 || len(series[0].Points) != 1 || series[0].Points[0].Value != 12.5 {
		t.Fatalf("unexpected decoded series %#v: %v", series, err)
	}
}

func discardLog(string, string) error { return nil }

type fakeRunner struct {
	// override answers a command first when it reports handled; query is the
	// decoded PromQL of Prometheus API calls.
	override  func(command, query string) (response string, handled bool, err error)
	now       time.Time
	mu        sync.Mutex
	calls     int
	active    int
	maxActive int
}

func (runner *fakeRunner) Run(ctx context.Context, _ string, args ...string) (string, error) {
	command := strings.Join(args, " ")
	runner.mu.Lock()
	runner.calls++
	runner.mu.Unlock()
	if runner.override != nil {
		query := ""
		if parsed, err := url.Parse(strings.TrimPrefix(args[len(args)-1], "--raw=")); err == nil {
			query = parsed.Query().Get("query")
		}
		if response, handled, err := runner.override(command, query); handled {
			return response, err
		}
	}
	if command == "get --raw=/readyz" {
		return "ok", nil
	}
	if strings.HasPrefix(command, "auth can-i get services/proxy ") {
		return "yes\n", nil
	}
	if strings.HasPrefix(command, "get namespace kubephos-app-one ") {
		return "application-marker", nil
	}
	if strings.HasSuffix(command, "/-/ready") {
		return "Prometheus Server is Ready.\n", nil
	}
	if strings.Contains(command, "/api/v1/query?query=vector%281%29") {
		return `{"status":"success","data":{"resultType":"vector","result":[]}}`, nil
	}
	if !strings.Contains(command, "/api/v1/query_range?") {
		return "", errors.New("unexpected command: " + command)
	}
	runner.mu.Lock()
	runner.active++
	if runner.active > runner.maxActive {
		runner.maxActive = runner.active
	}
	runner.mu.Unlock()
	select {
	case <-time.After(10 * time.Millisecond):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	runner.mu.Lock()
	runner.active--
	runner.mu.Unlock()
	argument := strings.TrimPrefix(args[len(args)-1], "--raw=")
	parsed, err := url.Parse(argument)
	if err != nil {
		return "", err
	}
	query := parsed.Query().Get("query")
	labels := map[string]string{"pod": "one"}
	if strings.Contains(query, "deployment") {
		labels = map[string]string{"deployment": "frontend"}
	}
	start := runner.now.Add(-time.Minute).Unix()
	end := runner.now.Unix()
	response := map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": []map[string]any{{"metric": labels, "values": [][]any{{start, "1"}, {end, strconv.Itoa(len(query))}}}}}}
	value, _ := json.Marshal(response)
	return string(value), nil
}

func (runner *fakeRunner) maximumConcurrency() int {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	return runner.maxActive
}

func (runner *fakeRunner) callCount() int {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	return runner.calls
}

func TestNativeRedisMetricsDoNotDependOnIstio(t *testing.T) {
	var deployment applicationDeployment
	if err := json.Unmarshal([]byte(`{"spec":{"namespace":"redis-experiment","endpoints":[{"protocol":"tcp"}]}}`), &deployment); err != nil {
		t.Fatal(err)
	}
	definitions := deploymentMetricDefinitions(deployment)
	seen := map[string]bool{}
	for _, definition := range definitions {
		seen[definition.ID] = true
		if strings.Contains(definition.Query, "istio_") {
			t.Fatalf("native metric depends on Envoy: %s", definition.Query)
		}
		if strings.HasPrefix(definition.ID, "load.") || strings.HasPrefix(definition.ID, "redis.") {
			if !strings.Contains(definition.Query, `namespace="redis-experiment"`) || !strings.Contains(definition.Query, "kubephos_load_") {
				t.Fatalf("native metric is not isolated: %s", definition.Query)
			}
		}
		if definition.ID == "deployment.ready_replicas" && !strings.Contains(definition.Query, "kube_statefulset_status_replicas_ready") {
			t.Fatal("Redis readiness must use StatefulSets")
		}
	}
	for _, metric := range []string{"load.successful_rps", "load.failed_rps", "load.failure_percentage", "load.p95_response_time", "redis.operation_rps", "redis.operation_p95_response_time", "cpu.cores", "memory.working_set"} {
		if !seen[metric] {
			t.Fatalf("missing %s", metric)
		}
	}
}

func TestNativeCollectorProducesVerifiedDatasetAndSLO(t *testing.T) {
	now := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	runner := &fakeRunner{now: now}
	plugin := Plugin{Runner: runner, Clock: func() time.Time { return now }}
	step := testStep(t)
	var deployment map[string]any
	if err := json.Unmarshal(step.ResolvedInputs["application-deployment"].Value, &deployment); err != nil {
		t.Fatal(err)
	}
	spec := deployment["spec"].(map[string]any)
	spec["endpoints"] = []any{map[string]any{"protocol": "tcp"}}
	spec["workloads"] = []any{map[string]any{"name": "redis-primary-1", "traits": []any{"schedulable"}}}
	raw, _ := json.Marshal(deployment)
	step.ResolvedInputs["application-deployment"] = domain.ResolvedArtifact{Value: raw}
	if health, err := plugin.Precheck(context.Background(), step, discardLog); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("native precheck: %+v %v", health, err)
	}
	result, err := plugin.Execute(context.Background(), step, discardLog)
	if err != nil {
		t.Fatal(err)
	}
	if health, err := plugin.Verify(context.Background(), step, result, discardLog); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("native dataset: %+v %v", health, err)
	}
	if !strings.Contains(string(result), "redis.operation_rps") || !strings.Contains(string(result), "load.slo_violation_percentage") {
		t.Fatal("native operation/SLO series missing")
	}
}

func TestEndToEndMetricsAlwaysUseLocustAndKeepServiceMetricsOnIstio(t *testing.T) {
	for _, definitions := range [][]metricDefinition{metricDefinitions("run", "gateway"), nativeMetricDefinitions("run")} {
		loadMetrics := 0
		for _, definition := range definitions {
			if strings.HasPrefix(definition.ID, "load.") {
				loadMetrics++
				if !strings.Contains(definition.Query, "kubephos_load_") || strings.Contains(definition.Query, "istio_") || !strings.Contains(definition.Query, `namespace="run"`) || strings.Contains(definition.Query, "rate(") && !strings.Contains(definition.Query, rateWindowRange) || definition.Source != sourceLocust || definition.Vantage != vantageClient {
					t.Fatalf("end-to-end metric is not client-side and isolated: %+v", definition)
				}
			}
			if strings.HasPrefix(definition.ID, "application.") && !strings.Contains(definition.Query, serviceReporter) {
				t.Fatalf("service metric lost destination measurement: %+v", definition)
			}
		}
		if loadMetrics != 12 {
			t.Fatalf("expected twelve Locust end-to-end metrics, got %d", loadMetrics)
		}
	}
}

// The configuration editor saves sinusoidal steps as a range without baseline or amplitude.
func TestConfiguredLoadSeriesReadsSinusoidalRange(t *testing.T) {
	start := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	var value loadSession
	if err := json.Unmarshal([]byte(`{"spec":{"scenarioId":"journey","steps":[{"type":"sinusoidal","durationSeconds":30,"minRps":50,"maxRps":150,"periodSeconds":30,"phaseSeconds":0}]}}`), &value); err != nil {
		t.Fatal(err)
	}
	series := configuredLoadSeries(value, start, start.Add(30*time.Second), 15*time.Second)
	values := make([]float64, 0, len(series.Points))
	for _, point := range series.Points {
		values = append(values, point.Value)
	}
	if math.Abs(values[0]-100) > 1e-9 || slices.Max(values) < 149 || slices.Min(values) > 51 {
		t.Fatalf("a sinusoidal range must oscillate between 50 and 150 around 100, got %v", values)
	}
}

// The Locust load generator ("kubephos-load-<scenario>") shares the application
// namespace and must not be counted as application resources.
func applicationResourceQueries(namespace string) map[string]string {
	selector := `namespace="` + namespace + `"`
	return map[string]string{
		"cpu.cores":                 `sum by (pod) (rate(container_cpu_usage_seconds_total{` + selector + `,container!="",container!="POD",pod!~"kubephos-pod-scheduling-.*|kubephos-load-.*"}[1m]))`,
		"memory.working_set":        `sum by (pod) (container_memory_working_set_bytes{` + selector + `,container!="",container!="POD",pod!~"kubephos-pod-scheduling-.*|kubephos-load-.*"})`,
		"pod.restarts":              `sum by (pod) (kube_pod_container_status_restarts_total{` + selector + `,pod!~"kubephos-pod-scheduling-.*|kubephos-load-.*"})`,
		"deployment.ready_replicas": `max by (deployment) (kube_deployment_status_replicas_ready{` + selector + `,deployment!~"kubephos-pod-scheduling|kubephos-load-.*"})`,
	}
}

func assertApplicationResourceQueries(t *testing.T, name string, definitions []metricDefinition, expected map[string]string) {
	t.Helper()
	found := map[string]bool{}
	for _, definition := range applyRateWindow(definitions, time.Minute) {
		want, ok := expected[definition.ID]
		if !ok {
			continue
		}
		found[definition.ID] = true
		if definition.Query != want {
			t.Fatalf("%s %s query:\n got: %s\nwant: %s", name, definition.ID, definition.Query, want)
		}
	}
	for id := range expected {
		if !found[id] {
			t.Fatalf("%s is missing %s", name, id)
		}
	}
}

func TestApplicationResourceMetricsExcludeLoadGenerator(t *testing.T) {
	istio := applicationDeployment{}
	istio.Spec.Namespace = "experiment"
	assertApplicationResourceQueries(t, "istio", deploymentMetricDefinitions(istio), applicationResourceQueries("experiment"))

	native := istio
	native.Spec.Endpoints = []struct {
		Protocol string `json:"protocol"`
	}{{Protocol: "tcp"}}
	nativeQueries := applicationResourceQueries("experiment")
	// Native TCP applications run as StatefulSets; Locust is a Deployment.
	nativeQueries["deployment.ready_replicas"] = `max by (statefulset) (kube_statefulset_status_replicas_ready{namespace="experiment"})`
	assertApplicationResourceQueries(t, "native", deploymentMetricDefinitions(native), nativeQueries)

	cilium := istio
	cilium.Spec.Networking = "cilium"
	cilium.Spec.ClusterName = "cluster-a"
	assertApplicationResourceQueries(t, "cilium", deploymentMetricDefinitions(cilium), applicationResourceQueries("experiment"))
	assertApplicationResourceQueries(t, "cilium peer", ciliumMetricDefinitions(cilium, true), applicationResourceQueries("experiment"))
	ciliumNative := cilium
	ciliumNative.Spec.Endpoints = native.Spec.Endpoints
	assertApplicationResourceQueries(t, "cilium native", deploymentMetricDefinitions(ciliumNative), nativeQueries)

	for name, deployment := range map[string]applicationDeployment{"istio": istio, "native": native, "cilium": cilium, "cilium native": ciliumNative} {
		for _, definition := range deploymentMetricDefinitions(deployment) {
			if strings.HasPrefix(definition.ID, "load.") || strings.HasPrefix(definition.ID, "redis.") {
				// Locust's own client metrics are the end-to-end measurement.
				continue
			}
			if strings.Contains(definition.Query, "namespace=") && !strings.Contains(definition.Query, "statefulset") && !strings.Contains(definition.Query, "daemonset") && !strings.Contains(definition.Query, "destination_workload_namespace=") && !strings.Contains(definition.Query, "kubephos-load-.*") {
				t.Fatalf("%s %s counts the load generator: %s", name, definition.ID, definition.Query)
			}
		}
	}
}

// An external destination's namespace contains only the Locust driver.
func TestExternalDeploymentResourceMetricsKeepLocustDriver(t *testing.T) {
	var deployment applicationDeployment
	deployment.Spec.Namespace = "kubephos-load-run"
	deployment.Spec.External = true
	for _, definition := range deploymentMetricDefinitions(deployment) {
		if strings.Contains(definition.Query, "kubephos-load-.*") {
			t.Fatalf("external %s would return no series: %s", definition.ID, definition.Query)
		}
		if definition.ID == "deployment.ready_replicas" && definition.Query != `max by (deployment) (kube_deployment_status_replicas_ready{namespace="kubephos-load-run",deployment!="kubephos-pod-scheduling"})` {
			t.Fatalf("external ready replicas changed: %s", definition.Query)
		}
	}
}
