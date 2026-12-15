package api

import "testing"

// Running a benchmark starts pods on the cluster: administrators only. Reading results and
// capacity is a GET, open to the people assigned to the cluster.
func TestOnlyAdministratorsStartABenchmark(t *testing.T) {
	if userMutationAllowed("/api/v1/kubernetes-clusters/kc_1/benchmarks") {
		t.Fatal("members may start a benchmark")
	}
}
