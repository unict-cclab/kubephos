package simulator

import (
	"context"
	"encoding/json"
	"net/http"
)

// Host is all the simulator needs from KubePhos.
type Host interface {
	// User is the ID of the user who sent the request, an administrator.
	User(r *http.Request) string
	// Autoscalers are those of the Catalog that are ready.
	Autoscalers(ctx context.Context) ([]Option, error)
	// Prepare returns an autoscaler of the Catalog as a run would use it, and the commit of
	// its code.
	Prepare(ctx context.Context, id string) (Autoscaler, string, error)
	Applications(ctx context.Context) ([]Entry, error)
	Clusters(ctx context.Context) ([]Cluster, error)
	// RunData returns the application of a result and what it holds to calibrate the
	// simulator, nil when it holds nothing. A Problem tells why the result would mislead it.
	RunData(ctx context.Context, artifactID string) (string, json.RawMessage, error)
	// LatestConfiguration is how the users last configured an application, for a cluster.
	LatestConfiguration(ctx context.Context, clusterID, applicationID string) (LatestConfiguration, error)
	// StartCalibration queues real experiments, made only for the simulator, and returns the
	// IDs of those queued, also with an error. Its errors may be Problems.
	StartCalibration(r *http.Request, runs CalibrationRuns) ([]string, error)
}

// Entry names a Catalog entry or a cluster. Commit is the code of the autoscaler that ran.
type Entry struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Commit string `json:"commit,omitempty"`
	// NeedsIstio marks an application whose runs teach the simulator only with Istio.
	NeedsIstio bool `json:"needsIstio,omitempty"`
	// Recommended are resources to start the pods of each service of an application with.
	Recommended map[string]Resources `json:"recommended,omitempty"`
	// Stateful are the services of an application that keep data, such as its databases.
	Stateful []string `json:"stateful,omitempty"`
}

// Option is an autoscaler of the Catalog and, when it cannot be simulated, why.
type Option struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Unavailable string `json:"unavailable,omitempty"`
}

// Cluster is a cluster the simulator can imitate.
type Cluster struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Ready    bool     `json:"ready"`
	Hardware Hardware `json:"hardware"`
	// NodePools are the pools that applications can run on.
	NodePools []string `json:"nodePools"`
}

// LatestConfiguration is empty when nobody configured the application. Placed tells whether
// it chooses the nodes of the pods on the cluster.
type LatestConfiguration struct {
	Name   string `json:"name"`
	Placed bool   `json:"placed"`
}

// CalibrationRuns are experiments that teach a cluster to the simulator: in each one the HPA
// scales the application while the load goes through the phases.
type CalibrationRuns struct {
	Cluster       Cluster
	ApplicationID string
	HPA           HPA
	Phases        []Phase
	// CPURequests has, for each run, the CPU requests of the pods as a share of the usual
	// ones, or of a small one for the services that have none.
	CPURequests []float64
	// Resources are the usual ones of each service, by workload. Without any, they are those
	// of the latest configuration.
	Resources map[string]Resources
	// NodePool is where the pods run: any pool when it is empty, and where the latest
	// configuration puts them when it is nil. StatefulNodePool is another one, only for the
	// stateful services; when it is empty they run with the others.
	NodePool         *string
	StatefulNodePool string
}

// Phase is a load that goes from a rate to another, in requests per second.
type Phase struct {
	From, To float64
	Minutes  int
}

// Problem is an error to show, with its HTTP status.
type Problem struct {
	Status  int
	Code    string
	Message string
}

func (p Problem) Error() string { return p.Message }
