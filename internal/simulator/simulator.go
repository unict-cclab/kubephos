// Package simulator talks to the KubePhos simulator (components/simulator), which tries
// autoscalers against a model of a cluster. It runs in a container of its own, without
// network or credentials, because it runs the code of the autoscalers; KubePhos reaches it
// through a Unix socket on a volume they share.
package simulator

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
)

// ErrUnavailable means that the simulator is not running.
var ErrUnavailable = errors.New("The simulator is not available. Check that its container is running.")

// resultLimit bounds what is read from the simulator, whose autoscalers are not trusted.
const resultLimit = 16 << 20

// Loads are the traffic shapes of the simulator.
var Loads = []string{"wave", "slow-wave", "steps", "spikes", "ramp", "day", "low", "mixed"}

// HPA is a Kubernetes Horizontal Pod Autoscaler on CPU utilization.
type HPA struct {
	CPUUtilization int `json:"cpuUtilization"`
	MinReplicas    int `json:"minReplicas"`
	MaxReplicas    int `json:"maxReplicas"`
}

// Autoscaler is an HPA, or the Python code of a repository with what a run passes to it.
type Autoscaler struct {
	Name        string            `json:"name"`
	HPA         *HPA              `json:"hpa,omitempty"`
	Files       map[string]string `json:"files,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	Interval    int               `json:"interval,omitempty"`
}

// Conditions are what every autoscaler of a simulation faces.
type Conditions struct {
	Load   string `json:"load"`
	Hours  int    `json:"hours"`
	Trials int    `json:"trials"`
	// AppChanges makes four services heavier halfway; SharedNodes adds other workloads
	// on the nodes; OtherApps invents another application at every repetition.
	AppChanges  bool `json:"appChanges"`
	SharedNodes bool `json:"sharedNodes"`
	OtherApps   bool `json:"otherApps"`
	// HPA is what the autoscalers are compared with.
	HPA HPA `json:"hpa"`
}

type Request struct {
	Conditions
	Autoscalers []Autoscaler `json:"autoscalers"`
}

// Result is what every autoscaler did, in the order of the request.
type Result struct {
	// Load is the requests per second, minute by minute.
	Load        []float64 `json:"load"`
	Autoscalers []Outcome `json:"autoscalers"`
}

type Outcome struct {
	Name     string            `json:"name"`
	Trials   []Trial           `json:"trials"`
	Series   map[string]Series `json:"series"`
	Services []Service         `json:"services"`
}

// Trial holds the means of one repetition after its first hour.
type Trial struct {
	Slow   float64 `json:"slow"`
	Cost   float64 `json:"cost"`
	Cores  float64 `json:"cores"`
	Memory float64 `json:"memory"`
	Pods   float64 `json:"pods"`
	Born   float64 `json:"born"`
}

// Series is a measure minute by minute: what is typical, and the middle half of the repetitions.
type Series struct {
	Middle []float64 `json:"middle"`
	Low    []float64 `json:"low"`
	High   []float64 `json:"high"`
}

type Service struct {
	Name        string  `json:"name"`
	Pods        float64 `json:"pods"`
	CPURequest  float64 `json:"cpuRequest"`
	Utilization float64 `json:"utilization"`
}

// Reference is the cluster the model is calibrated on, and how close it gets to it.
type Reference struct {
	Description string `json:"description"`
	Hardware    struct {
		Nodes     int     `json:"nodes"`
		Cores     float64 `json:"cores"`
		MemoryGiB float64 `json:"memoryGiB"`
		CPU       string  `json:"cpu"`
	} `json:"hardware"`
	Validation []struct {
		Name      string     `json:"name"`
		Slow      [2]float64 `json:"slow"`
		SlowRange [2]float64 `json:"slowRange"`
		Pods      [2]float64 `json:"pods"`
		Born      [2]float64 `json:"born"`
	} `json:"validation"`
}

type Client struct{ http *http.Client }

// New returns a client of the simulator that listens on the socket.
func New(socket string) Client {
	return Client{http: &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

func (c Client) Reference(ctx context.Context) (Reference, error) {
	var reference Reference
	response, err := c.send(ctx, http.MethodGet, "/reference", nil)
	if err != nil {
		return reference, err
	}
	defer response.Body.Close()
	return reference, json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&reference)
}

// Simulate runs the autoscalers and reports how many repetitions are done. Canceling the
// context stops the simulator too.
func (c Client) Simulate(ctx context.Context, request Request, progress func(done, total int)) (Result, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return Result{}, err
	}
	response, err := c.send(ctx, http.MethodPost, "/simulations", body)
	if err != nil {
		return Result{}, err
	}
	defer response.Body.Close()
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(make([]byte, 64<<10), resultLimit)
	for lines.Scan() {
		var line struct {
			Done   int     `json:"done"`
			Total  int     `json:"total"`
			Error  string  `json:"error"`
			Result *Result `json:"result"`
		}
		if json.Unmarshal(lines.Bytes(), &line) != nil {
			return Result{}, errors.New("The simulator sent an answer that could not be read.")
		}
		switch {
		case line.Error != "":
			return Result{}, errors.New(line.Error)
		case line.Result != nil:
			return *line.Result, nil
		case line.Total > 0:
			progress(line.Done, line.Total)
		}
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	return Result{}, errors.New("The simulator stopped before the end.")
}

func (c Client) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, "http://simulator"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	response, err := c.http.Do(request)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	if response.StatusCode == http.StatusOK {
		return response, nil
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusConflict {
		return nil, errors.New("The simulator is still finishing another simulation. Try again in a moment.")
	}
	return nil, fmt.Errorf("The simulator answered with status %d.", response.StatusCode)
}
