package api

import (
	"encoding/json"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

func TestLatencyAddsOnlyWhatTheRealNetworkLacks(t *testing.T) {
	members := []managedKubernetesClusterInput{{Name: "milano", ConnectionID: "minis"}, {Name: "roma", ConnectionID: "minis"}, {Name: "cloud", ConnectionID: "polo"}}
	link := func(a, b string, rtt float64) clusterLatencyLink {
		return clusterLatencyLink{Clusters: []string{a, b}, RTTMilliseconds: rtt}
	}
	delays, err := meshLatency(&environmentLatency{CrossConnectionRTTMilliseconds: 0.9, Links: []clusterLatencyLink{link("roma", "milano", 10), link("milano", "cloud", 2), link("roma", "cloud", 0.5)}}, members)
	if err != nil {
		t.Fatal(err)
	}
	// Roma and the cloud are already farther apart than asked: nothing can be removed.
	if got, _ := json.Marshal(delays); string(got) != `[{"clusters":["milano","roma"],"delayMilliseconds":5},{"clusters":["cloud","milano"],"delayMilliseconds":0.55}]` {
		t.Fatalf("delays %s", got)
	}
	if delays, err := meshLatency(nil, members); delays != nil || err != nil {
		t.Fatalf("an environment without latency: %v %v", delays, err)
	}
	for name, links := range map[string][]clusterLatencyLink{
		"unknown cluster": {link("milano", "torino", 1)},
		"itself":          {link("milano", "milano", 1)},
		"negative":        {link("milano", "roma", -1)},
		"twice":           {link("milano", "roma", 1), link("roma", "milano", 2)},
	} {
		if _, err := meshLatency(&environmentLatency{Links: links}, members); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestLatencyFollowsTheClustersOfTheEnvironment(t *testing.T) {
	latency := func(definition domain.PipelineDefinition) string {
		var spec struct {
			Latency json.RawMessage `json:"latency"`
		}
		_ = json.Unmarshal(stageByID(t, definition, "mesh").Spec, &spec)
		return string(spec.Latency)
	}
	source := threeMemberFixture(t)
	definition, err := withMeshLatency(source, []map[string]any{{"clusters": []string{"fleet-1", "fleet-2"}, "delayMilliseconds": 5}, {"clusters": []string{"fleet-1", "fleet-3"}, "delayMilliseconds": 7}})
	if err != nil {
		t.Fatal(err)
	}
	added, err := memberAdditionDefinition(definition, memberStagesFixture(), managedKubernetesClusterInput{Name: "fleet-4", ClusterID: 4})
	if err != nil || latency(added) != latency(definition) {
		t.Fatalf("adding a cluster changed the latencies: %s %v", latency(added), err)
	}
	removed, err := memberRemovalDefinition(definition, 3, 1)
	if err != nil || latency(removed) != `[{"clusters":["fleet-1","fleet-3"],"delayMilliseconds":7}]` {
		t.Fatalf("after removing fleet-2: %s %v", latency(removed), err)
	}
	cleared, err := withMeshLatency(definition, nil)
	if err != nil || latency(cleared) != "" || len(cleared.Stages) != len(source.Stages) {
		t.Fatalf("cleared latencies: %s %v", latency(cleared), err)
	}
	saved := &environmentLatency{Links: []clusterLatencyLink{{Clusters: []string{"a", "b"}}, {Clusters: []string{"b", "c"}}}}
	if kept := saved.withoutCluster("a"); len(kept.Links) != 1 || len(saved.Links) != 2 {
		t.Fatalf("saved latencies %+v %+v", kept, saved)
	}
}
