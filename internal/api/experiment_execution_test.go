package api

import (
	"reflect"
	"testing"

	"kubephos.dev/kubephos/internal/plugins"
)

func TestAutoscalersStartOnAReadyApplicationBeforeTheTraffic(t *testing.T) {
	manifests := []plugins.Manifest{}
	for _, capability := range []string{"load.session.control", "metrics.timeseries.collect", "descheduler.kubernetes.install", "autoscaler.kubernetes.install", "scheduler.kubernetes.install", "chaos.network.zones"} {
		manifests = append(manifests, plugins.Manifest{Capabilities: []string{capability}})
	}
	before, after := orderAroundDeployment(manifests)
	if !reflect.DeepEqual(before, []int{4, 5}) || !reflect.DeepEqual(after, []int{3, 2, 0, 1}) {
		t.Fatalf("unexpected order: %v before the deployment, %v after", before, after)
	}
}
