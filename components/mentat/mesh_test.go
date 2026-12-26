package main

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestMeshPeersAreClassifiedByActualPodNetworks(t *testing.T) {
	clusters, err := meshClusters(`[{"name":"a","podCIDR":"10.64.0.0/16"},{"name":"b","podCIDR":"10.65.0.0/16"}]`)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ ip, cluster string }{{"10.64.3.7", "a"}, {"10.65.4.8", "b"}, {"192.168.1.10", ""}, {"invalid", ""}} {
		if got := meshPeerCluster(test.ip, clusters); got != test.cluster {
			t.Fatalf("%s mapped to %s", test.ip, got)
		}
	}
}
func TestMeshProbeConfigurationRejectsInvalidNetworks(t *testing.T) {
	for _, raw := range []string{`[]`, `[{"name":"a","podCIDR":"bad"},{"name":"b","podCIDR":"10.65.0.0/16"}]`} {
		if _, err := meshClusters(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestMeshProbesCoverEveryClusterOfTheLargestEnvironment(t *testing.T) {
	configuration := func(count int) string {
		clusters := []meshCluster{}
		for index := 1; index <= count; index++ {
			clusters = append(clusters, meshCluster{Name: fmt.Sprintf("cluster-%d", index), PodCIDR: fmt.Sprintf("10.%d.0.0/16", 63+index)})
		}
		raw, _ := json.Marshal(clusters)
		return string(raw)
	}
	clusters, err := meshClusters(configuration(maxMeshClusters))
	if err != nil || len(clusters) != 8 || meshPeerCluster("10.71.0.5", clusters) != "cluster-8" {
		t.Fatalf("eight clusters: %v %v", clusters, err)
	}
	if _, err := meshClusters(configuration(maxMeshClusters + 1)); err == nil {
		t.Fatal("accepted more clusters than the mesh connects")
	}
}
