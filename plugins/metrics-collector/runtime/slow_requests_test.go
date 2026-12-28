package metricscollector

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSlowRequestsInterpolateBetweenBuckets(t *testing.T) {
	bucket := func(le string) string {
		return `sum(rate(kubephos_load_duration_milliseconds_bucket{namespace="run",le=~"` + le + `"}[__RATE_WINDOW__]))`
	}
	count := ` / sum(rate(kubephos_load_duration_milliseconds_count{namespace="run"}[__RATE_WINDOW__]))), 0)`
	for slo, item := range map[int]struct{ query, precision string }{
		500:   {`clamp_min(100 * (1 - ` + bucket("500|500[.]0") + count, "exact"},
		350:   {`clamp_min(100 * (1 - (0.6 * ` + bucket("250|250[.]0") + ` + 0.4 * ` + bucket("500|500[.]0") + `)` + count, "estimate"},
		2:     {bucket("2[.]5|2[.]5[.]0"), "estimate"},
		60000: {bucket("60000|60000[.]0"), "exact"},
	} {
		definition, ok := slowRequestsDefinition("run", slo)
		if !ok || !strings.Contains(definition.Query, item.query) || !strings.Contains(definition.Description, item.precision) {
			t.Fatalf("SLO %d ms: %v %+v", slo, ok, definition)
		}
	}
	for _, slo := range []int{0, 60001} {
		if _, ok := slowRequestsDefinition("run", slo); ok {
			t.Fatalf("SLO %d ms cannot be measured", slo)
		}
	}
}

func TestSlowRequestsOfAReusedNamespaceExcludePreviousRuns(t *testing.T) {
	var deployment applicationDeployment
	deployment.Spec.Namespace = "run"
	created := time.Unix(1234567890, 0)
	deployment.Spec.NamespaceCreatedAt = &created
	definition, _ := slowRequestsDefinition("run", 350)
	query := scopeReusableNamespaceMetrics([]metricDefinition{definition}, deployment)[0].Query
	if strings.Count(query, "and on (pod)") != 3 {
		t.Fatalf("every vector must be scoped: %s", query)
	}
}

// The bounds live in the load generator's script; a change there must reach this plugin.
func TestLoadBucketsMatchTheLoadGenerator(t *testing.T) {
	source, err := os.ReadFile("../../load-session/runtime/load_session.go")
	if err != nil {
		t.Fatal(err)
	}
	bounds := []string{}
	for _, bound := range loadBuckets {
		bounds = append(bounds, strconv.FormatFloat(bound, 'f', -1, 64))
	}
	if !strings.Contains(string(source), "buckets = ("+strings.Join(bounds, ", ")+")") {
		t.Fatal("loadBuckets differ from the load generator's histogram")
	}
}
