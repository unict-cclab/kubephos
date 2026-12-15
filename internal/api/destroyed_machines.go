package api

import (
	"context"

	"kubephos.dev/kubephos/internal/domain"
)

const proxmoxTopologyPlugin = "io.kubephos.infrastructure.proxmox.topology"

// machineBoundCleanups are the cluster stages whose cleanup changes only the cluster
// machines or the Kubernetes objects running on them, nothing outside.
var machineBoundCleanups = map[string]bool{
	"io.kubephos.cluster.k3s.bootstrap":      true,
	"io.kubephos.storage.kubernetes.nfs-csi": true,
	"io.kubephos.observability.managed":      true,
	"io.kubephos.platform.managed":           true,
	"io.kubephos.cluster.cilium.mesh":        true,
}

// skippedCleanupIssue tells a workflow that leaves out the redundant cleanups.
var skippedCleanupIssue = domain.ValidationIssue{Level: "info", Message: "K3s and the cluster components are not removed separately from machines this workflow deletes."}

// lineage reads the artifacts and operations a cleanup derives from.
type lineage struct {
	artifact  func(string) (domain.Artifact, error)
	operation func(string) (domain.Operation, error)
}

func (s *Server) lineage(ctx context.Context) lineage {
	return lineage{
		artifact:  func(id string) (domain.Artifact, error) { return s.store.GetArtifact(ctx, id) },
		operation: func(id string) (domain.Operation, error) { return s.store.GetOperation(ctx, id) },
	}
}

// redundantCleanups returns the sources whose cleanup a workflow leaves out because the
// same workflow destroys every machine they run on: removing K3s or the cluster components
// would only reach machines about to be deleted, and needs them running.
func redundantCleanups(sources []domain.Operation, lineage lineage) map[string]bool {
	destroyed := map[string]bool{}
	for _, source := range sources {
		if source.PluginID == proxmoxTopologyPlugin {
			destroyed[source.ID] = true
		}
	}
	redundant := map[string]bool{}
	if len(destroyed) == 0 {
		return redundant
	}
	for _, source := range sources {
		if !machineBoundCleanups[source.PluginID] {
			continue
		}
		producers := lineage.machineProducers(source)
		all := len(producers) > 0
		for _, producer := range producers {
			all = all && destroyed[producer]
		}
		if all {
			redundant[source.ID] = true
		}
	}
	return redundant
}

// machineProducers returns the operations that created the machines source runs on: those
// of its machine sets and of the machine sets behind its clusters. An input that cannot be
// traced adds an empty producer, so that its cleanup is kept.
func (lineage lineage) machineProducers(source domain.Operation) []string {
	var producers []string
	for _, input := range artifactInputs(source) {
		switch input.Type {
		case "MachineSet":
			artifact, err := lineage.artifact(input.ArtifactID)
			if err != nil {
				return append(producers, "")
			}
			producers = append(producers, artifact.OperationID)
		case "ClusterConnection":
			connection, err := lineage.artifact(input.ArtifactID)
			if err != nil {
				return append(producers, "")
			}
			cluster, err := lineage.operation(connection.OperationID)
			if err != nil {
				return append(producers, "")
			}
			machines := 0
			for _, input := range artifactInputs(cluster) {
				if input.Type != "MachineSet" {
					continue
				}
				artifact, err := lineage.artifact(input.ArtifactID)
				if err != nil {
					return append(producers, "")
				}
				producers = append(producers, artifact.OperationID)
				machines++
			}
			// A cluster on machines KubePhos did not create keeps its cleanup.
			if machines == 0 {
				producers = append(producers, "")
			}
		}
	}
	return producers
}

// artifactInputs returns the artifacts operation reads, once each.
func artifactInputs(operation domain.Operation) []domain.ArtifactInput {
	var inputs []domain.ArtifactInput
	seen := map[string]bool{}
	for _, step := range operation.Plan.Steps {
		for _, input := range step.ArtifactInputs {
			if input.ArtifactID != "" && !seen[input.ArtifactID] {
				seen[input.ArtifactID] = true
				inputs = append(inputs, input)
			}
		}
	}
	return inputs
}
