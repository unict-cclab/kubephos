package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func listen(t *testing.T, handler http.HandlerFunc) Engine {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "s.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	return NewEngine(socket)
}

func TestASimulationReportsItsProgressThenItsResult(t *testing.T) {
	var request Request
	client := listen(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		_, _ = w.Write([]byte(`{"done":0,"total":2}` + "\n" + `{"done":1.5,"total":2}` + "\n" + `{"result":{"load":[1,2],"autoscalers":[{"name":"HPA","trials":[{"slow":0.01}]}]}}` + "\n"))
	})
	seen := []float64{}
	result, err := client.Simulate(context.Background(), Request{Conditions: Conditions{Load: Load{Shape: "wave"}}, Autoscalers: []Autoscaler{{Name: "HPA", HPA: &HPA{CPUUtilization: 70}}}}, func(done float64, _ int) { seen = append(seen, done) })
	if err != nil || len(result.Load) != 2 || result.Autoscalers[0].Trials[0].Slow != 0.01 || len(seen) != 2 || seen[1] != 1.5 {
		t.Fatalf("%+v %v %v", result, seen, err)
	}
	if request.Load.Shape != "wave" || request.Autoscalers[0].HPA.CPUUtilization != 70 {
		t.Fatalf("request %+v", request)
	}
}

func TestASimulationOfSchedulersOnManyClustersTellsWhereThePodsWere(t *testing.T) {
	var request map[string]json.RawMessage
	client := listen(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		_, _ = w.Write([]byte(`{"result":{"schedulers":[{"name":"Kubernetes","placement":{"imbalance":0.2,"milliseconds":12.5,"nodes":[{"name":"rome-node-1","cluster":"rome","pods":{"web":3}}]}}]}}` + "\n"))
	})
	result, err := client.Simulate(context.Background(), Request{
		World:      World{Clusters: []Member{{Name: "rome"}, {Name: "milan"}}, Links: []Link{{Clusters: [2]string{"rome", "milan"}, RTTMilliseconds: 25}}},
		Schedulers: []Scheduler{{Name: "Kubernetes", Scoring: "LeastAllocated"}},
	}, func(float64, int) {})
	if err != nil || len(result.Schedulers) != 1 {
		t.Fatalf("%+v %v", result, err)
	}
	if placement := result.Schedulers[0].Placement; placement.Imbalance != 0.2 || placement.Milliseconds != 12.5 || placement.Nodes[0].Cluster != "rome" || placement.Nodes[0].Pods["web"] != 3 {
		t.Fatalf("%+v", placement)
	}
	if string(request["links"]) != `[{"clusters":["rome","milan"],"rttMilliseconds":25}]` {
		t.Fatalf("request %s", request)
	}
	if string(request["schedulers"]) != `[{"name":"Kubernetes","scoring":"LeastAllocated"}]` || request["autoscalers"] != nil {
		t.Fatalf("request %s", request)
	}
}

func TestDeschedulersAreComparedWithNone(t *testing.T) {
	var request map[string]json.RawMessage
	client := listen(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		_, _ = w.Write([]byte(`{"result":{"deschedulers":[{"name":"None"},{"name":"Duplicates","placement":{"evictions":4}}]}}` + "\n"))
	})
	result, err := client.Simulate(context.Background(), Request{Deschedulers: []Descheduler{{Name: "None"}, {Name: "Duplicates", Plugins: map[string]json.RawMessage{"RemoveDuplicates": json.RawMessage(`{}`)}, Interval: 60}}}, func(float64, int) {})
	if err != nil || len(result.Deschedulers) != 2 || result.Deschedulers[1].Placement.Evictions != 4 {
		t.Fatalf("%+v %v", result, err)
	}
	if string(request["deschedulers"]) != `[{"name":"None"},{"name":"Duplicates","plugins":{"RemoveDuplicates":{}},"interval":60}]` {
		t.Fatalf("request %s", request)
	}
}

func TestAFailedStoppedOrMissingSimulatorIsExplained(t *testing.T) {
	failing := listen(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"error":"bandit stopped"}`)) })
	if _, err := failing.Simulate(context.Background(), Request{}, func(float64, int) {}); err == nil || err.Error() != "bandit stopped" {
		t.Fatalf("%v", err)
	}
	gone := make(chan struct{})
	endless := listen(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server notices who leaves only after the request
		_, _ = w.Write([]byte(`{"done":0,"total":2}` + "\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(gone)
	})
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := endless.Simulate(ctx, Request{}, func(float64, int) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the simulator was not told to stop")
	}
	if _, err := NewEngine(filepath.Join(t.TempDir(), "none")).Reference(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("%v", err)
	}
}

func TestACalibrationReturnsAProfileOrWhyTheRunsAreNotEnough(t *testing.T) {
	client := listen(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Runs []int }
		_ = json.NewDecoder(r.Body).Decode(&request)
		if len(request.Runs) == 0 {
			w.WriteHeader(422)
			_, _ = w.Write([]byte(`{"error":"The runs are too short."}`))
			return
		}
		_, _ = w.Write([]byte(`{"nodes":{}}`))
	})
	if profile, err := client.Calibrate(context.Background(), []json.RawMessage{[]byte("1")}); err != nil || string(profile) != `{"nodes":{}}` {
		t.Fatalf("%s %v", profile, err)
	}
	if _, err := client.Calibrate(context.Background(), nil); !errors.Is(err, ErrNotEnough) || err.Error() != "The runs are too short." {
		t.Fatalf("%v", err)
	}
}
