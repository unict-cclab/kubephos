package mcp

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/domain"
)

// A run from 10:00:30 to 10:03 measured by the load generator from 10:01 to 10:02; what was
// measured before it began must not count.
const measuredRun = `{"kind":"TimeSeriesDataset","spec":{
	"start":"2026-12-01T10:00:00Z","end":"2026-12-01T10:03:00Z","workloadStartedAt":"2026-12-01T10:00:30Z",
	"locustSummary":{"measuredFrom":"2026-12-01T10:01:00Z","measuredTo":"2026-12-01T10:02:00Z","requests":6000,"failures":60,
		"total":{"meanMs":40,"p50Ms":30,"p95Ms":120,"p99Ms":300},
		"errors":[{"method":"GET","name":"/cart","error":"503 Service Unavailable","occurrences":60}]},
	"series":[
		{"metric":"cpu.cores","unit":"cores","aggregation":"sum","labels":{"pod":"a"},"points":[{"timestamp":"2026-12-01T10:00:00Z","value":9},{"timestamp":"2026-12-01T10:01:00Z","value":1},{"timestamp":"2026-12-01T10:02:00Z","value":3}]},
		{"metric":"cpu.cores","unit":"cores","aggregation":"sum","labels":{"pod":"b"},"points":[{"timestamp":"2026-12-01T10:01:00Z","value":1},{"timestamp":"2026-12-01T10:02:00Z","value":1}]},
		{"metric":"memory.working_set","unit":"bytes","aggregation":"sum","labels":{"pod":"a"},"points":[{"timestamp":"2026-12-01T10:01:00Z","value":104857600}]},
		{"metric":"memory.working_set","unit":"bytes","aggregation":"sum","labels":{"pod":"b"},"points":[{"timestamp":"2026-12-01T10:01:00Z","value":314572800}]},
		{"metric":"http.secret_detail","unit":"x","labels":{},"points":[{"timestamp":"2026-12-01T10:01:30Z","value":1}]}
	]}}`

// scalingRun lasts four minutes, one value a minute from 0:00 to 4:00. The second half has
// twice the load, slow requests, and a second pod of "cart" that is smaller than the first.
func scalingRun() []byte {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	type series map[string]any
	line := func(metric string, labels map[string]string, first int, values ...float64) series {
		points := []map[string]any{}
		for index, value := range values {
			points = append(points, map[string]any{"timestamp": start.Add(time.Duration(first+index) * time.Minute), "value": value})
		}
		return series{"metric": metric, "labels": labels, "points": points}
	}
	pod := func(name, workload string) map[string]string {
		return map[string]string{"pod": name, "workload": workload}
	}
	encoded, _ := json.Marshal(map[string]any{"spec": map[string]any{
		"start": start, "end": start.Add(4 * time.Minute), "stepSeconds": 60, "sloMilliseconds": 200,
		"runContext": map[string]any{"concurrentLoad": []any{map[string]any{"namespace": "other"}}},
		"series": []series{
			line("load.achieved_rps", nil, 0, 100, 100, 200, 200, 200),
			line("load.slow_percentage", nil, 0, 0, 0, 10, 30, 20),
			line("load.p95_response_time", nil, 0, 50, 50, 300, 500, 400),
			line("application.request_rps", map[string]string{"destination_workload": "cart"}, 0, 10, 10, 20, 20, 20),
			line("application.p95_response_time", map[string]string{"destination_workload": "cart"}, 0, 20, 20, 200, 400, 300),
			line("application.p95_response_time", map[string]string{"destination_workload": "waypoint"}, 0, 999, 999, 999, 999, 999),
			line("cpu.cores", pod("cart-1", "cart"), 0, 0.1, 0.1, 0.2, 0.2, 0.2),
			line("cpu.cores", pod("cart-2", "cart"), 2, 0.1, 0.1, 0.1),
			line("cpu.request_cores", pod("cart-1", "cart"), 0, 0.2, 0.2, 0.2, 0.4, 0.4),
			line("cpu.request_cores", pod("cart-2", "cart"), 2, 0.1, 0.1, 0.1),
			line("cpu.limit_cores", pod("cart-1", "cart"), 0, 1, 1, 1, 2, 2),
			line("cpu.cores", pod("kubephos-load-x", "kubephos-load-x"), 0, 8, 8, 8, 8, 8),
			line("deployment.ready_replicas", map[string]string{"deployment": "cart"}, 0, 1, 1, 2, 2, 2),
			line("pod.restarts", pod("cart-1", "cart"), 0, 7, 7, 8, 8, 8),
			line("pod.restarts", pod("cart-2", "cart"), 2, 1, 1, 1),
		},
	}})
	return encoded
}

func mustRecord(t *testing.T, raw []byte) *recording {
	t.Helper()
	result, err := record(raw)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func check(t *testing.T, got figures, want figures) {
	t.Helper()
	for name, value := range want {
		if found, ok := got[name]; !ok || math.Abs(found-value) > 1e-9*math.Max(1, value) {
			t.Errorf("%s: %v (measured: %v), want %v", name, found, ok, value)
		}
	}
}

func TestARunIsMeasuredFromTheStartOfItsLoad(t *testing.T) {
	run := mustRecord(t, []byte(measuredRun))
	result := run.application(run.whole())
	// CPU and memory add up over the pods: 2 and 4 cores, 100 + 300 MiB.
	check(t, result, figures{"requestsPerSecond": 100, "failedPercent": 1, "allRequestsP95Ms": 120, "cpuUsedCores": 3, "memoryUsedMiB": 400})
	for _, name := range []string{"cpuReservedCores", "slowRequestsPercent", "podsMean", "podRestarts"} {
		if value, ok := result[name]; ok {
			t.Errorf("%s was not measured but reads %v", name, value)
		}
	}
	// The exact figures describe the whole run, so a part of it does not have them.
	if _, ok := run.application(window{0, time.Minute})["allRequestsP95Ms"]; ok {
		t.Error("a part of the run has the latency of all of it")
	}
}

func TestFiguresOfARunAndOfItsService(t *testing.T) {
	run := mustRecord(t, scalingRun())
	check(t, run.application(run.whole()), figures{
		"requestsPerSecond": 160, "p95Ms": 260,
		// 10, 30 and 20 % of 200 requests over 800: each instant counts for its load.
		"slowRequestsPercent": 15,
		"cpuUsedCores":        0.22, "cpuReservedCores": 0.34, "cpuUsedOfReservedPercent": 100 * 0.22 / 0.34,
		"podsMin": 1, "podsMax": 2, "podsMean": 1.6,
		// What the first pod had counted before the run is not of the run.
		"podRestarts": 2,
	})
	service := run.service("cart", run.whole())
	check(t, service, figures{
		"requestsPerSecond": 16, "p95Ms": 188, "podsMin": 1, "podsMax": 2,
		// The oldest pod tells the size of a pod, and the new one does not.
		"podCpuRequestMillicoresMin": 200, "podCpuRequestMillicoresMax": 400,
		"podCpuLimitMillicoresMin": 1000, "podCpuLimitMillicoresMax": 2000,
		// Only the first pod has a limit: 0.16 cores of 1.4.
		"cpuUsedOfLimitPercent": 100 * 0.16 / 1.4,
	})
	if _, ok := service["podMemoryRequestMiBMin"]; ok {
		t.Error("a memory request that was not measured is told")
	}
}

func TestWindowsInARowShareNoMeasurement(t *testing.T) {
	run := mustRecord(t, scalingRun())
	check(t, run.application(window{0, 2 * time.Minute}), figures{"requestsPerSecond": 100, "slowRequestsPercent": 0})
	check(t, run.application(window{2 * time.Minute, 4 * time.Minute}), figures{"requestsPerSecond": 200, "slowRequestsPercent": 20})
}

func TestOlderDatasetsNameOnlyThePods(t *testing.T) {
	run := mustRecord(t, []byte(`{"spec":{"start":"2026-12-01T10:00:00Z","end":"2026-12-01T10:01:00Z","series":[
		{"metric":"deployment.ready_replicas","labels":{"deployment":"cart-service"},"points":[{"timestamp":"2026-12-01T10:00:00Z","value":1}]},
		{"metric":"cpu.cores","labels":{"pod":"cart-service-7d9f6c5b4d-x2k9p"},"points":[{"timestamp":"2026-12-01T10:00:00Z","value":1}]},
		{"metric":"cpu.cores","labels":{"pod":"redis-0"},"points":[{"timestamp":"2026-12-01T10:00:00Z","value":2}]},
		{"metric":"cpu.cores","labels":{"pod":"node-exporter-x7k2p"},"points":[{"timestamp":"2026-12-01T10:00:00Z","value":4}]}
	]}}`))
	if names := strings.Join(servicesOf([]*recording{run}), " "); names != "cart-service node-exporter redis" {
		t.Fatalf("services: %s", names)
	}
	check(t, run.service("cart-service", run.whole()), figures{"cpuUsedCores": 1, "podsMax": 1})
}

func TestADatasetWithoutAWindowIsRefused(t *testing.T) {
	for _, raw := range []string{`{"spec":{}}`, `{`, `{"spec":{"start":"2026-12-01T10:00:00Z","end":"2026-12-01T10:01:00Z"}}`} {
		if _, err := record([]byte(raw)); err == nil {
			t.Errorf("accepted: %s", raw)
		}
	}
}

func TestResultsAreTheMeanOfTheRunsWithTheirRange(t *testing.T) {
	encoded, _ := json.Marshal(overRuns([]figures{{"requestsPerSecond": 100, "p95Ms": 120}, {"requestsPerSecond": 120, "p95Ms": 120, "podsMax": 3}}))
	if string(encoded) != `{"p95Ms":120,"podsMax":3,"requestsPerSecond":{"max":120,"mean":110,"min":100}}` {
		t.Fatalf("results: %s", encoded)
	}
}

func TestLengthsAreNotWrittenAsMoments(t *testing.T) {
	for length, want := range map[time.Duration]string{6 * time.Hour: "6 h", 150 * time.Minute: "2 h 30 min", 90 * time.Second: "1 min 30 s"} {
		if found := lasting(length); found != want {
			t.Errorf("%v: %q", length, found)
		}
	}
}

func TestMomentsReadAsOnThePage(t *testing.T) {
	for text, want := range map[string]time.Duration{`"35:00"`: 35 * time.Minute, `"1:05:30"`: 65*time.Minute + 30*time.Second, `"12"`: 12 * time.Minute, `7`: 7 * time.Minute} {
		var got moment
		if err := json.Unmarshal([]byte(text), &got); err != nil || time.Duration(got) != want {
			t.Errorf("%s: %v %v", text, time.Duration(got), err)
		}
	}
	for _, text := range []string{`"noon"`, `"-5"`, `"1:2:3:4"`, `""`, `"NaN"`, `"Inf"`} {
		var got moment
		if json.Unmarshal([]byte(text), &got) == nil {
			t.Errorf("accepted %s as %v", text, time.Duration(got))
		}
	}
	if clock(65*time.Minute+30*time.Second) != "1:05:30" || clock(90*time.Second) != "1:30" {
		t.Error("clock")
	}
}

func TestAutoscalerSettingsHideWhatMayBeSecret(t *testing.T) {
	configuration := json.RawMessage(`{"components":[
		{"capability":"autoscaler.kubernetes.install","strategyId":"str_1","pluginId":"io.kubephos.autoscalers.controller","targets":{"include":["cart"]},"configuration":{
			"minReplicas":1,"buildRef":"art_1","parameters":"{\"ALPHA\":\"0.3\",\"GIT_TOKEN\":\"hunter2\"}","targetOverrides":"{}","apiKey":"hunter2","empty":""}},
		{"capability":"load.session.control","configuration":{"steps":[
			{"type":"constant","durationSeconds":600,"rps":50},
			{"type":"sinusoidal","durationSeconds":1800,"baselineRps":50,"amplitudeRps":30,"periodSeconds":600},
			{"type":"exponential","durationSeconds":60,"startRps":10,"endRps":20}]}}]}`)
	encoded, _ := json.Marshal(NewToolbox(&fakeData{}, &Recordings{}).autoscalers(context.Background(), configuration))
	if string(encoded) != `[{"name":"Contextual bandit","settings":{"minReplicas":1,"parameters.ALPHA":"0.3"},"onlyServices":["cart"]}]` {
		t.Fatalf("autoscalers: %s", encoded)
	}
	if phases := strings.Join(loadProfile(configuration), "; "); phases != "0:00–10:00 constant 50 req/s; 10:00–40:00 wave from 20 req/s to 80 req/s every 10 min; 40:00–41:00 from 10 req/s to 20 req/s" {
		t.Fatalf("load: %s", phases)
	}
}

func TestManyConfigurationsAreShortenedToFit(t *testing.T) {
	view := &experimentView{Name: "many"}
	for range 10 {
		item := &configurationResults{Name: strings.Repeat("n", nameLimit), Runs: map[string]int{domain.OperationSucceeded: 3}, Notes: []string{strings.Repeat("x", 300)}, Figures: map[string]Stat{}}
		for _, name := range serviceColumns {
			item.Figures[name] = Stat{1.234, 1.111, 2.345}
		}
		view.Configurations = append(view.Configurations, item)
	}
	view.shorten(resultLimit)
	if encoded, _ := json.Marshal(view); len(encoded) > resultLimit || len(view.Configurations) != 10 {
		t.Fatalf("%d bytes, %d configurations", len(encoded), len(view.Configurations))
	}
}

func TestOnlyTheLastRunsReadAreKept(t *testing.T) {
	cache := &Recordings{}
	for index := range recordingsKept + 1 {
		cache.keep(string(rune('A'+index)), &recording{})
		cache.get("A")
	}
	if len(cache.kept) != recordingsKept || cache.get("A") == nil || cache.get("B") != nil {
		t.Fatalf("kept %d", len(cache.kept))
	}
}
