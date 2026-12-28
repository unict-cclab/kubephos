// Package mcp is Angelo's tool server: read-only tools over the KubePhos guides and over the
// clusters, configurations, experiments, results and comparisons the person Angelo talks to
// may see.
//
// The tools follow the Model Context Protocol's shape (a name, a description for the
// model, a JSON Schema of the arguments, a JSON result) and reach the model through the
// tool calling of the OpenAI-compatible API, so they never leave KubePhos.
package mcp

import (
	"context"
	"errors"

	"kubephos.dev/kubephos/internal/domain"
)

// Data is what Angelo may read, already limited to what the person it talks to may see in
// KubePhos: the API implements it for each answer with that person's permissions.
type Data interface {
	// Administrator tells whether the person is an administrator, who may also read the
	// guides about installing and running KubePhos.
	Administrator() bool
	Clusters(ctx context.Context) ([]Cluster, error)
	Configurations(ctx context.Context) ([]domain.ExperimentConfiguration, error)
	// Experiments are the most recent first, with their configurations and runs.
	Experiments(ctx context.Context, limit int) ([]domain.Experiment, error)
	// Experiment fails with ErrNotFound for one that does not exist or is not visible.
	Experiment(ctx context.Context, id string) (domain.Experiment, error)
	// Dataset is the verified result of a run, given by its artifact id.
	Dataset(ctx context.Context, artifactID string) ([]byte, error)
	Comparisons(ctx context.Context) ([]domain.ResultComparison, error)
	// Comparison is a saved comparison as an experiment: a configuration for each of its
	// series, with their runs. It fails with ErrNotFound when the person may not see it, or
	// may no longer see one of the experiments it compares.
	Comparison(ctx context.Context, id string) (domain.Experiment, error)
	// StrategyName is the name an autoscaler has in the Catalog, empty when it is gone.
	StrategyName(ctx context.Context, id string) string
}

// Cluster is a Kubernetes cluster as Angelo describes it.
type Cluster struct {
	ID     string
	Name   string
	Status string
	Multi  bool
	Error  string
}

// ErrNotFound means the item does not exist, or the person may not see it.
var ErrNotFound = errors.New("not found")
