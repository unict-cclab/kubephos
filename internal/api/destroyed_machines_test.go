package api

import (
	"errors"
	"reflect"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

// fakeLineage serves the artifacts and the operations of a two-member environment, each
// member with its machines, its K3s cluster and the components installed on it.
type fakeLineage struct {
	artifacts  map[string]domain.Artifact
	operations map[string]domain.Operation
}

func (f fakeLineage) lineage() lineage {
	return lineage{
		artifact: func(id string) (domain.Artifact, error) {
			if artifact, ok := f.artifacts[id]; ok {
				return artifact, nil
			}
			return domain.Artifact{}, errors.New("not found")
		},
		operation: func(id string) (domain.Operation, error) {
			if operation, ok := f.operations[id]; ok {
				return operation, nil
			}
			return domain.Operation{}, errors.New("not found")
		},
	}
}

func reading(id, plugin string, inputs ...domain.ArtifactInput) domain.Operation {
	return domain.Operation{ID: id, PluginID: plugin, Plan: domain.Plan{Steps: []domain.PlanStep{{ArtifactInputs: inputs}}}}
}

func machinesInput(id string) domain.ArtifactInput {
	return domain.ArtifactInput{Type: "MachineSet", ArtifactID: id}
}

func clusterInput(id string) domain.ArtifactInput {
	return domain.ArtifactInput{Type: "ClusterConnection", ArtifactID: id}
}

func twoMemberEnvironment() (fakeLineage, map[string]domain.Operation) {
	f := fakeLineage{artifacts: map[string]domain.Artifact{}, operations: map[string]domain.Operation{}}
	add := func(operation domain.Operation) { f.operations[operation.ID] = operation }
	for _, member := range []string{"c1", "c2"} {
		add(reading(member+"-machines", proxmoxTopologyPlugin))
		f.artifacts[member+"-machine-set"] = domain.Artifact{ID: member + "-machine-set", OperationID: member + "-machines", Type: "MachineSet"}
		// K3s also reads the registry of a Harbor server that the environment does not own.
		add(reading(member+"-kubernetes", "io.kubephos.cluster.k3s.bootstrap", machinesInput(member+"-machine-set"), domain.ArtifactInput{Type: "RegistryEndpoint", ArtifactID: "harbor-endpoint"}))
		f.artifacts[member+"-connection"] = domain.Artifact{ID: member + "-connection", OperationID: member + "-kubernetes", Type: "ClusterConnection"}
		add(reading(member+"-platform", "io.kubephos.platform.managed", clusterInput(member+"-connection")))
	}
	add(reading("mesh", "io.kubephos.cluster.cilium.mesh", clusterInput("c1-connection"), clusterInput("c2-connection")))
	return f, f.operations
}

func sources(operations map[string]domain.Operation, ids ...string) []domain.Operation {
	var result []domain.Operation
	for _, id := range ids {
		result = append(result, operations[id])
	}
	return result
}

func redundantIDs(redundant map[string]bool) map[string]bool {
	if len(redundant) == 0 {
		return nil
	}
	return redundant
}

// Deleting the environment destroys every machine: only the machines are removed.
func TestDeletingTheMachinesSkipsTheCleanupsThatNeedThem(t *testing.T) {
	f, operations := twoMemberEnvironment()
	redundant := redundantCleanups(sources(operations, "mesh", "c2-platform", "c2-kubernetes", "c2-machines", "c1-platform", "c1-kubernetes", "c1-machines"), f.lineage())
	want := map[string]bool{"mesh": true, "c2-platform": true, "c2-kubernetes": true, "c1-platform": true, "c1-kubernetes": true}
	if !reflect.DeepEqual(redundant, want) {
		t.Fatalf("redundant %v", redundant)
	}
}

// When a member's machines stay, as in a resume, what runs on them is still removed, and
// the mesh of the members that stay is disconnected.
func TestCleanupsOnMachinesThatStayAreKept(t *testing.T) {
	f, operations := twoMemberEnvironment()
	redundant := redundantCleanups(sources(operations, "mesh", "c2-kubernetes", "c2-machines", "c1-kubernetes"), f.lineage())
	if want := map[string]bool{"c2-kubernetes": true}; !reflect.DeepEqual(redundant, want) {
		t.Fatalf("redundant %v", redundant)
	}
	if redundant := redundantCleanups(sources(operations, "c1-platform", "c1-kubernetes"), f.lineage()); redundantIDs(redundant) != nil {
		t.Fatalf("without machines to delete nothing is redundant: %v", redundant)
	}
}

// A cluster whose machines KubePhos did not create, or whose lineage cannot be read,
// keeps its cleanups.
func TestUntracedMachinesKeepTheirCleanups(t *testing.T) {
	f, operations := twoMemberEnvironment()
	f.operations["imported"] = reading("imported", "io.kubephos.cluster.k3s.bootstrap")
	f.artifacts["imported-connection"] = domain.Artifact{ID: "imported-connection", OperationID: "imported", Type: "ClusterConnection"}
	f.operations["imported-platform"] = reading("imported-platform", "io.kubephos.platform.managed", clusterInput("imported-connection"))
	f.operations["lost-platform"] = reading("lost-platform", "io.kubephos.platform.managed", clusterInput("missing-connection"))
	operations = f.operations
	redundant := redundantCleanups(sources(operations, "imported-platform", "lost-platform", "c1-machines"), f.lineage())
	if redundantIDs(redundant) != nil {
		t.Fatalf("redundant %v", redundant)
	}
}

// A plugin that is not known to stay on the machines keeps its cleanup.
func TestOtherPluginsKeepTheirCleanups(t *testing.T) {
	f, operations := twoMemberEnvironment()
	f.operations["deployer"] = reading("deployer", "io.kubephos.application.deployer", clusterInput("c1-connection"))
	redundant := redundantCleanups(append(sources(operations, "c1-machines"), f.operations["deployer"]), f.lineage())
	if redundantIDs(redundant) != nil {
		t.Fatalf("redundant %v", redundant)
	}
}
