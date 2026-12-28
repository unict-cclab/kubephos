package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// recording is a run's dataset in the form the tools read: one value per step for the whole
// application and for each of its services. It is a small fraction of the dataset.
type recording struct {
	length, step time.Duration
	// first is when the first value was measured, since the run began.
	first     time.Duration
	objective float64
	load      curves
	services  map[string]curves
	summary   *loadSummary
	// otherLoad tells that other load generators ran on the cluster meanwhile.
	otherLoad bool
}

// curves are the values of each metric, one per step: NaN where nothing was measured.
type curves map[string][]float64

// loadSummary is the exact count of the load generator over the whole run.
type loadSummary struct {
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
	Errors   []runError `json:"errors"`
	Schedule *struct {
		LateRequests int64 `json:"lateRequests"`
	} `json:"schedule"`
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

// metricKind is how the series of a metric add up at one instant.
type metricKind int

const (
	mean metricKind = iota
	total
	// counter is a lifetime total, read as its increase at each step.
	counter
)

// The metrics the tools read, all others are left out. Those of serviceMetrics are kept for
// each service too.
var (
	loadMetrics = map[string]metricKind{
		"load.achieved_rps": total, "load.offered_rps": total, "load.users": total,
		"load.failure_percentage": mean, "load.slow_percentage": mean, "load.slo_violation_percentage": mean,
		"load.mean_response_time": mean, "load.p50_response_time": mean, "load.p95_response_time": mean, "load.p99_response_time": mean,
		"network.rtt": mean,
	}
	serviceMetrics = map[string]metricKind{
		"application.request_rps": total, "application.p95_response_time": mean,
		"cpu.cores": total, "cpu.request_cores": total, "cpu.limit_cores": total,
		"memory.working_set": total, "memory.request_bytes": total, "memory.limit_bytes": total,
		"deployment.ready_replicas": total, "pod.restarts": counter,
	}
)

// Curves worked out from the pods: what those with a request (or a limit) used, and the size
// of one pod of a service.
const (
	usedOf = "used of "
	podOf  = "pod "
)

// allowances are what a pod is given of a resource, by the metric of what it uses.
var allowances = map[string][]string{
	"cpu.cores":          {"cpu.request_cores", "cpu.limit_cores"},
	"memory.working_set": {"memory.request_bytes", "memory.limit_bytes"},
}

type measuredSeries struct {
	metric, service, pod string
	values               []float64
}

// record reads a dataset. The run lasts from the start of its load to its end, as on the
// results page, so that a minute means the same in both.
func record(raw []byte) (*recording, error) {
	type rawSeries struct {
		Metric string            `json:"metric"`
		Labels map[string]string `json:"labels"`
		Points json.RawMessage   `json:"points"`
	}
	var value struct {
		Spec struct {
			Start             time.Time    `json:"start"`
			End               time.Time    `json:"end"`
			WorkloadStartedAt *time.Time   `json:"workloadStartedAt"`
			StepSeconds       float64      `json:"stepSeconds"`
			Objective         float64      `json:"sloMilliseconds"`
			Series            []rawSeries  `json:"series"`
			Locust            *loadSummary `json:"locustSummary"`
			Context           struct {
				ConcurrentLoad []json.RawMessage `json:"concurrentLoad"`
			} `json:"runContext"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	spec := value.Spec
	start := spec.Start
	if spec.WorkloadStartedAt != nil {
		start = *spec.WorkloadStartedAt
	}
	if !spec.End.After(start) || start.IsZero() {
		return nil, errors.New("the dataset has no measured window")
	}
	type point struct {
		Timestamp time.Time `json:"timestamp"`
		Value     float64   `json:"value"`
	}
	type measured struct {
		series rawSeries
		points []point
	}
	found, known := []measured{}, []string{}
	result := &recording{length: spec.End.Sub(start), step: time.Duration(spec.StepSeconds * float64(time.Second)), first: math.MaxInt64, objective: spec.Objective, load: curves{}, services: map[string]curves{}, summary: spec.Locust, otherLoad: len(spec.Context.ConcurrentLoad) > 0}
	shortest := time.Duration(math.MaxInt64)
	for _, series := range spec.Series {
		if _, ofLoad := loadMetrics[series.Metric]; !ofLoad {
			if _, ofService := serviceMetrics[series.Metric]; !ofService || isLoadGenerator(series.Labels) {
				continue
			}
		}
		points := []point{}
		if len(series.Points) > 0 {
			if err := json.Unmarshal(series.Points, &points); err != nil {
				return nil, err
			}
		}
		points = slices.DeleteFunc(points, func(p point) bool { return p.Timestamp.Before(start) || p.Timestamp.After(spec.End) })
		if len(points) == 0 {
			continue
		}
		slices.SortFunc(points, func(a, b point) int { return a.Timestamp.Compare(b.Timestamp) })
		result.first = min(result.first, points[0].Timestamp.Sub(start))
		for index := 1; index < len(points); index++ {
			if gap := points[index].Timestamp.Sub(points[index-1].Timestamp); gap > 0 {
				shortest = min(shortest, gap)
			}
		}
		series.Points = nil
		found = append(found, measured{series, points})
		if name := cmp.Or(series.Labels["workload"], series.Labels["deployment"]); name != "" && !slices.Contains(known, name) {
			known = append(known, name)
		}
	}
	if len(found) == 0 && result.summary == nil {
		return nil, errors.New("the dataset has no measurements")
	}
	if len(found) == 0 {
		result.first = 0
	}
	if result.step <= 0 {
		result.step = min(shortest, result.length)
	}
	slices.SortFunc(known, func(a, b string) int { return cmp.Or(len(b)-len(a), strings.Compare(a, b)) })
	steps := int((result.length-result.first)/result.step) + 1
	all := []measuredSeries{}
	for _, item := range found {
		values := empty(steps)
		for _, point := range item.points {
			at := int(math.Round(float64(point.Timestamp.Sub(start)-result.first) / float64(result.step)))
			values[min(at, steps-1)] = point.Value
		}
		labels := item.series.Labels
		entry := measuredSeries{metric: item.series.Metric, values: values}
		if _, ofService := serviceMetrics[entry.metric]; ofService {
			entry.service = serviceOf(labels, known)
			if labels["pod"] != "" {
				entry.pod = labels["cluster"] + "/" + labels["pod"]
			}
			if serviceMetrics[entry.metric] == counter {
				entry.values = increases(values)
			}
		}
		all = append(all, entry)
	}
	result.addUp(all, steps)
	return result, nil
}

// addUp adds the series of each metric up, for the application and for each service.
func (r *recording) addUp(all []measuredSeries, steps int) {
	byMetric, byService := map[string][]measuredSeries{}, map[string]map[string][]measuredSeries{}
	for _, series := range all {
		byMetric[series.metric] = append(byMetric[series.metric], series)
		if series.service == "" {
			continue
		}
		if byService[series.service] == nil {
			byService[series.service] = map[string][]measuredSeries{}
		}
		byService[series.service][series.metric] = append(byService[series.service][series.metric], series)
	}
	fill := func(target curves, metrics map[string][]measuredSeries) {
		for metric, series := range metrics {
			kind, ofLoad := loadMetrics[metric]
			if !ofLoad {
				kind = serviceMetrics[metric]
			}
			target[metric] = combine(series, steps, kind == mean)
		}
		for used, given := range allowances {
			for _, allowance := range given {
				pods := map[string]bool{}
				for _, series := range metrics[allowance] {
					if series.pod != "" {
						pods[series.pod] = true
					}
				}
				entitled := slices.DeleteFunc(slices.Clone(metrics[used]), func(series measuredSeries) bool { return len(pods) > 0 && !pods[series.pod] })
				if len(entitled) > 0 && len(metrics[allowance]) > 0 {
					target[usedOf+allowance] = combine(entitled, steps, false)
				}
			}
		}
	}
	fill(r.load, byMetric)
	for service, metrics := range byService {
		target := curves{}
		fill(target, metrics)
		for _, given := range allowances {
			request, limit := sizeOfOldestPod(metrics[given[0]], metrics[given[1]], steps)
			target[podOf+given[0]], target[podOf+given[1]] = request, limit
		}
		r.services[service] = target
	}
}

func empty(steps int) []float64 {
	values := make([]float64, steps)
	for index := range values {
		values[index] = math.NaN()
	}
	return values
}

// combine adds the series up at each step, or averages them: a pod that does not exist yet
// counts for nothing.
func combine(series []measuredSeries, steps int, average bool) []float64 {
	result, counts := empty(steps), make([]int, steps)
	for _, item := range series {
		for index, value := range item.values {
			if math.IsNaN(value) {
				continue
			}
			if counts[index] == 0 {
				result[index] = 0
			}
			result[index] += value
			counts[index]++
		}
	}
	if average {
		for index, count := range counts {
			result[index] /= float64(max(count, 1))
		}
	}
	return result
}

// increases turns a lifetime counter into what it grew by at each step. What a pod already
// had counted when the run began does not belong to it.
func increases(values []float64) []float64 {
	result, previous := empty(len(values)), 0.0
	if !math.IsNaN(values[0]) {
		previous = values[0]
	}
	for index, value := range values {
		if math.IsNaN(value) {
			continue
		}
		result[index] = value - previous
		if value < previous {
			result[index] = value
		}
		previous = value
	}
	return result
}

// sizeOfOldestPod is the request and the limit of one pod of a service over time: the oldest
// one running, since a new pod still has the size of the deployment. It is the rule of the
// results page (podSizes).
func sizeOfOldestPod(requests, limits []measuredSeries, steps int) (request, limit []float64) {
	type pod struct {
		series     measuredSeries
		born, last int
	}
	pods := []pod{}
	for _, series := range requests {
		present := func(value float64) bool { return !math.IsNaN(value) }
		born := slices.IndexFunc(series.values, present)
		last := len(series.values) - 1
		for last > born && !present(series.values[last]) {
			last--
		}
		pods = append(pods, pod{series, born, last})
	}
	slices.SortFunc(pods, func(a, b pod) int {
		return cmp.Or(a.born-b.born, b.last-a.last, strings.Compare(a.series.pod, b.series.pod))
	})
	limitOf := map[string][]float64{}
	for _, series := range limits {
		limitOf[series.pod] = series.values
	}
	request, limit = empty(steps), empty(steps)
	for _, pod := range pods {
		for index := pod.born; index >= 0 && index <= pod.last; index++ {
			if !math.IsNaN(request[index]) || math.IsNaN(pod.series.values[index]) {
				continue
			}
			request[index] = pod.series.values[index]
			if values := limitOf[pod.series.pod]; values != nil {
				limit[index] = values[index]
			}
		}
	}
	return request, limit
}

// isLoadGenerator reports whether a series belongs to the load generator, which older
// datasets include. It is the rule of the results page (isLoadGeneratorSeries).
func isLoadGenerator(labels map[string]string) bool {
	return labels["app.kubernetes.io/name"] == "kubephos-load" || slices.ContainsFunc([]string{"deployment", "pod", "destination_workload", "workload", "service"}, func(label string) bool {
		return strings.HasPrefix(labels[label], "kubephos-load-")
	})
}

// podName is a pod's name: the name of its workload and what its controller adds to it.
var podName = regexp.MustCompile(`^(.+?)-(?:[bcdfghjklmnpqrstvwxz2456789]{5,10}-[a-z0-9]{5}|\d+|[a-z0-9]{5})$`)

// serviceOf is the workload a series belongs to; known are the workloads named by labels, the
// longest first, for older datasets that name only the pod.
func serviceOf(labels map[string]string, known []string) string {
	for _, label := range []string{"workload", "deployment", "statefulset", "destination_workload", "service", "operation"} {
		if labels[label] != "" {
			return labels[label]
		}
	}
	for _, name := range known {
		if strings.HasPrefix(labels["pod"], name+"-") {
			return name
		}
	}
	if match := podName.FindStringSubmatch(labels["pod"]); match != nil {
		return match[1]
	}
	return ""
}

// isInfrastructure tells the mesh apart from the services of the application. It is the rule
// of the results page (isInfrastructure).
func isInfrastructure(service string) bool {
	return slices.Contains([]string{"node-proxy", "waypoint", "ztunnel"}, service) || strings.HasPrefix(service, "gateway-") || strings.HasPrefix(service, "istio-")
}

// recordingsKept bounds the memory of Recordings: a few megabytes for each run.
const recordingsKept = 24

// Recordings keeps the last runs read, since questions about a run come one after the other
// and its dataset takes a while to read. Whoever asks for one must have been allowed to read
// its experiment.
type Recordings struct {
	mutex sync.Mutex
	kept  map[string]*recording
	order []string
}

func (r *Recordings) get(artifactID string) *recording {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	found := r.kept[artifactID]
	if found != nil {
		r.order = append(slices.DeleteFunc(r.order, func(id string) bool { return id == artifactID }), artifactID)
	}
	return found
}

func (r *Recordings) keep(artifactID string, value *recording) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if r.kept == nil {
		r.kept = map[string]*recording{}
	}
	if r.kept[artifactID] == nil {
		r.order = append(r.order, artifactID)
	}
	r.kept[artifactID] = value
	if len(r.order) > recordingsKept {
		delete(r.kept, r.order[0])
		r.order = r.order[1:]
	}
}

// recordings reads runs by their artifact, a few at a time; one that cannot be read is left
// out.
func (t Toolbox) recordings(ctx context.Context, artifactIDs []string) ([]*recording, error) {
	results := make([]*recording, len(artifactIDs))
	var waiting sync.WaitGroup
	turns := make(chan struct{}, 3)
	for index, id := range artifactIDs {
		if results[index] = t.cache.get(id); results[index] != nil {
			continue
		}
		waiting.Go(func() {
			turns <- struct{}{}
			defer func() { <-turns }()
			if ctx.Err() != nil {
				return
			}
			raw, err := t.data.Dataset(ctx, id)
			if err != nil {
				return
			}
			if value, err := record(raw); err == nil {
				results[index] = value
				t.cache.keep(id, value)
			}
		})
	}
	waiting.Wait()
	return slices.DeleteFunc(results, func(result *recording) bool { return result == nil }), ctx.Err()
}
