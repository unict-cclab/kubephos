package mcp

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEventsTellWhatHappenedAndWhen(t *testing.T) {
	run := mustRecord(t, scalingRun())
	want := []string{
		"2:00–4:00: P95 over the objective, up to 500 ms; slowed most: cart, P95 300 ms (usually 188), pods stayed 2",
		"2:00–3:00: cart: 2 pod restarts",
		"2:00: cart: 1 → 2 pods",
		"3:00: cart: 1000 → 2000 millicores of CPU limit per pod",
	}
	if found := run.events(run.whole()); !slices.Equal(found, want) {
		t.Fatalf("events:\n%s", strings.Join(found, "\n"))
	}
}

// slowAt is a run of 100 minutes, one value a minute, slow at the given ones.
func slowAt(minutes ...int) *recording {
	p95 := make([]float64, 101)
	for _, at := range minutes {
		p95[at] = 300 + float64(at)
	}
	return &recording{length: 100 * time.Minute, step: time.Minute, objective: 200, load: curves{"load.p95_response_time": p95}}
}

func TestPausesDoNotSplitAnEvent(t *testing.T) {
	run := slowAt(10, 12, 14, 50)
	if found := run.spans(run.load["load.p95_response_time"], run.whole(), 200); !slices.Equal(found, []window{{10 * time.Minute, 15 * time.Minute}, {50 * time.Minute, 51 * time.Minute}}) {
		t.Fatalf("spans: %v", found)
	}
}

func TestOnlyTheMainEventsAreToldInTheirOrder(t *testing.T) {
	run := slowAt(5, 15, 25, 35, 45, 55, 65)
	found := run.events(run.whole())
	if len(found) != latencyEvents || !strings.HasPrefix(found[0], "5:00–6:00: ") || !strings.HasPrefix(found[1], "35:00–36:00: ") || !strings.HasPrefix(found[4], "1:05:00–1:06:00: ") {
		t.Fatalf("events: %v", found)
	}
}

func TestWithoutAnObjectiveSlowIsRelativeToTheRun(t *testing.T) {
	run := slowAt()
	run.objective = 0
	curve := run.load["load.p95_response_time"]
	for at := range curve {
		curve[at] = 100
	}
	curve[20], curve[30] = 190, 250
	if found := run.events(run.whole()); !slices.Equal(found, []string{"30:00–31:00: P95 over twice its usual 100 ms, up to 250 ms"}) {
		t.Fatalf("events: %v", found)
	}
}

func TestMovesJoinStepsInTheSameDirection(t *testing.T) {
	run := &recording{length: 10 * time.Minute, step: time.Minute}
	curve := []float64{1, 1, 2, math.NaN(), 4, 4, 3, 3, 3, 3, 3}
	want := []move{{window{2 * time.Minute, 4 * time.Minute}, 1, 4}, {window{6 * time.Minute, 6 * time.Minute}, 4, 3}}
	if found := run.moves(curve, run.whole()); !slices.Equal(found, want) {
		t.Fatalf("moves: %v", found)
	}
}

func TestWhatWasNotMeasuredIsNoEvent(t *testing.T) {
	run := mustRecord(t, []byte(measuredRun))
	run.objective = 0
	if found := run.events(run.whole()); len(found) != 0 {
		t.Fatalf("events: %v", found)
	}
	encoded, _ := json.Marshal(configurationResults{})
	if strings.Contains(string(encoded), "events") {
		t.Fatalf("an empty list is told: %s", encoded)
	}
}
