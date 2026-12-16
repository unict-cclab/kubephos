package api

import (
	"encoding/json"
	"slices"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

// A benchmark publishes the missing images to the Harbor of every member, each once.
func TestTheHarborsOfAClusterAreListedOncePerMember(t *testing.T) {
	for spec, want := range map[string][]string{
		`{"harborId":"harbor-a"}`: {"harbor-a"},
		`{"mode":"multi","members":[{"connectionId":"pve-1","harborId":"harbor-a"},{"connectionId":"pve-2","harborId":"harbor-b"},{"connectionId":"pve-3","harborId":"harbor-a"},{"connectionId":"pve-4"}]}`: {"harbor-a", "harbor-b"},
		`{"mode":"multi","harborId":"harbor-env","members":[{},{"connectionId":"pve-2","harborId":"harbor-b"}]}`:                                                                                             {"harbor-env", "harbor-b"},
		`{}`:     nil,
		`broken`: nil,
	} {
		if got := clusterHarbors(domain.ManagedResource{Spec: json.RawMessage(spec)}); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", spec, got, want)
		}
	}
}
