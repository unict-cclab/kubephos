package metricscollector

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// calibrationRun is what the simulator learns a cluster from (simulator/engine,
// calibrate.py): the load, the nodes and every pod of the services an autoscaler can
// scale, one sample every calibrationStep. Rates are means over one minute whatever the
// resolution of the dataset, so that runs compare. A missing sample is null.
type calibrationRun struct {
	Nodes []calibrationNode `json:"nodes"`
	// Reserved is what the pods of other namespaces reserve on the nodes.
	Reserved     calibrationNode    `json:"reserved"`
	RPS          []*float64         `json:"rps"`
	Slow         []*float64         `json:"slow"`
	NodeCPU      []*float64         `json:"nodeCpu"`
	NodeWaiting  []*float64         `json:"nodeWaiting"`
	RequestShare map[string]float64 `json:"requestShare"`
	Pods         []calibrationPod   `json:"pods"`
}

type calibrationNode struct {
	Cores     float64 `json:"cores"`
	MemoryGiB float64 `json:"memoryGiB"`
}

// calibrationPod holds the samples of a pod from First, the one in which it appears.
type calibrationPod struct {
	Service       string     `json:"service"`
	First         int        `json:"first"`
	CPU           []*float64 `json:"cpu"`
	Waiting       []*float64 `json:"waiting"`
	Request       []*float64 `json:"request"`
	Limit         []*float64 `json:"limit"`
	MemoryRequest []*float64 `json:"memoryRequest"`
	Memory        float64    `json:"memory"`
	StartSeconds  *float64   `json:"startSeconds"`
}

const (
	calibrationStep = 30 * time.Second
	// calibrationWindow bounds what a long run keeps: more teaches little.
	calibrationWindow = 4 * time.Hour
	// slowBucket is the upper bound, in milliseconds, of the requests that are not slow.
	slowBucket = "500"
)

// collectCalibration is best effort: a run without it is complete, but teaches the
// simulator nothing.
func (plugin Plugin) collectCalibration(ctx context.Context, cluster clusterConnection, deployment applicationDeployment, capability observabilityCapability, endpoint serviceEndpoint, start, end time.Time, pods map[string]podWorkload, requestShare map[string]float64) (*calibrationRun, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if end.Sub(start) > calibrationWindow {
		end = start.Add(calibrationWindow)
	}
	services, nodeNames := map[string]string{}, []string{}
	for _, workload := range deployment.Spec.Workloads {
		if !slices.Contains(workload.Traits, "scalable") {
			continue
		}
		for pod, owner := range pods {
			if owner.Workload == workload.Name {
				services[pod] = workload.Name
				if owner.Node != "" && !slices.Contains(nodeNames, owner.Node) {
					nodeNames = append(nodeNames, owner.Node)
				}
			}
		}
	}
	if len(services) == 0 || len(nodeNames) == 0 {
		return nil, errors.New("no pods of scalable services were found")
	}
	slices.Sort(nodeNames)
	run := &calibrationRun{RequestShare: requestShare}
	addresses, err := plugin.calibrationNodes(ctx, cluster, deployment, capability, endpoint, nodeNames, start, end, run)
	if err != nil {
		return nil, err
	}

	namespace := `namespace=` + strconv.Quote(deployment.Spec.Namespace)
	container := namespace + `,container!="",container!="POD",container!="istio-proxy"`
	instances := `instance=~"(` + strings.ReplaceAll(strings.Join(addresses, "|"), ".", "[.]") + `):.*"`
	queries := map[string]string{
		"rps":           `sum(rate(kubephos_load_requests_total{` + namespace + `}[1m]))`,
		"buckets":       `sum by (le) (rate(kubephos_load_duration_milliseconds_bucket{` + namespace + `,le=~"` + slowBucket + `([.]0)?|[+]Inf"}[1m]))`,
		"nodeCPU":       `sum(rate(node_cpu_seconds_total{mode!="idle",` + instances + `}[1m]))`,
		"nodeWaiting":   `avg(rate(node_pressure_cpu_waiting_seconds_total{` + instances + `}[1m]))`,
		"cpu":           `sum by (pod) (rate(container_cpu_usage_seconds_total{` + container + `}[1m]))`,
		"waiting":       `max by (pod) (rate(container_pressure_cpu_waiting_seconds_total{` + container + `}[1m]))`,
		"memory":        `sum by (pod) (container_memory_working_set_bytes{` + container + `}) / 1048576`,
		"request":       `sum by (pod) (kube_pod_container_resource_requests{` + container + `,resource="cpu"})`,
		"limit":         `sum by (pod) (kube_pod_container_resource_limits{` + container + `,resource="cpu"})`,
		"memoryRequest": `sum by (pod) (kube_pod_container_resource_requests{` + container + `,resource="memory"}) / 1048576`,
		"born":          `min by (pod) (kube_pod_start_time{` + namespace + `})`,
		"ready":         `min by (pod) (kube_pod_status_ready_time{` + namespace + `})`,
	}
	found := map[string][]metricSeries{}
	var lock sync.Mutex
	var group sync.WaitGroup
	var failed error
	for name, query := range queries {
		group.Go(func() {
			raw, err := plugin.runner().Run(ctx, cluster.Spec.Kubeconfig, "get", "--raw="+rangeQueryPath(capability, endpoint, query, start, end, calibrationStep))
			var series []metricSeries
			if err == nil {
				series, err = decodeMatrix(raw, metricDefinition{ID: name}, start, end)
			}
			lock.Lock()
			defer lock.Unlock()
			found[name] = series
			if err != nil && failed == nil {
				failed = fmt.Errorf("%s: %w", name, err)
			}
		})
	}
	group.Wait()
	if failed != nil {
		return nil, failed
	}
	for _, name := range []string{"rps", "buckets", "nodeCPU", "nodeWaiting", "cpu", "waiting", "request"} {
		if len(found[name]) == 0 {
			return nil, fmt.Errorf("the cluster has no metric for %s", name)
		}
	}

	size := int(end.Sub(start)/calibrationStep) + 1
	line := func(series metricSeries) []*float64 { return calibrationLine(series, start, size) }
	run.RPS, run.NodeCPU, run.NodeWaiting = line(found["rps"][0]), line(found["nodeCPU"][0]), line(found["nodeWaiting"][0])
	run.Slow = make([]*float64, size)
	var all, fast []*float64
	for _, bucket := range found["buckets"] {
		if bucket.Labels["le"] == "+Inf" {
			all = line(bucket)
		} else {
			fast = line(bucket)
		}
	}
	for index := range run.Slow {
		if all != nil && fast != nil && all[index] != nil && fast[index] != nil && *all[index] > 0 {
			value := calibrationNumber(1 - *fast[index] / *all[index])
			run.Slow[index] = &value
		}
	}

	byPod := map[string]map[string]metricSeries{}
	for name, series := range found {
		for _, item := range series {
			if pod := item.Labels["pod"]; services[pod] != "" && len(item.Points) > 0 {
				if byPod[pod] == nil {
					byPod[pod] = map[string]metricSeries{}
				}
				byPod[pod][name] = item
			}
		}
	}
	for pod, series := range byPod {
		request := line(series["request"])
		first := slices.IndexFunc(request, func(value *float64) bool { return value != nil })
		if first < 0 {
			continue
		}
		last := size - 1
		for request[last] == nil {
			last--
		}
		part := func(name string) []*float64 { return line(series[name])[first : last+1] }
		item := calibrationPod{Service: services[pod], First: first, CPU: part("cpu"), Waiting: part("waiting"), Request: request[first : last+1], Limit: part("limit"), MemoryRequest: part("memoryRequest")}
		for _, point := range series["memory"].Points {
			item.Memory = math.Max(item.Memory, calibrationNumber(point.Value))
		}
		if born, ready := series["born"].Points, series["ready"].Points; len(born) > 0 && len(ready) > 0 && ready[0].Value > born[0].Value && first > 1 {
			seconds := ready[0].Value - born[0].Value
			item.StartSeconds = &seconds
		}
		run.Pods = append(run.Pods, item)
	}
	slices.SortFunc(run.Pods, func(a, b calibrationPod) int {
		if a.First != b.First {
			return a.First - b.First
		}
		return strings.Compare(a.Service, b.Service)
	})
	return run, nil
}

// calibrationNodes reads the size of the nodes that ran the services, what other
// namespaces reserve on them, and returns their addresses.
func (plugin Plugin) calibrationNodes(ctx context.Context, cluster clusterConnection, deployment applicationDeployment, capability observabilityCapability, endpoint serviceEndpoint, names []string, start, end time.Time, run *calibrationRun) ([]string, error) {
	nodes := `node=~"` + strings.ReplaceAll(strings.Join(names, "|"), ".", "[.]") + `"`
	namespace := strconv.Quote(deployment.Spec.Namespace)
	window := `[` + strconv.Itoa(int(end.Sub(start).Seconds())+60) + `s]`
	hosts, err := plugin.instantQuery(ctx, cluster, capability, endpoint, `max by (node, host_ip) (max_over_time(kube_pod_info{namespace=`+namespace+`,`+nodes+`}`+window+`))`, end)
	if err != nil {
		return nil, err
	}
	addresses := []string{}
	for _, host := range hosts {
		if address := host.Labels["host_ip"]; address != "" && !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	slices.Sort(addresses)
	sizes, err := plugin.instantQuery(ctx, cluster, capability, endpoint, `max by (node, resource) (max_over_time(kube_node_status_allocatable{resource=~"cpu|memory",`+nodes+`}`+window+`))`, end)
	if err != nil {
		return nil, err
	}
	byNode := map[string]*calibrationNode{}
	for _, size := range sizes {
		node := byNode[size.Labels["node"]]
		if node == nil {
			node = &calibrationNode{}
			byNode[size.Labels["node"]] = node
		}
		node.set(size)
	}
	for _, name := range names {
		if node := byNode[name]; node != nil && node.Cores > 0 && node.MemoryGiB > 0 {
			run.Nodes = append(run.Nodes, *node)
		}
	}
	if len(addresses) == 0 || len(run.Nodes) != len(names) {
		return nil, errors.New("the size of the nodes is unknown")
	}
	at := start.Add(10 * time.Minute)
	if at.After(end) {
		at = end
	}
	reserved, err := plugin.instantQuery(ctx, cluster, capability, endpoint, `sum by (resource) (kube_pod_container_resource_requests{resource=~"cpu|memory",namespace!=`+namespace+`,`+nodes+`} * on (namespace, pod) group_left () (kube_pod_status_phase{phase="Running"} == 1))`, at)
	if err != nil {
		return nil, err
	}
	for _, item := range reserved {
		run.Reserved.set(item)
	}
	return addresses, nil
}

func (node *calibrationNode) set(sample vectorSample) {
	if sample.Labels["resource"] == "cpu" {
		node.Cores = calibrationNumber(sample.Value)
	} else {
		node.MemoryGiB = calibrationNumber(sample.Value / (1 << 30))
	}
}

func calibrationLine(series metricSeries, start time.Time, size int) []*float64 {
	line := make([]*float64, size)
	for _, point := range series.Points {
		if index := int(point.Timestamp.Sub(start).Round(calibrationStep) / calibrationStep); index >= 0 && index < size {
			value := calibrationNumber(point.Value)
			line[index] = &value
		}
	}
	return line
}

// calibrationNumber keeps five digits: the rest is noise that only takes space.
func calibrationNumber(value float64) float64 {
	rounded, err := strconv.ParseFloat(strconv.FormatFloat(value, 'g', 5, 64), 64)
	if err != nil || math.IsNaN(rounded) || math.IsInf(rounded, 0) {
		return 0
	}
	return rounded
}

// calibrationShares tells which part of the requests of the load reaches each service.
func calibrationShares(series []metricSeries) map[string]float64 {
	mean := func(points []metricPoint) float64 {
		total := 0.0
		for _, point := range points {
			total += point.Value
		}
		return total / math.Max(1, float64(len(points)))
	}
	load := 0.0
	for _, item := range series {
		if item.Metric == "load.achieved_rps" {
			load = mean(item.Points)
		}
	}
	shares := map[string]float64{}
	for _, item := range series {
		if name := item.Labels["destination_workload"]; item.Metric == "application.request_rps" && name != "" && load > 0 {
			shares[name] = calibrationNumber(math.Min(1, mean(item.Points)/load))
		}
	}
	return shares
}
