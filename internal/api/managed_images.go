package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"kubephos.dev/kubephos/internal/clusterbenchmark"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/managedcomponents"
)

// publishManagedImages publishes the named KubePhos components to the Harbor of every member
// of a cluster when it lacks them, as creating a cluster does: a cluster created before a
// component, or before its current version, gets it without being recreated.
func (s *Server) publishManagedImages(ctx context.Context, cluster domain.ManagedResource, components []string, publishing func()) error {
	unavailable := errors.New("The registry of the cluster is unavailable.")
	for _, harborID := range clusterHarbors(cluster) {
		registry, failure := s.harborRegistry(ctx, harborID)
		if failure != nil {
			return unavailable
		}
		var endpoint managedcomponents.Endpoint
		var credential managedcomponents.Credential
		if s.readArtifactJSON(ctx, registry.endpoint, &endpoint) != nil || s.readArtifactJSON(ctx, registry.push, &credential) != nil {
			return unavailable
		}
		err := (managedcomponents.Syncer{Only: components}).Ensure(ctx, endpoint, credential, func(string, string) error {
			publishing()
			return nil
		})
		if err != nil {
			return clusterbenchmark.NewFailure("KubePhos could not publish its images to the registry of the cluster.", err)
		}
	}
	return nil
}

// clusterHarbors lists the Harbors the members of a cluster pull from, each once; a member
// without a connection of its own pulls from the Harbor of the environment.
func clusterHarbors(cluster domain.ManagedResource) []string {
	var spec managedKubernetesClusterInput
	if json.Unmarshal(cluster.Spec, &spec) != nil {
		return nil
	}
	members := []managedKubernetesClusterInput{spec}
	if spec.Mode == "multi" {
		members = nil
		for _, member := range spec.Members {
			members = append(members, multiClusterMemberInput(spec, member))
		}
	}
	var harbors []string
	for _, member := range members {
		if member.HarborID != "" && !slices.Contains(harbors, member.HarborID) {
			harbors = append(harbors, member.HarborID)
		}
	}
	return harbors
}

func (s *Server) readArtifactJSON(ctx context.Context, artifactID string, target any) error {
	artifact, err := s.store.GetArtifact(ctx, artifactID)
	if err != nil {
		return err
	}
	raw, err := s.readArtifactPayload(ctx, artifact)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}
