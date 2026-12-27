package metricscollector

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"kubephos.dev/kubephos/internal/domain"
)

func TestALargeDatasetLosesOnlyTheMemorySizes(t *testing.T) {
	step := testStep(t)
	plugin := Plugin{Runner: &fakeRunner{now: testNow}, Clock: func() time.Time { return testNow }}
	raw, err := plugin.Execute(context.Background(), step, discardLog)
	if err != nil {
		t.Fatal(err)
	}
	if whole, err := fitDataset(raw, len(raw)+1, discardLog); err != nil || len(whole) != len(raw) {
		t.Fatalf("a dataset that fits was changed: %v", err)
	}
	fitted, err := fitDataset(raw, len(raw), discardLog)
	if err != nil {
		t.Fatal(err)
	}
	var before, after result
	if json.Unmarshal(raw, &before) != nil || json.Unmarshal(fitted, &after) != nil {
		t.Fatal("unreadable dataset")
	}
	if after.Dataset.Spec.Summary.Metrics != before.Dataset.Spec.Summary.Metrics-2 {
		t.Fatalf("unexpected metrics: %+v", after.Dataset.Spec.Summary)
	}
	if health, err := plugin.Verify(context.Background(), step, fitted, discardLog); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("the reduced dataset is not valid: %+v %v", health, err)
	}
}
