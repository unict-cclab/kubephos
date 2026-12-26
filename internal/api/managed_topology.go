package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"kubephos.dev/kubephos/internal/domain"
)

// verifiedTopology is what a managed resource's machine stage verified: its VMs, the SSH
// access to them and the marker that proves KubePhos created them. Changing the VMs later
// (more nodes, another Proxmox server) starts from it.
type verifiedTopology struct {
	machines   []maintenanceMachine
	machineSet domain.Artifact
	access     domain.Artifact
	marker     string
}

func (s *Server) verifiedTopology(ctx context.Context, resource domain.ManagedResource, stageID string) (verifiedTopology, *managedOperationFailure) {
	failure := func(code, message string) (verifiedTopology, *managedOperationFailure) {
		return verifiedTopology{}, &managedOperationFailure{status: http.StatusConflict, code: code, message: message}
	}
	machineSet, err := s.store.GetPipelineRunArtifactFromStage(ctx, resource.PipelineRunID, stageID, "machine-set")
	if err != nil {
		return failure("topology_unavailable", "Verified machines are unavailable.")
	}
	raw, err := s.readArtifactPayload(ctx, machineSet)
	if err != nil {
		return failure("topology_unavailable", "Verified machines could not be read.")
	}
	var set struct {
		Spec struct {
			Machines []struct {
				ID        string `json:"id"`
				Name      string `json:"name"`
				Node      string `json:"node"`
				Address   string `json:"address"`
				Cores     int    `json:"cores"`
				MemoryMiB int    `json:"memoryMiB"`
				DiskGiB   int    `json:"diskGiB"`
			} `json:"machines"`
		} `json:"spec"`
	}
	if json.Unmarshal(raw, &set) != nil || len(set.Spec.Machines) == 0 {
		return failure("topology_unavailable", "Verified machines are invalid.")
	}
	topology := verifiedTopology{machineSet: machineSet}
	for _, m := range set.Spec.Machines {
		vmid, err := strconv.Atoi(strings.TrimPrefix(m.ID, "qemu/"))
		if err != nil {
			return failure("topology_unavailable", "Verified VM identity is invalid.")
		}
		topology.machines = append(topology.machines, maintenanceMachine{VMID: vmid, Name: m.Name, Node: m.Node, Address: m.Address, Cores: m.Cores, MemoryMiB: m.MemoryMiB, DiskGiB: m.DiskGiB})
	}
	if topology.access, err = s.store.GetPipelineRunArtifactFromStage(ctx, resource.PipelineRunID, stageID, "machine-access"); err != nil {
		return failure("access_unavailable", "Verified machine access is unavailable.")
	}
	run, err := s.store.GetPipelineRun(ctx, resource.PipelineRunID)
	if err != nil {
		return failure("workflow_unavailable", "The resource lifecycle is unavailable.")
	}
	for _, stage := range run.Stages {
		if stage.StageID != stageID {
			continue
		}
		if operation, err := s.store.GetOperation(ctx, stage.OperationID); err == nil && len(operation.Plan.Steps) > 0 {
			var data struct {
				Marker string `json:"marker"`
			}
			_ = json.Unmarshal(operation.Plan.Steps[0].Input, &data)
			topology.marker = data.Marker
		}
	}
	if len(topology.marker) != 16 {
		return failure("ownership_unavailable", "The VM ownership marker is unavailable.")
	}
	return topology, nil
}

// reconcile turns a machine stage into one that brings the verified VMs to the planned ones:
// it migrates, adds or (with a later prune) removes VMs, and keeps the others as they are.
func (topology verifiedTopology) reconcile(spec map[string]any, planned []maintenanceMachine) {
	spec["reconcile"] = true
	spec["prune"] = false
	spec["previousMachineSetRef"] = topology.machineSet.ID
	spec["machineAccessRef"] = topology.access.ID
	spec["ownershipMarker"] = topology.marker
	spec["plannedMachines"] = planned
	spec["previousMachines"] = topology.machines
	spec["machineCount"] = len(planned)
	delete(spec, "machineNames")
	delete(spec, "machineNodes")
	delete(spec, "machineProfiles")
	delete(spec, "machineStorages")
}
