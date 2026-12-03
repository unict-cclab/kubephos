package mcp

import (
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"time"
)

// keyMetrics are the measurements worth reporting beside throughput and latency; the rest
// of a dataset is detail for the plots.
var keyMetrics = []string{"load.offered_rps", "load.achieved_rps", "load.failure_percentage", "load.slo_violation_percentage", "load.users", "cpu.cores", "memory.working_set", "deployment.ready_replicas", "statefulset.ready_replicas", "network.rtt"}

// dataset is the part of a TimeSeriesDataset that a summary needs.
type dataset struct {
	Spec struct {
		Start             time.Time  `json:"start"`
		End               time.Time  `json:"end"`
		WorkloadStartedAt *time.Time `json:"workloadStartedAt"`
		Series            []struct {
			Metric      string `json:"metric"`
			Unit        string `json:"unit"`
			Aggregation string `json:"aggregation"`
			Points      []struct {
				Timestamp time.Time `json:"timestamp"`
				Value     float64   `json:"value"`
			} `json:"points"`
		} `json:"series"`
		Locust *struct {
			MeasuredFrom *time.Time `json:"measuredFrom"`
			MeasuredTo   *time.Time `json:"measuredTo"`
			Requests     int64      `json:"requests"`
			Failures     int64      `json:"failures"`
			Total        struct {
				MeanMs float64 `json:"meanMs"`
				P50Ms  float64 `json:"p50Ms"`
				P95Ms  float64 `json:"p95Ms"`
				P99Ms  float64 `json:"p99Ms"`
			} `json:"total"`
			Errors []runError `json:"errors"`
		} `json:"locustSummary"`
	} `json:"spec"`
}

type runError struct {
	Endpoint    string `json:"endpoint"`
	Error       string `json:"error"`
	Occurrences int64  `json:"occurrences"`
}

func (e *runError) UnmarshalJSON(raw []byte) error {
	var value struct {
		Method, Name, Error string
		Occurrences         int64
	}
	err := json.Unmarshal(raw, &value)
	*e = runError{Endpoint: value.Method + " " + value.Name, Error: truncate(value.Error, 200), Occurrences: value.Occurrences}
	return err
}

// run is what one run measured over its measured window.
type run struct {
	throughput, failurePercent float64
	latency                    map[string]float64
	metrics                    map[string]measure
	errors                     []runError
}

// measure is the mean of a metric over the measured window, in its unit.
type measure struct {
	value float64
	unit  string
}

// summarizeRun reads a run's dataset. Throughput, failures and latency come from the exact
// Locust summary when there is one, otherwise from the load series.
func summarizeRun(raw []byte) (run, error) {
	var value dataset
	if err := json.Unmarshal(raw, &value); err != nil {
		return run{}, err
	}
	spec := value.Spec
	from, to := spec.Start, spec.End
	if spec.WorkloadStartedAt != nil {
		from = *spec.WorkloadStartedAt
	}
	if locust := spec.Locust; locust != nil && locust.MeasuredFrom != nil && locust.MeasuredTo != nil {
		from, to = *locust.MeasuredFrom, *locust.MeasuredTo
	}
	if !to.After(from) {
		return run{}, errors.New("the dataset has no measured window")
	}
	result := run{latency: map[string]float64{}, metrics: map[string]measure{}}
	averaged := map[string]int{}
	for _, series := range spec.Series {
		if !slices.Contains(keyMetrics, series.Metric) {
			continue
		}
		sum, points := 0.0, 0
		for _, point := range series.Points {
			if !point.Timestamp.Before(from) && !point.Timestamp.After(to) && !math.IsNaN(point.Value) && !math.IsInf(point.Value, 0) {
				sum += point.Value
				points++
			}
		}
		if points == 0 {
			continue
		}
		mean, unit := sum/float64(points), series.Unit
		if unit == "bytes" {
			mean, unit = mean/(1<<20), "MiB"
		}
		// Series that add up (the CPU of each pod) are summed; the others are averaged.
		entry := result.metrics[series.Metric]
		result.metrics[series.Metric] = measure{value: entry.value + mean, unit: unit}
		if series.Aggregation != "sum" {
			averaged[series.Metric]++
		}
	}
	for name, series := range averaged {
		entry := result.metrics[name]
		result.metrics[name] = measure{value: entry.value / float64(series), unit: entry.unit}
	}
	if locust := spec.Locust; locust != nil && locust.Requests > 0 {
		result.throughput = float64(locust.Requests) / to.Sub(from).Seconds()
		result.failurePercent = 100 * float64(locust.Failures) / float64(locust.Requests)
		result.latency = map[string]float64{"mean": locust.Total.MeanMs, "p50": locust.Total.P50Ms, "p95": locust.Total.P95Ms, "p99": locust.Total.P99Ms}
		result.errors = locust.Errors
		return result, nil
	}
	result.throughput = result.metrics["load.achieved_rps"].value
	result.failurePercent = result.metrics["load.failure_percentage"].value
	return result, nil
}

// Results are the measurements of a configuration's runs: each figure is the mean over the
// runs, with the lowest and highest run when they differ.
type Results struct {
	Runs              int             `json:"runs"`
	RequestsPerSecond Stat            `json:"requestsPerSecond"`
	FailurePercent    Stat            `json:"failurePercent"`
	LatencyMs         map[string]Stat `json:"latencyMs,omitempty"`
	Metrics           map[string]Stat `json:"windowMeans,omitempty"`
	TopErrors         []runError      `json:"topErrors,omitempty"`
}

// Stat is a figure over several runs.
type Stat struct{ Mean, Min, Max float64 }

// MarshalJSON writes a single number when every run agrees, which keeps results short.
func (s Stat) MarshalJSON() ([]byte, error) {
	if round(s.Min) == round(s.Max) {
		return json.Marshal(round(s.Mean))
	}
	return json.Marshal(map[string]float64{"mean": round(s.Mean), "min": round(s.Min), "max": round(s.Max)})
}

func aggregate(runs []run) Results {
	results := Results{Runs: len(runs), LatencyMs: map[string]Stat{}, Metrics: map[string]Stat{}}
	figures := func(value func(run) (float64, bool)) (Stat, bool) {
		values := []float64{}
		for _, item := range runs {
			if v, ok := value(item); ok {
				values = append(values, v)
			}
		}
		if len(values) == 0 {
			return Stat{}, false
		}
		sum := 0.0
		for _, v := range values {
			sum += v
		}
		return Stat{Mean: sum / float64(len(values)), Min: slices.Min(values), Max: slices.Max(values)}, true
	}
	results.RequestsPerSecond, _ = figures(func(r run) (float64, bool) { return r.throughput, true })
	results.FailurePercent, _ = figures(func(r run) (float64, bool) { return r.failurePercent, true })
	latencies, metrics := map[string]bool{}, map[string]string{}
	for _, item := range runs {
		for name := range item.latency {
			latencies[name] = true
		}
		for name, entry := range item.metrics {
			metrics[name] = entry.unit
		}
	}
	for name := range latencies {
		results.LatencyMs[name], _ = figures(func(r run) (float64, bool) { v, ok := r.latency[name]; return v, ok })
	}
	for name, unit := range metrics {
		results.Metrics[name+" ("+unit+")"], _ = figures(func(r run) (float64, bool) { v, ok := r.metrics[name]; return v.value, ok })
	}
	results.TopErrors = topErrors(runs, 3)
	return results
}

// topErrors adds up the same error over the runs and keeps the most frequent.
func topErrors(runs []run, limit int) []runError {
	byError := map[string]*runError{}
	for _, item := range runs {
		for _, failure := range item.errors {
			key := failure.Endpoint + "\x00" + failure.Error
			if existing := byError[key]; existing != nil {
				existing.Occurrences += failure.Occurrences
			} else {
				copied := failure
				byError[key] = &copied
			}
		}
	}
	result := []runError{}
	for _, failure := range byError {
		result = append(result, *failure)
	}
	slices.SortFunc(result, func(a, b runError) int {
		return cmp.Or(cmp.Compare(b.Occurrences, a.Occurrences), cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Error, b.Error))
	})
	return result[:min(len(result), limit)]
}

// round keeps four significant digits: enough to compare, short enough to read.
func round(value float64) float64 {
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(value, 'g', 4, 64), 64)
	return rounded
}
