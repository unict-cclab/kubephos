package mcp

import (
	"encoding/json"
	"testing"
)

// A run measured from 10:01 to 10:02; the points outside that window must not count.
const measuredRun = `{"kind":"TimeSeriesDataset","spec":{
	"start":"2026-12-01T10:00:00Z","end":"2026-12-01T10:03:00Z","workloadStartedAt":"2026-12-01T10:00:30Z",
	"locustSummary":{"measuredFrom":"2026-12-01T10:01:00Z","measuredTo":"2026-12-01T10:02:00Z","requests":6000,"failures":60,
		"total":{"meanMs":40,"p50Ms":30,"p95Ms":120,"p99Ms":300},
		"errors":[{"method":"GET","name":"/cart","error":"503 Service Unavailable","occurrences":60}]},
	"series":[
		{"metric":"cpu.cores","unit":"cores","aggregation":"sum","labels":{"pod":"a"},"points":[{"timestamp":"2026-12-01T10:00:00Z","value":9},{"timestamp":"2026-12-01T10:01:00Z","value":1},{"timestamp":"2026-12-01T10:02:00Z","value":3}]},
		{"metric":"cpu.cores","unit":"cores","aggregation":"sum","labels":{"pod":"b"},"points":[{"timestamp":"2026-12-01T10:01:30Z","value":1}]},
		{"metric":"memory.working_set","unit":"bytes","aggregation":"mean","labels":{"pod":"a"},"points":[{"timestamp":"2026-12-01T10:01:30Z","value":104857600}]},
		{"metric":"memory.working_set","unit":"bytes","aggregation":"mean","labels":{"pod":"b"},"points":[{"timestamp":"2026-12-01T10:01:30Z","value":314572800}]},
		{"metric":"http.secret_detail","unit":"x","labels":{},"points":[{"timestamp":"2026-12-01T10:01:30Z","value":1}]}
	]}}`

func TestARunIsSummarizedOverItsMeasuredWindow(t *testing.T) {
	result, err := summarizeRun([]byte(measuredRun))
	if err != nil {
		t.Fatal(err)
	}
	if result.throughput != 100 || result.failurePercent != 1 || result.latency["p95"] != 120 {
		t.Fatalf("load: %+v", result)
	}
	// CPU adds up over the pods (2 + 1 cores); memory is the mean of the pods, in MiB.
	if result.metrics["cpu.cores"] != (measure{3, "cores"}) || result.metrics["memory.working_set"] != (measure{200, "MiB"}) || len(result.metrics) != 2 {
		t.Fatalf("metrics: %+v", result.metrics)
	}
	if len(result.errors) != 1 || result.errors[0].Endpoint != "GET /cart" {
		t.Fatalf("errors: %+v", result.errors)
	}
}

func TestRunsWithoutALocustSummaryUseTheLoadSeries(t *testing.T) {
	result, err := summarizeRun([]byte(`{"spec":{"start":"2026-12-01T10:00:00Z","end":"2026-12-01T10:01:00Z","series":[
		{"metric":"load.achieved_rps","unit":"rps","points":[{"timestamp":"2026-12-01T10:00:10Z","value":40},{"timestamp":"2026-12-01T10:00:20Z","value":60}]},
		{"metric":"load.failure_percentage","unit":"%","points":[{"timestamp":"2026-12-01T10:00:10Z","value":2}]}]}}`))
	if err != nil || result.throughput != 50 || result.failurePercent != 2 {
		t.Fatalf("fallback: %+v %v", result, err)
	}
	if _, err := summarizeRun([]byte(`{"spec":{}}`)); err == nil {
		t.Fatal("a dataset without a window was summarized")
	}
}

func TestResultsAreTheMeanOfTheRunsWithTheirRange(t *testing.T) {
	first, _ := summarizeRun([]byte(measuredRun))
	second := first
	second.throughput, second.latency = 120, map[string]float64{"p95": 120}
	encoded, _ := json.Marshal(aggregate([]run{first, second}))
	want := `{"runs":2,"requestsPerSecond":{"max":120,"mean":110,"min":100},"failurePercent":1,"latencyMs":{"mean":40,"p50":30,"p95":120,"p99":300},"windowMeans":{"cpu.cores (cores)":3,"memory.working_set (MiB)":200},"topErrors":[{"endpoint":"GET /cart","error":"503 Service Unavailable","occurrences":120}]}`
	if string(encoded) != want {
		t.Fatalf("results:\n%s\nwant\n%s", encoded, want)
	}
}
