package metricscollector

import (
	"slices"
	"strconv"
	"strings"
)

const slowRequestsMetric = "load.slow_percentage"

// loadBuckets are the upper bounds, in milliseconds, of the load generator's latency
// histogram, as written by the load-session plugin.
var loadBuckets = []float64{0.1, 0.25, 0.5, 1, 2.5, 5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000, 60000}

// slowRequestsDefinition measures the share of requests slower than the objective. Between
// two buckets it interpolates like histogram_quantile. There is none without an objective,
// or when it lies above the last bucket, where nothing can be told apart.
func slowRequestsDefinition(namespace string, sloMilliseconds int) (metricDefinition, bool) {
	objective := float64(sloMilliseconds)
	index, exact := slices.BinarySearch(loadBuckets, objective)
	if objective < loadBuckets[0] || index == len(loadBuckets) {
		return metricDefinition{}, false
	}
	selector := `namespace=` + strconv.Quote(namespace)
	number := func(value float64) string { return strconv.FormatFloat(value, 'f', -1, 64) }
	// Prometheus 3 writes whole bounds as "250.0".
	below := func(bound float64) string {
		le := strings.ReplaceAll(number(bound), ".", "[.]")
		return `sum(rate(kubephos_load_duration_milliseconds_bucket{` + selector + `,le=~"` + le + `|` + le + `[.]0"}` + rateWindowRange + `))`
	}
	within, precision := below(loadBuckets[index]), "The objective is a bucket of the kubephos_load_duration_milliseconds histogram, so the count is exact."
	if !exact {
		lower, upper := loadBuckets[index-1], loadBuckets[index]
		weight := (objective - lower) / (upper - lower)
		within = `(` + number(1-weight) + ` * ` + below(lower) + ` + ` + number(weight) + ` * ` + within + `)`
		precision = "This is an estimate: the objective lies between the " + number(lower) + " and " + number(upper) + " ms buckets of the kubephos_load_duration_milliseconds histogram, and requests are assumed evenly spread between them."
	}
	return metricDefinition{ID: slowRequestsMetric, Unit: "percent", Aggregation: "mean", Source: sourceLocust, Vantage: vantageClient, Optional: true,
		Query:       `clamp_min(100 * (1 - ` + within + ` / sum(rate(kubephos_load_duration_milliseconds_count{` + selector + `}` + rateWindowRange + `))), 0)`,
		Description: "Percentage of requests slower than the " + strconv.Itoa(sloMilliseconds) + " ms objective in each rate window, " + locustClientVantage + ". " + precision + " Weight the windows by load.achieved_rps to get the percentage of the run."}, true
}
