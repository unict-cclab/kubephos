package api

import (
	"context"
	"errors"
	"net/http"

	"kubephos.dev/kubephos/internal/angelo/mcp"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/storage"
)

// assistantData is what Angelo may read while it answers someone: the same items, filtered
// the same way, as that person sees through the API. Nothing secret is reachable from
// here: no credentials, connection details or sensitive artifacts.
type assistantData struct {
	s       *Server
	user    domain.User
	request *http.Request
}

var _ mcp.Data = assistantData{}

func (d assistantData) Administrator() bool { return d.user.Role == "admin" }

func (d assistantData) Clusters(ctx context.Context) ([]mcp.Cluster, error) {
	resources, err := d.s.visibleKubernetesClusters(ctx, d.user)
	if err != nil {
		return nil, err
	}
	clusters := make([]mcp.Cluster, len(resources))
	for index, resource := range resources {
		_, multi := multiClusterSpec(resource.Spec)
		clusters[index] = mcp.Cluster{ID: resource.ID, Name: resource.Name, Status: resource.Status, Multi: multi, Error: resource.Error}
	}
	return clusters, nil
}

func (d assistantData) Configurations(ctx context.Context) ([]domain.ExperimentConfiguration, error) {
	return d.s.store.ListExperimentConfigurationsVisibleToUser(ctx, viewerID(d.user))
}

func (d assistantData) Experiments(ctx context.Context, limit int) ([]domain.Experiment, error) {
	return d.s.store.ListExperimentsVisibleToUserPage(ctx, viewerID(d.user), limit, 0)
}

func (d assistantData) Experiment(ctx context.Context, id string) (domain.Experiment, error) {
	if d.user.Role != "admin" {
		visible, err := d.s.store.CanViewResource(ctx, "experiments", id, d.user.ID)
		if err != nil {
			return domain.Experiment{}, err
		}
		if !visible {
			return domain.Experiment{}, mcp.ErrNotFound
		}
	}
	experiment, err := d.s.store.GetComparisonSource(ctx, id)
	if errors.Is(err, storage.ErrNotFound) || err == nil && experiment.Kind == "comparison" {
		return domain.Experiment{}, mcp.ErrNotFound
	}
	return experiment, err
}

// Dataset reads a run's verified, non-sensitive result. Angelo asks only for the results of
// experiments it was allowed to read.
func (d assistantData) Dataset(ctx context.Context, artifactID string) ([]byte, error) {
	artifact, err := d.s.store.GetArtifact(ctx, artifactID)
	if errors.Is(err, storage.ErrNotFound) || err == nil && (artifact.Sensitive || artifact.Type != "TimeSeriesDataset" || artifact.VerifiedAt.IsZero()) {
		return nil, mcp.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return d.s.readArtifactPayload(ctx, artifact)
}

func (d assistantData) Comparisons(ctx context.Context) ([]domain.ResultComparison, error) {
	return d.s.store.ListResultComparisons(ctx, d.user.ID)
}

// Comparison follows the rules of the comparison's page: it belongs to the person, who must
// still be able to see every experiment it compares.
func (d assistantData) Comparison(ctx context.Context, id string) (domain.Experiment, error) {
	item, err := d.s.store.GetResultComparison(ctx, id, d.user.ID)
	if errors.Is(err, storage.ErrNotFound) {
		return domain.Experiment{}, mcp.ErrNotFound
	}
	if err != nil {
		return domain.Experiment{}, err
	}
	resolve := d.s.liveComparisonView
	if item.Snapshot != nil {
		resolve = d.s.comparisonSnapshotView
	}
	view, err := resolve(d.request.WithContext(ctx), item)
	if err != nil {
		return domain.Experiment{}, mcp.ErrNotFound
	}
	view.Result.ID, view.Result.Kind, view.Result.Name = item.ID, "comparison", item.Name
	return view.Result, nil
}

func (d assistantData) StrategyName(ctx context.Context, id string) string {
	strategy, err := d.s.store.GetCatalogStrategy(ctx, id)
	if err != nil {
		return ""
	}
	return strategy.Name
}
