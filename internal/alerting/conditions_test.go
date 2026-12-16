package alerting

import "testing"

func TestAvailabilityThresholdsAndUncertainty(t *testing.T) {
	for _, tc := range []struct {
		name, match    string
		n              int
		states         []string
		known, matched bool
	}{
		{"any", "any", 1, []string{"unreachable", "reachable"}, true, true},
		{"all", "all", 1, []string{"unreachable", "reachable"}, true, false},
		{"all matches", "all", 1, []string{"unreachable", "unreachable"}, true, true},
		{"count", "at-least", 2, []string{"unreachable", "reachable"}, true, false},
		{"count matches", "at-least", 2, []string{"unreachable", "unreachable", "reachable"}, true, true},
		{"pending check", "any", 1, []string{"checking", "reachable"}, false, false},
		{"unknown cannot recover", "all", 1, []string{"unreachable", "unknown"}, false, false},
		{"known nonmatch", "all", 1, []string{"reachable", "unknown"}, true, false},
		{"no targets", "any", 1, nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targets := []Target{}
			for _, state := range tc.states {
				targets = append(targets, Target{Status: state})
			}
			got := EvaluateAvailability(Availability{States: []string{"unreachable"}, Match: tc.match, MinimumAffected: tc.n}, targets)
			if got.Known != tc.known || got.Matched != tc.matched {
				t.Fatalf("got %+v", got)
			}
		})
	}
	if got := EvaluateAvailability(Availability{States: []string{"unknown"}, Match: "any", MinimumAffected: 1}, []Target{{Status: "unknown"}}); !got.Known || !got.Matched {
		t.Fatal(got)
	}
}
func TestConditionValidation(t *testing.T) {
	valid := Condition{Type: "availability", Availability: &Availability{States: []string{"unreachable"}, Match: "any", MinimumAffected: 1}}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []Condition{{Type: "future"}, {Type: "availability"}, {Type: "availability", ForSeconds: -1, Availability: valid.Availability}, {Type: "availability", Availability: &Availability{States: []string{"bad"}, Match: "any", MinimumAffected: 1}}, {Type: "availability", Availability: &Availability{States: []string{"unknown"}, Match: "bad", MinimumAffected: 1}}} {
		if c.Validate() == nil {
			t.Fatal("accepted invalid condition", c)
		}
	}
}
