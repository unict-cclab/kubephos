// Package simulator tries autoscalers against a model of a cluster, before a run takes a
// real one. It is a beta, for administrators only. This folder holds all of it but the page
// and the seams README.md lists.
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

// ErrNotEnough means that the runs cannot calibrate a cluster.
var ErrNotEnough = errors.New("not enough data")

// shapes are the traffic shapes of the simulator.
var shapes = []string{"wave", "steps", "spikes", "ramp", "steady", "mixed"}

// maxRPS is the highest rate a simulation can have.
const maxRPS = 100000

// Load is a traffic shape between two rates, in requests per second. Period is how long,
// in minutes, it takes to repeat; Spike how long the high part of spikes lasts.
type Load struct {
	Shape  string  `json:"shape"`
	Low    float64 `json:"low"`
	High   float64 `json:"high"`
	Period float64 `json:"period"`
	Spike  float64 `json:"spike"`
}

// Hardware is the size of the application nodes of a cluster, all together.
type Hardware struct {
	Nodes     int     `json:"nodes"`
	Cores     float64 `json:"cores"`
	MemoryGiB float64 `json:"memoryGiB"`
	CPU       string  `json:"cpu,omitempty"`
}

// World is what a simulation imitates: the profile of a cluster, or its hardware when it
// has none. With Clusters, the profile runs on all of them instead, as in a mesh.
type World struct {
	Profile  json.RawMessage `json:"profile,omitempty"`
	Hardware *Hardware       `json:"hardware,omitempty"`
	Clusters []Member        `json:"clusters,omitempty"`
	Links    []Link          `json:"links,omitempty"`
}

// Member is one of many clusters.
type Member struct {
	Name     string   `json:"name"`
	Hardware Hardware `json:"hardware"`
}

// Link is the round trip time between two clusters. Those without one are side by side.
type Link struct {
	Clusters        [2]string `json:"clusters"`
	RTTMilliseconds float64   `json:"rttMilliseconds"`
}

// HPA is a Kubernetes Horizontal Pod Autoscaler on CPU utilization.
type HPA struct {
	CPUUtilization int `json:"cpuUtilization"`
	MinReplicas    int `json:"minReplicas"`
	MaxReplicas    int `json:"maxReplicas"`
}

// Valid tells whether Kubernetes would take the settings, within sensible bounds.
func (h HPA) Valid() bool {
	return h.CPUUtilization >= 1 && h.CPUUtilization <= 500 && h.MinReplicas >= 1 && h.MaxReplicas >= h.MinReplicas && h.MaxReplicas <= 1000
}

// Autoscaler is an HPA, or the Python code of a repository with what a run passes to it.
type Autoscaler struct {
	Name        string            `json:"name"`
	HPA         *HPA              `json:"hpa,omitempty"`
	Files       map[string]string `json:"files,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
	Interval    int               `json:"interval,omitempty"`
}

// Scheduler is that of Kubernetes, with a scoring strategy (LeastAllocated or MostAllocated),
// or the Python code of a repository.
type Scheduler struct {
	Name        string            `json:"name"`
	Scoring     string            `json:"scoring,omitempty"`
	Files       map[string]string `json:"files,omitempty"`
	Environment map[string]string `json:"environment,omitempty"`
}

// Descheduler is that of Kubernetes, with the plugins of its policy and their arguments, or the
// Python code of a repository. One with neither evicts nothing: the others are compared with it.
type Descheduler struct {
	Name        string                     `json:"name"`
	Plugins     map[string]json.RawMessage `json:"plugins,omitempty"`
	Files       map[string]string          `json:"files,omitempty"`
	Environment map[string]string          `json:"environment,omitempty"`
	Interval    int                        `json:"interval,omitempty"`
}

// Resources are those of a pod, in millicores and MiB. A limit of 0 is no limit.
type Resources struct {
	CPURequest    int `json:"cpuRequest"`
	CPULimit      int `json:"cpuLimit,omitempty"`
	MemoryRequest int `json:"memoryRequest"`
	MemoryLimit   int `json:"memoryLimit,omitempty"`
}

// Valid tells whether Kubernetes would take them, within sensible bounds.
func (r Resources) Valid() bool {
	valid := func(request, limit, most int) bool {
		return request >= 1 && request <= most && (limit == 0 || limit >= request && limit <= most)
	}
	return valid(r.CPURequest, r.CPULimit, 1_000_000) && valid(r.MemoryRequest, r.MemoryLimit, 10_000_000)
}

// Conditions are what every autoscaler of a simulation faces.
type Conditions struct {
	Load   Load `json:"load"`
	Hours  int  `json:"hours"`
	Trials int  `json:"trials"`
	// AppChanges makes four services heavier halfway; SharedNodes adds other workloads
	// on the nodes; OtherApps invents another application at every repetition.
	AppChanges  bool `json:"appChanges"`
	SharedNodes bool `json:"sharedNodes"`
	OtherApps   bool `json:"otherApps"`
	// HPA is what the autoscalers are compared with.
	HPA HPA `json:"hpa"`
	// Resources are those the pods of each service start with. A service left out keeps those
	// of the real runs.
	Resources map[string]Resources `json:"resources,omitempty"`
}

// Request asks for autoscalers, or for schedulers or deschedulers, which all work on the pods of
// the same HPA. The engine is ready for the last two and for many clusters, but the API does not
// offer them yet: see README.md.
type Request struct {
	Conditions
	World
	Autoscalers  []Autoscaler  `json:"autoscalers,omitempty"`
	Schedulers   []Scheduler   `json:"schedulers,omitempty"`
	Deschedulers []Descheduler `json:"deschedulers,omitempty"`
}

// Result is what every autoscaler, scheduler or descheduler did, in the order of the request.
type Result struct {
	// PointMinutes is how many minutes each number of a series is the mean of: 1, or more in
	// long simulations. The first results saved do not have it, and mean 1.
	PointMinutes int `json:"pointMinutes,omitempty"`
	// Load is the requests per second over time.
	Load         []float64 `json:"load"`
	Autoscalers  []Outcome `json:"autoscalers"`
	Schedulers   []Outcome `json:"schedulers,omitempty"`
	Deschedulers []Outcome `json:"deschedulers,omitempty"`
}

type Outcome struct {
	Name     string            `json:"name"`
	Trials   []Trial           `json:"trials"`
	Series   map[string]Series `json:"series"`
	Services []ServiceUse      `json:"services"`
	Unknown  Unknown           `json:"unknown"`
	// Placement is only for schedulers, deschedulers and many clusters.
	Placement *Placement `json:"placement,omitempty"`
}

// Placement is where the pods were. Imbalance is how much more CPU the busiest node
// uses than the least busy one, as a share; Pending the pods that found no node; Evictions those
// the descheduler moved in an hour; Together the share of the services with more than one pod that had them all on one node; Milliseconds what
// a request spent between clusters; Crossing the share of the calls that went to another one.
type Placement struct {
	Imbalance    float64      `json:"imbalance"`
	Pending      float64      `json:"pending"`
	Evictions    float64      `json:"evictions"`
	Together     float64      `json:"together"`
	Milliseconds float64      `json:"milliseconds"`
	Crossing     float64      `json:"crossing"`
	Nodes        []PlacedNode `json:"nodes"`
}

// PlacedNode has the shares of its CPU that were used and reserved, and the pods of each service.
type PlacedNode struct {
	Name     string             `json:"name"`
	Cluster  string             `json:"cluster"`
	Use      float64            `json:"use"`
	Reserved float64            `json:"reserved"`
	Pods     map[string]float64 `json:"pods"`
}

// Unknown is the share of the time an autoscaler spent beyond what the profile has seen:
// its load, how full the nodes were, how many pods started together, and the CPU of the
// pods of each service. There the simulator guesses.
type Unknown struct {
	Load     float64            `json:"load"`
	Nodes    float64            `json:"nodes"`
	NewPods  float64            `json:"newPods"`
	Services map[string]float64 `json:"services,omitempty"`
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

// Series is a measure over time: what is typical, and the middle half of the repetitions.
type Series struct {
	Middle []float64 `json:"middle"`
	Low    []float64 `json:"low"`
	High   []float64 `json:"high"`
}

type ServiceUse struct {
	Name        string  `json:"name"`
	Pods        float64 `json:"pods"`
	CPURequest  float64 `json:"cpuRequest"`
	Utilization float64 `json:"utilization"`
}

// Services are the cores and the MiB the pods of each service had in the real runs. Memory is
// what the largest one used.
type Services map[string]struct {
	Request       float64 `json:"request"`
	MemoryRequest float64 `json:"memoryRequest"`
	Memory        float64 `json:"memory"`
}

// Reference is the cluster the model is calibrated on, and how close it gets to it.
type Reference struct {
	// Version is that of the model. The numbers of a profile of another version mean something else.
	Version     int             `json:"version"`
	Description string          `json:"description"`
	Hardware    Hardware        `json:"hardware"`
	Coverage    json.RawMessage `json:"coverage"`
	Services    Services        `json:"services"`
	Validation  []struct {
		Name      string     `json:"name"`
		Slow      [2]float64 `json:"slow"`
		SlowRange [2]float64 `json:"slowRange"`
		Pods      [2]float64 `json:"pods"`
		Born      [2]float64 `json:"born"`
	} `json:"validation"`
}

// Engine is the container that simulates (the engine folder). It has no network and no
// credentials, because it runs the code of the autoscalers: KubePhos reaches it through a
// Unix socket on a volume they share.
type Engine struct{ http *http.Client }

// NewEngine returns the engine that listens on the socket.
func NewEngine(socket string) Engine {
	return Engine{http: &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}}
}

func (e Engine) Reference(ctx context.Context) (Reference, error) {
	var reference Reference
	response, err := e.send(ctx, http.MethodGet, "/reference", nil)
	if err != nil {
		return reference, err
	}
	defer response.Body.Close()
	return reference, json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&reference)
}

// Calibrate returns the profile that the latest runs of a cluster give, newest first.
func (e Engine) Calibrate(ctx context.Context, runs []json.RawMessage) (json.RawMessage, error) {
	body, err := json.Marshal(map[string]any{"runs": runs})
	if err != nil {
		return nil, err
	}
	response, err := e.send(ctx, http.MethodPost, "/calibrations", body)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	profile, err := io.ReadAll(io.LimitReader(response.Body, resultLimit))
	if err != nil || !json.Valid(profile) {
		return nil, errors.New("The simulator sent a profile that could not be read.")
	}
	return profile, nil
}

// Simulate runs the autoscalers and reports how many repetitions are done, also in part. Canceling the
// context stops the simulator too.
func (e Engine) Simulate(ctx context.Context, request Request, progress func(done float64, total int)) (Result, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return Result{}, err
	}
	response, err := e.send(ctx, http.MethodPost, "/simulations", body)
	if err != nil {
		return Result{}, err
	}
	defer response.Body.Close()
	lines := bufio.NewScanner(response.Body)
	lines.Buffer(make([]byte, 64<<10), resultLimit)
	for lines.Scan() {
		var line struct {
			Done   float64 `json:"done"`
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

func (e Engine) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, "http://simulator"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	response, err := e.http.Do(request)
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
	if response.StatusCode == http.StatusUnprocessableEntity {
		var problem struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&problem)
		return nil, notEnough(problem.Error)
	}
	if response.StatusCode == http.StatusConflict {
		return nil, errors.New("The simulator is still finishing another simulation. Try again in a moment.")
	}
	return nil, fmt.Errorf("The simulator answered with status %d.", response.StatusCode)
}

// notEnough is why the runs cannot calibrate a cluster; it is ErrNotEnough.
type notEnough string

func (reason notEnough) Error() string        { return string(reason) }
func (reason notEnough) Is(target error) bool { return target == ErrNotEnough }
