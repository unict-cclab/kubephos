package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// figures are measurements by name; the name says the unit. One that was not measured is
// missing: it is never reported as zero.
type figures map[string]float64

// window is a part of a run, from its beginning.
type window struct{ from, to time.Duration }

func (w window) String() string { return clock(w.from) + "–" + clock(w.to) }

// clock writes a moment of a run as the results page does: 5:30, 1:05:00.
func clock(at time.Duration) string {
	seconds := int(math.Round(at.Seconds()))
	if seconds >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
	}
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

// lasting writes how long something takes, such as 2 h 30 min. Written as a moment, 6:00:00, a
// small model reads it as minutes.
func lasting(length time.Duration) string {
	seconds := int(math.Round(length.Seconds()))
	parts := []string{}
	for _, unit := range []struct {
		seconds int
		name    string
	}{{3600, "h"}, {60, "min"}, {1, "s"}} {
		if count := seconds / unit.seconds; count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count, unit.name))
		}
		seconds %= unit.seconds
	}
	return strings.Join(parts, " ")
}

func (r *recording) whole() window { return window{0, r.length} }

// steps are the values measured in a window. Its end counts only where the run ends, so that
// two windows in a row share none.
func (r *recording) steps(w window) (from, to int) {
	index := func(at time.Duration) int { return int(math.Ceil(float64(at-r.first) / float64(r.step))) }
	from, to = max(index(w.from), 0), index(w.to)
	if w.to >= r.length {
		to = int((r.length-r.first)/r.step) + 1
	}
	return from, max(from, to)
}

// part is what curves measured in a window.
type part struct {
	curves   curves
	from, to int
}

func (p part) values(metric string) []float64 {
	values := p.curves[metric]
	found := []float64{}
	for _, value := range values[min(p.from, len(values)):min(p.to, len(values))] {
		if !math.IsNaN(value) {
			found = append(found, value)
		}
	}
	return found
}

func (p part) mean(metric string) float64 { return average(p.values(metric)) }

// weighted is the mean of a percentage of requests, where each instant counts for its load.
func (p part) weighted(metric string) float64 {
	sum, weight := 0.0, 0.0
	percentages, rates := p.curves[metric], p.curves["load.achieved_rps"]
	for index := p.from; index < min(p.to, len(percentages), len(rates)); index++ {
		if product := percentages[index] * rates[index]; !math.IsNaN(product) {
			sum += product
			weight += rates[index]
		}
	}
	return sum / weight
}

func average(values []float64) float64 {
	sum := 0.0
	for _, value := range values {
		sum += value
	}
	return sum / float64(len(values))
}

func (f figures) MarshalJSON() ([]byte, error) {
	rounded := map[string]float64{}
	for name, value := range f {
		rounded[name] = round(value)
	}
	return json.Marshal(rounded)
}

func (f figures) set(name string, value float64) {
	if !math.IsNaN(value) && !math.IsInf(value, 0) {
		f[name] = value
	}
}

// setRange keeps the lowest and highest value of a metric.
func (f figures) setRange(name string, values []float64, scale float64) {
	if len(values) > 0 {
		f[name+"Min"], f[name+"Max"] = slices.Min(values)*scale, slices.Max(values)*scale
	}
}

func (f figures) setHighest(name string, values []float64) {
	if len(values) > 0 {
		f[name] = slices.Max(values)
	}
}

const (
	mebibyte   = 1.0 / (1 << 20)
	millicores = 1000.0
)

// resources are what was reserved for the pods, what they used and how many they were.
func (p part) resources(result figures) {
	result.set("cpuUsedCores", p.mean("cpu.cores"))
	result.set("cpuReservedCores", p.mean("cpu.request_cores"))
	result.set("cpuUsedOfReservedPercent", 100*p.mean(usedOf+"cpu.request_cores")/p.mean("cpu.request_cores"))
	result.set("cpuUsedOfLimitPercent", 100*p.mean(usedOf+"cpu.limit_cores")/p.mean("cpu.limit_cores"))
	result.set("memoryUsedMiB", p.mean("memory.working_set")*mebibyte)
	result.set("memoryReservedMiB", p.mean("memory.request_bytes")*mebibyte)
	result.set("memoryUsedOfReservedPercent", 100*p.mean(usedOf+"memory.request_bytes")/p.mean("memory.request_bytes"))
	result.set("podsMean", p.mean("deployment.ready_replicas"))
	result.setRange("pods", p.values("deployment.ready_replicas"), 1)
	if restarts := p.values("pod.restarts"); len(restarts) > 0 {
		result["podRestarts"] = average(restarts) * float64(len(restarts))
	}
}

// application measures a window of a run as the results page does: a latency is the mean of
// its values over time. For the whole run throughput and failures are the exact ones of the
// load generator, which also gives the percentiles of all the requests together.
func (r *recording) application(w window) figures {
	from, to := r.steps(w)
	p, result := part{r.load, from, to}, figures{}
	result.set("requestsPerSecond", p.mean("load.achieved_rps"))
	result.set("offeredRequestsPerSecond", p.mean("load.offered_rps"))
	result.set("failedPercent", p.mean("load.failure_percentage"))
	result.set("slowRequestsPercent", p.weighted("load.slow_percentage"))
	result.set("windowsOverObjectivePercent", p.mean("load.slo_violation_percentage"))
	result.set("meanMs", p.mean("load.mean_response_time"))
	result.set("p50Ms", p.mean("load.p50_response_time"))
	result.set("p95Ms", p.mean("load.p95_response_time"))
	result.setHighest("p95MsMax", p.values("load.p95_response_time"))
	result.set("p99Ms", p.mean("load.p99_response_time"))
	result.set("users", p.mean("load.users"))
	result.set("networkRoundTripMs", p.mean("network.rtt"))
	p.resources(result)
	if exact := r.summary; exact != nil && exact.Requests > 0 && w == r.whole() {
		if exact.MeasuredFrom != nil && exact.MeasuredTo != nil && exact.MeasuredTo.After(*exact.MeasuredFrom) {
			result["requestsPerSecond"] = float64(exact.Requests) / exact.MeasuredTo.Sub(*exact.MeasuredFrom).Seconds()
		}
		result["failedPercent"] = 100 * float64(exact.Failures) / float64(exact.Requests)
		result["allRequestsMeanMs"], result["allRequestsP50Ms"], result["allRequestsP95Ms"], result["allRequestsP99Ms"] = exact.Total.MeanMs, exact.Total.P50Ms, exact.Total.P95Ms, exact.Total.P99Ms
		if exact.Schedule != nil {
			result["requestsSentLatePercent"] = 100 * float64(exact.Schedule.LateRequests) / float64(exact.Requests)
		}
	}
	return result
}

// service measures one service in a window of a run.
func (r *recording) service(name string, w window) figures {
	from, to := r.steps(w)
	p, result := part{r.services[name], from, to}, figures{}
	result.set("requestsPerSecond", p.mean("application.request_rps"))
	result.set("p95Ms", p.mean("application.p95_response_time"))
	result.setHighest("p95MsMax", p.values("application.p95_response_time"))
	p.resources(result)
	result.setRange("podCpuRequestMillicores", p.values(podOf+"cpu.request_cores"), millicores)
	result.setRange("podCpuLimitMillicores", p.values(podOf+"cpu.limit_cores"), millicores)
	result.setRange("podMemoryRequestMiB", p.values(podOf+"memory.request_bytes"), mebibyte)
	result.setRange("podMemoryLimitMiB", p.values(podOf+"memory.limit_bytes"), mebibyte)
	return result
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

// overRuns joins the figures of several runs.
func overRuns(runs []figures) map[string]Stat {
	values := map[string][]float64{}
	for _, run := range runs {
		for name, value := range run {
			values[name] = append(values[name], value)
		}
	}
	result := map[string]Stat{}
	for name, list := range values {
		result[name] = Stat{Mean: average(list), Min: slices.Min(list), Max: slices.Max(list)}
	}
	return result
}

// typical is one value for each figure over several runs: the mean, or for a lowest and a
// highest value the lowest and the highest of them all.
func typical(runs []figures) figures {
	result := figures{}
	for name, stat := range overRuns(runs) {
		switch {
		case strings.HasSuffix(name, "Min"):
			result[name] = stat.Min
		case strings.HasSuffix(name, "Max"):
			result[name] = stat.Max
		default:
			result[name] = stat.Mean
		}
	}
	return result
}

// table is a list of figures as columns and rows, which takes a model far fewer tokens than
// repeating every name.
type table struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// tabulate leaves out the columns that nothing has; a missing figure is null.
func tabulate(first string, names []string, rows []figures, columns []string) table {
	result := table{Columns: []string{first}, Rows: make([][]any, len(rows))}
	for index, name := range names {
		result.Rows[index] = []any{name}
	}
	for _, column := range columns {
		if !slices.ContainsFunc(rows, func(row figures) bool { _, ok := row[column]; return ok }) {
			continue
		}
		result.Columns = append(result.Columns, column)
		for index, row := range rows {
			var cell any
			if value, ok := row[column]; ok {
				cell = round(value)
			}
			result.Rows[index] = append(result.Rows[index], cell)
		}
	}
	return result
}

// round keeps four significant digits: enough to compare, short enough to read.
func round(value float64) float64 {
	rounded, _ := strconv.ParseFloat(strconv.FormatFloat(value, 'g', 4, 64), 64)
	return rounded
}
