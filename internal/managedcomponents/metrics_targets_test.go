package managedcomponents

import (
	"fmt"
	"testing"
)

func TestHostMetricsTargets(t *testing.T) {
	got, err := HostMetricsTargets([]string{" 192.168.1.100 ", "192.168.1.100:9100", "", "pve3.polo.local:9200"})
	if err != nil || fmt.Sprint(got) != "[192.168.1.100:9100 pve3.polo.local:9200]" {
		t.Fatalf("targets %v, %v", got, err)
	}
	for _, value := range []string{"http://192.168.1.100:9100", "192.168.1.100:0", "192.168.1.100:99999", "host/metrics", "a b", ":9100"} {
		if _, err := HostMetricsTargets([]string{value}); err == nil {
			t.Errorf("%q was accepted", value)
		}
	}
	many := make([]string, maxHostMetricsTargets+1)
	for index := range many {
		many[index] = fmt.Sprintf("host-%d", index)
	}
	if _, err := HostMetricsTargets(many); err == nil {
		t.Error("too many targets were accepted")
	}
}
