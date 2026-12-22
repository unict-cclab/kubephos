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

func listen(t *testing.T, handler http.HandlerFunc) Client {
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
	return New(socket)
}

func TestASimulationReportsItsProgressThenItsResult(t *testing.T) {
	var request Request
	client := listen(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		_, _ = w.Write([]byte(`{"done":0,"total":2}` + "\n" + `{"done":2,"total":2}` + "\n" + `{"result":{"load":[1,2],"autoscalers":[{"name":"HPA","trials":[{"slow":0.01}]}]}}` + "\n"))
	})
	seen := []int{}
	result, err := client.Simulate(context.Background(), Request{Conditions: Conditions{Load: "wave"}, Autoscalers: []Autoscaler{{Name: "HPA", HPA: &HPA{CPUUtilization: 70}}}}, func(done, _ int) { seen = append(seen, done) })
	if err != nil || len(result.Load) != 2 || result.Autoscalers[0].Trials[0].Slow != 0.01 || len(seen) != 2 || seen[1] != 2 {
		t.Fatalf("%+v %v %v", result, seen, err)
	}
	if request.Load != "wave" || request.Autoscalers[0].HPA.CPUUtilization != 70 {
		t.Fatalf("request %+v", request)
	}
}

func TestAFailedStoppedOrMissingSimulatorIsExplained(t *testing.T) {
	failing := listen(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"error":"bandit stopped"}`)) })
	if _, err := failing.Simulate(context.Background(), Request{}, func(int, int) {}); err == nil || err.Error() != "bandit stopped" {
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
	if _, err := endless.Simulate(ctx, Request{}, func(int, int) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the simulator was not told to stop")
	}
	if _, err := New(filepath.Join(t.TempDir(), "none")).Reference(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("%v", err)
	}
}
