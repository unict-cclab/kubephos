package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/domain"
)

// fakeData is what one person may see: two experiments, one with results.
type fakeData struct {
	datasetsRead  int
	administrator bool
}

var created = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func (d *fakeData) Administrator() bool { return d.administrator }

func (d *fakeData) Clusters(context.Context) ([]Cluster, error) {
	return []Cluster{{ID: "cl_1", Name: "lab", Status: "ready"}, {ID: "cl_2", Name: "edge", Status: "failed", Multi: true, Error: "node unreachable"}}, nil
}

func (d *fakeData) Configurations(context.Context) ([]domain.ExperimentConfiguration, error) {
	return []domain.ExperimentConfiguration{{ID: "cfg_1", Name: "hpa", ApplicationRef: "online-boutique", ClusterResourceID: "cl_1", Validation: domain.ValidationReport{Valid: true}, UpdatedAt: created}}, nil
}

func (d *fakeData) Experiments(context.Context, int) ([]domain.Experiment, error) {
	baseline, _ := d.Experiment(context.Background(), "exp_1")
	return []domain.Experiment{baseline, {ID: "exp_2", Name: "Autoscalers night", Status: "running", CreatedAt: created}}, nil
}

func (d *fakeData) Experiment(_ context.Context, id string) (domain.Experiment, error) {
	if id != "exp_1" {
		return domain.Experiment{}, ErrNotFound
	}
	return domain.Experiment{ID: "exp_1", Name: "Baseline vs HPA", Status: "failed", CreatedAt: created, Variants: []domain.ExperimentVariant{
		{Name: "baseline", Trials: []domain.ExperimentTrial{
			{Position: 0, Pilot: true, Status: "succeeded", ResultArtifactID: "art_pilot"},
			{Position: 1, Status: "succeeded", ResultArtifactID: "art_1"},
			{Position: 2, Status: "succeeded", ResultArtifactID: "art_2"},
		}},
		{Name: "hpa", Trials: []domain.ExperimentTrial{{Position: 1, Status: "failed", Error: "workloads never became ready"}}},
	}}, nil
}

func (d *fakeData) Dataset(_ context.Context, artifactID string) ([]byte, error) {
	d.datasetsRead++
	if artifactID == "art_2" {
		return []byte(strings.Replace(measuredRun, `"requests":6000`, `"requests":12000`, 1)), nil
	}
	return []byte(measuredRun), nil
}

func (d *fakeData) Comparisons(context.Context) ([]domain.ResultComparison, error) {
	return []domain.ResultComparison{{ID: "cmp_1", Name: "Scalers", UpdatedAt: created, Series: []domain.ComparisonSeries{{Label: "baseline", LabelOverride: "No scaling", Runs: []domain.ComparisonRun{{ExperimentID: "exp_1", TrialID: "t1"}, {ExperimentID: "exp_1", TrialID: "t2"}}}}}}, nil
}

func call(t *testing.T, data Data, name, arguments string) map[string]any {
	t.Helper()
	var result map[string]any
	if err := json.Unmarshal([]byte(NewToolbox(data).Call(context.Background(), name, arguments)), &result); err != nil {
		t.Fatalf("%s returned invalid JSON: %v", name, err)
	}
	return result
}

func TestToolsAreDescribedToTheModel(t *testing.T) {
	definitions := NewToolbox(&fakeData{}).Definitions()
	if len(definitions) != len(tools) {
		t.Fatalf("definitions: %d", len(definitions))
	}
	for _, definition := range definitions {
		var schema struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(definition.Parameters, &schema) != nil || schema.Type != "object" || definition.Description == "" {
			t.Fatalf("%s is not described well: %s", definition.Name, definition.Parameters)
		}
	}
}

func TestExperimentResultsAreSummarizedPerConfiguration(t *testing.T) {
	data := &fakeData{}
	result := call(t, data, "get_experiment_results", `{"experiment":"baseline vs hpa"}`)
	encoded, _ := json.Marshal(result["configurations"])
	want := `[{"name":"baseline","results":{"failurePercent":{"max":1,"mean":0.75,"min":0.5},"latencyMs":{"mean":40,"p50":30,"p95":120,"p99":300},"requestsPerSecond":{"max":200,"mean":150,"min":100},"runs":2,"topErrors":[{"endpoint":"GET /cart","error":"503 Service Unavailable","occurrences":120}],"windowMeans":{"cpu.cores (cores)":3,"memory.working_set (MiB)":200}},"runs":{"pilot":1,"succeeded":2}},{"failedRuns":[{"error":"workloads never became ready","run":1}],"name":"hpa","runs":{"failed":1}}]`
	if string(encoded) != want {
		t.Fatalf("configurations:\n%s\nwant\n%s", encoded, want)
	}
	// The pilot run is a warm-up: its results are not read.
	if data.datasetsRead != 2 {
		t.Fatalf("datasets read: %d", data.datasetsRead)
	}
}

func TestToolsFindExperimentsByNameAndFilter(t *testing.T) {
	data := &fakeData{}
	if result := call(t, data, "get_experiment_results", `{"experiment":"exp_1"}`); result["name"] != "Baseline vs HPA" {
		t.Fatalf("by id: %v", result)
	}
	listed := call(t, data, "list_experiments", `{"query":"night","status":"running"}`)
	experiments := listed["experiments"].([]any)
	if len(experiments) != 1 || experiments[0].(map[string]any)["id"] != "exp_2" || listed["more"] != false {
		t.Fatalf("filtered: %v", listed)
	}
	if listed = call(t, data, "list_experiments", `{"limit":1}`); listed["more"] != true {
		t.Fatalf("limit: %v", listed)
	}
	configurations := call(t, data, "list_configurations", "")["configurations"].([]any)
	if configurations[0].(map[string]any)["cluster"] != "lab" {
		t.Fatalf("configurations: %v", configurations)
	}
	comparison := call(t, data, "list_comparisons", "{}")["comparisons"].([]any)[0].(map[string]any)["series"].([]any)[0].(map[string]any)
	if comparison["label"] != "No scaling" || len(comparison["experimentIds"].([]any)) != 1 || comparison["runs"] != 2.0 {
		t.Fatalf("comparison: %v", comparison)
	}
}

func TestToolFailuresAreExplainedToTheModel(t *testing.T) {
	data := &fakeData{}
	for arguments, message := range map[string]string{
		`{"experiment":"exp_9"}`:   "Nothing with that id or name is visible to you.",
		`{"experiment":""}`:        "Give the experiment id or name.",
		`["not","an","object"]`:    "The arguments are not a valid JSON object for this tool.",
		`{"experiment":"e"}`:       "Several experiments match that name. Use list_experiments and give the id.",
		`{"experiment":"missing"}`: "Nothing with that id or name is visible to you.",
	} {
		if result := call(t, data, "get_experiment_results", arguments); result["error"] != message {
			t.Fatalf("%s: %v", arguments, result)
		}
	}
	if result := call(t, data, "delete_cluster", "{}"); result["error"] != "There is no tool named delete_cluster." {
		t.Fatalf("unknown tool: %v", result)
	}
	if result := call(t, failingData{data}, "list_clusters", "{}"); result["error"] != "KubePhos could not read this data right now." {
		t.Fatalf("internal error: %v", result)
	}
}

// failingData fails without saying why: the model must not see internal errors.
type failingData struct{ *fakeData }

func (failingData) Clusters(context.Context) ([]Cluster, error) {
	return nil, errors.New("database password expired for host db.internal")
}

func TestGuideSearchNeedsAQuery(t *testing.T) {
	if result := call(t, &fakeData{}, "search_guide", `{"query":" "}`); result["error"] == nil {
		t.Fatalf("empty query: %v", result)
	}
	if result := call(t, &fakeData{}, "search_guide", `{"query":"pilot run"}`); len(result["passages"].([]any)) == 0 {
		t.Fatalf("guide: %v", result)
	}
}
