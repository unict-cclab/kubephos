package metricscollector

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestARunKeepsWhatTheSimulatorLearnsTheClusterFrom(t *testing.T) {
	start := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Minute)
	at := func(index int) int64 { return start.Add(time.Duration(index) * calibrationStep).Unix() }
	matrix := func(items ...string) string {
		return `{"status":"success","data":{"resultType":"matrix","result":[` + strings.Join(items, ",") + `]}}`
	}
	line := func(labels string, first int, values ...string) string {
		points := []string{}
		for index, value := range values {
			points = append(points, fmt.Sprintf(`[%d,"%s"]`, at(first+index), value))
		}
		return `{"metric":{` + labels + `},"values":[` + strings.Join(points, ",") + `]}`
	}
	vector := func(items ...string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(items, ",") + `]}}`
	}
	missing := ""
	runner := &fakeRunner{now: end, override: func(_, query string) (string, bool, error) {
		if missing != "" && strings.Contains(query, missing) {
			return matrix(), true, nil
		}
		switch {
		case strings.Contains(query, "kube_pod_info"):
			return vector(`{"metric":{"node":"n1","host_ip":"10.0.0.1"},"value":[1,"1"]}`), true, nil
		case strings.Contains(query, "kube_node_status_allocatable"):
			return vector(`{"metric":{"node":"n1","resource":"cpu"},"value":[1,"8"]}`, `{"metric":{"node":"n1","resource":"memory"},"value":[1,"17179869184"]}`), true, nil
		case strings.Contains(query, "group_left"):
			return vector(`{"metric":{"resource":"cpu"},"value":[1,"0.5"]}`), true, nil
		case strings.Contains(query, "kubephos_load_requests_total"):
			return matrix(line("", 0, "100", "110", "120", "130", "140")), true, nil
		case strings.Contains(query, "duration_milliseconds_bucket"):
			return matrix(line(`"le":"500.0"`, 0, "99", "99", "99", "99", "90"), line(`"le":"+Inf"`, 0, "100", "100", "100", "100", "100")), true, nil
		case strings.Contains(query, "node_cpu"), strings.Contains(query, "node_pressure"):
			if !strings.Contains(query, `instance=~"(10[.]0[.]0[.]1):.*"`) {
				t.Errorf("another node is measured: %s", query)
			}
			return matrix(line("", 0, "2", "2", "2", "2", "2")), true, nil
		case strings.Contains(query, "kube_pod_start_time"):
			return matrix(line(`"pod":"front-2"`, 2, "1000", "1000")), true, nil
		case strings.Contains(query, "kube_pod_status_ready_time"):
			return matrix(line(`"pod":"front-2"`, 3, "1012", "1012")), true, nil
		case strings.Contains(query, "by (pod)"):
			return matrix(line(`"pod":"front-1"`, 0, "0.1", "0.1", "0.1", "0.123456789", "0.1"), line(`"pod":"front-2"`, 2, "0.2", "0.2"), line(`"pod":"cache-1"`, 0, "1")), true, nil
		}
		return "", false, nil
	}}
	plugin := Plugin{Runner: runner}
	var deployment applicationDeployment
	deployment.Spec.Namespace = "shop"
	deployment.Spec.Workloads = append(deployment.Spec.Workloads, struct {
		Name   string   `json:"name"`
		Traits []string `json:"traits"`
	}{"front", []string{"scalable"}}, struct {
		Name   string   `json:"name"`
		Traits []string `json:"traits"`
	}{"cache", []string{"schedulable"}})
	pods := map[string]podWorkload{"front-1": {Workload: "front", Node: "n1"}, "front-2": {Workload: "front", Node: "n1"}, "cache-1": {Workload: "cache", Node: "n2"}}
	collect := func() (*calibrationRun, error) {
		return plugin.collectCalibration(context.Background(), clusterConnection{}, deployment, observabilityCapability{}, serviceEndpoint{}, start, end, pods, map[string]float64{"front": 1})
	}
	run, err := collect()
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Nodes) != 1 || run.Nodes[0] != (calibrationNode{8, 16}) || run.Reserved.Cores != .5 || len(run.RPS) != 5 || *run.RPS[4] != 140 || *run.Slow[4] != .1 {
		t.Fatalf("run %+v", run)
	}
	// The cache cannot be scaled, so the simulator does not model it.
	if len(run.Pods) != 2 || run.Pods[0].Service != "front" || len(run.Pods[0].CPU) != 5 || *run.Pods[0].CPU[3] != .12346 || run.Pods[0].StartSeconds != nil {
		t.Fatalf("pods %+v", run.Pods)
	}
	if late := run.Pods[1]; late.First != 2 || len(late.Request) != 2 || late.StartSeconds == nil || *late.StartSeconds != 12 {
		t.Fatalf("new pod %+v", late)
	}
	missing = "node_pressure"
	if _, err := collect(); err == nil || !strings.Contains(err.Error(), "nodeWaiting") {
		t.Fatalf("a run without node pressure: %v", err)
	}
}

func TestTheShareOfRequestsOfAServiceIsRelativeToTheLoad(t *testing.T) {
	series := func(metric, workload string, value float64) metricSeries {
		return metricSeries{Metric: metric, Labels: map[string]string{"destination_workload": workload}, Points: []metricPoint{{Value: value}}}
	}
	shares := calibrationShares([]metricSeries{series("load.achieved_rps", "", 100), series("application.request_rps", "cart", 40), series("application.request_rps", "catalog", 700)})
	if shares["cart"] != .4 || shares["catalog"] != 1 {
		t.Fatalf("%v", shares)
	}
}
