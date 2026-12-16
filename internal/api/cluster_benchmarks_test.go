package api

import (
	"context"
	"testing"

	"kubephos.dev/kubephos/internal/clusterbenchmark"
)

// Running a benchmark starts pods on the cluster: administrators only. Reading results and
// capacity is a GET, open to the people assigned to the cluster.
func TestOnlyAdministratorsStartABenchmark(t *testing.T) {
	if userMutationAllowed("/api/v1/kubernetes-clusters/kc_1/benchmarks") {
		t.Fatal("members may start a benchmark")
	}
}

// A benchmark that panics fails on its own instead of stopping the server.
func TestABenchmarkThatPanicsFailsWithoutStoppingTheServer(t *testing.T) {
	_, err := measureSafely(context.Background(), func(context.Context, clusterbenchmark.Progress) (clusterbenchmark.Result, error) {
		var names []string
		_ = names[1]
		return clusterbenchmark.Result{}, nil
	}, func(int, string) {})
	if err == nil || err.Error() != "The benchmark stopped because of an internal error." {
		t.Fatalf("error = %v", err)
	}
}

// A multi cluster environment has a benchmark of time for each member, plus one.
func TestAClusterBenchmarkHasTimeForEveryMember(t *testing.T) {
	if clusterBenchmarkTimeout(1) != 2*benchmarkTimeout || clusterBenchmarkTimeout(3) != 4*benchmarkTimeout {
		t.Fatalf("timeouts = %s, %s", clusterBenchmarkTimeout(1), clusterBenchmarkTimeout(3))
	}
}
