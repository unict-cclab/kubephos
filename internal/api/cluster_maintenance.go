package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
	"kubephos.dev/kubephos/internal/placement"
	"kubephos.dev/kubephos/internal/storage"
)

type clusterMaintenanceInput struct {
	PoolAutoscaling []storage.PoolAutoscaler `json:"poolAutoscaling,omitempty"`
	PoolSettings    *[]poolSettingsUpdate    `json:"poolSettings,omitempty"`
	UpdatedAt       *time.Time               `json:"updatedAt,omitempty"`
	clusterTopologyChange
	// Members changes the topology of the named clusters of a multi cluster environment.
	Members []memberTopologyChange `json:"members,omitempty"`
}

// clusterTopologyChange is the desired placement and capacity of one cluster's VMs. Omitted
// capacities and storages stay as they are.
type clusterTopologyChange struct {
	ApplicationPools     []managedNodePoolInput  `json:"applicationPools"`
	ControlPlaneCapacity *managedMachineCapacity `json:"controlPlaneCapacity,omitempty"`
	ManagementCapacity   *managedMachineCapacity `json:"managementCapacity,omitempty"`
	MachineNodes         map[string]string       `json:"machineNodes"`
	MachineStorages      map[string]string       `json:"machineStorages,omitempty"`
	NewVMIDStart         int                     `json:"newVMIDStart"`
	NewAddressStart      string                  `json:"newAddressStart"`
}

type memberTopologyChange struct {
	Name string `json:"name"`
	clusterTopologyChange
}

type maintenanceMachine struct {
	VMID      int    `json:"vmid"`
	Name      string `json:"name"`
	Node      string `json:"node"`
	Address   string `json:"address"`
	Cores     int    `json:"cores"`
	MemoryMiB int    `json:"memoryMiB"`
	DiskGiB   int    `json:"diskGiB"`
	Storage   string `json:"storage,omitempty"`
}

// Preserve the identity of retained nodes: they may change server, storage and capacity,
// but their disks never shrink. Only new application nodes receive an address and VMID
// from the explicitly selected allocation.
func maintenanceMachines(saved managedKubernetesClusterInput, input clusterTopologyChange, previous []maintenanceMachine, defaultNode string) (managedKubernetesClusterInput, []maintenanceMachine, error) {
	desired := saved
	desired.ApplicationPools = slices.Clone(input.ApplicationPools)
	if input.ControlPlaneCapacity != nil {
		desired.ControlPlaneCapacity = *input.ControlPlaneCapacity
	}
	if input.ManagementCapacity != nil {
		desired.ManagementPool.Capacity = *input.ManagementCapacity
	}
	for _, protected := range []struct{ saved, desired managedMachineCapacity }{{saved.ControlPlaneCapacity, desired.ControlPlaneCapacity}, {saved.ManagementPool.Capacity, desired.ManagementPool.Capacity}} {
		if protected.saved != protected.desired && !validManagedCapacity(protected.desired, protected.saved.DiskGiB) {
			return desired, nil, errChangedCapacity
		}
	}
	seen := map[string]bool{"control-plane": true, saved.ManagementPool.Name: true}
	oldPools := map[string]managedNodePoolInput{}
	for _, p := range saved.ApplicationPools {
		oldPools[p.Name] = p
	}
	total := saved.ControlPlanes + saved.ManagementPool.Count
	for i := range desired.ApplicationPools {
		p := &desired.ApplicationPools[i]
		if err := placement.ValidatePool(placement.PoolSettings{Labels: p.Labels, Taints: p.Taints}); err != nil {
			return desired, nil, err
		}
		if !validManagedPool(*p, shortResourceNamePattern) || seen[p.Name] {
			return desired, nil, errors.New("Application pools require unique names, a positive node count and valid zones.")
		}
		if old, ok := oldPools[p.Name]; ok {
			if !reflect.DeepEqual(old.Zones, p.Zones) {
				return desired, nil, errors.New("The zones of an existing pool must remain unchanged during node maintenance.")
			}
			if old.Capacity != p.Capacity && !validManagedCapacity(p.Capacity, old.Capacity.DiskGiB) {
				return desired, nil, errChangedCapacity
			}
		} else if !validManagedCapacity(p.Capacity, 8) {
			return desired, nil, errors.New("Select valid capacity for each new application pool.")
		}
		seen[p.Name] = true
		total += p.Count
	}
	if total > 12 {
		return desired, nil, errors.New("A cluster can contain at most 12 machines.")
	}
	names := managedClusterMachineNames(desired)
	// A retained VM without an explicit server stays where it is.
	desired.MachineNodes = maps.Clone(input.MachineNodes)
	if desired.MachineNodes == nil {
		desired.MachineNodes = map[string]string{}
	}
	for _, m := range previous {
		if _, supplied := desired.MachineNodes[m.Name]; !supplied && slices.Contains(names, m.Name) {
			desired.MachineNodes[m.Name] = m.Node
		}
	}
	nodes, err := managedClusterMachineNodes(&desired, defaultNode)
	if err != nil {
		return desired, nil, err
	}
	desired.MachineStorages = maps.Clone(input.MachineStorages)
	if desired.MachineStorages == nil {
		desired.MachineStorages = maps.Clone(saved.MachineStorages)
		maps.DeleteFunc(desired.MachineStorages, func(name, _ string) bool { return !slices.Contains(names, name) })
	}
	if _, err := managedClusterMachineStorages(&desired); err != nil {
		return desired, nil, err
	}
	previous = slices.Clone(previous)
	for index := range previous {
		previous[index].Storage = saved.MachineStorages[previous[index].Name]
	}
	byName := map[string]maintenanceMachine{}
	usedIDs := map[int]bool{}
	usedIPs := map[string]bool{}
	for _, m := range previous {
		byName[m.Name] = m
		usedIDs[m.VMID] = true
		usedIPs[m.Address] = true
	}
	profiles := managedClusterMachineProfiles(desired)
	savedProfiles := map[string]managedMachineCapacity{}
	for i, profile := range managedClusterMachineProfiles(saved) {
		savedProfiles[managedClusterMachineNames(saved)[i]] = profile
	}
	nextID := input.NewVMIDStart
	nextIP, _ := netip.ParseAddr(input.NewAddressStart)
	start, _ := netip.ParseAddr(saved.AddressStart)
	subnet := netip.PrefixFrom(start, saved.PrefixLength).Masked()
	result := make([]maintenanceMachine, 0, total)
	for i, name := range names {
		m, exists := byName[name]
		if !exists {
			if i < saved.ControlPlanes+saved.ManagementPool.Count {
				return desired, nil, errors.New("Control plane and management nodes cannot be replaced.")
			}
			if nextID < 100 || nextID > 999999999 || usedIDs[nextID] || !nextIP.Is4() || !subnet.Contains(nextIP) || usedIPs[nextIP.String()] || nextIP.String() == saved.Gateway || nextIP == subnet.Addr() || !subnet.Contains(nextIP.Next()) {
				return desired, nil, errors.New("New VMIDs and IPv4 addresses must be unused and within the cluster subnet.")
			}
			c := profiles[i]
			m = maintenanceMachine{VMID: nextID, Name: name, Address: nextIP.String(), Cores: c.Cores, MemoryMiB: c.MemoryMiB, DiskGiB: c.DiskGiB}
			usedIDs[nextID] = true
			usedIPs[nextIP.String()] = true
			nextID++
			nextIP = nextIP.Next()
		}
		// Older clusters may not have saved the capacity of every pool: change only what was asked.
		if profiles[i] != savedProfiles[name] {
			m.Cores, m.MemoryMiB, m.DiskGiB = profiles[i].Cores, profiles[i].MemoryMiB, profiles[i].DiskGiB
		}
		m.Node = nodes[i]
		m.Storage = desired.MachineStorages[name]
		result = append(result, m)
	}
	desired.MachineAllocations = map[string]managedMachineAllocation{}
	for _, machine := range result {
		desired.MachineAllocations[machine.Name] = managedMachineAllocation{VMID: machine.VMID, Address: machine.Address}
	}
	if reflect.DeepEqual(saved.ApplicationPools, desired.ApplicationPools) && reflect.DeepEqual(previous, result) {
		return desired, nil, errors.New("No topology or placement changes were selected.")
	}
	return desired, result, nil
}

func (s *Server) reconfigureKubernetesCluster(w http.ResponseWriter, r *http.Request) {
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || resource.Kind != "kubernetes-cluster" {
		writeError(w, 404, "not_found", "Kubernetes cluster not found.")
		return
	}
	if resource.Status != "ready" {
		writeError(w, 409, "cluster_not_ready", "Only a ready cluster can be maintained.")
		return
	}
	var input clusterMaintenanceInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, "invalid_request", err.Error())
		return
	}
	var saved managedKubernetesClusterInput
	if json.Unmarshal(resource.Spec, &saved) != nil {
		writeError(w, 409, "configuration_invalid", "Saved cluster configuration is invalid.")
		return
	}
	if input.PoolSettings != nil {
		if len(input.PoolAutoscaling) > 0 {
			writeError(w, 422, "invalid_settings", "Save pool labels and taints separately from autoscaling.")
			return
		}
		s.updateClusterPoolSettings(w, r, resource, input)
		return
	}
	if saved.Mode == "multi" {
		s.reconfigureMultiCluster(w, r, resource, saved, input.Members, input.PoolAutoscaling)
		return
	}

	source, err := s.store.GetPipeline(r.Context(), resource.PipelineID)
	if err != nil {
		writeError(w, 409, "workflow_unavailable", "Cluster workflow is unavailable.")
		return
	}
	definition := clusterProvisioningStages(source.Definition)
	verified, failure := s.verifiedTopology(r.Context(), resource, "machines")
	if failure != nil {
		failure.write(w)
		return
	}
	desired, machines, err := maintenanceMachines(saved, input.clusterTopologyChange, verified.machines, stageMachineNode(definition, "machines"))
	if err != nil {
		writeError(w, 422, "invalid_maintenance", err.Error())
		return
	}
	if definition, err = withTopologyMaintenance(definition, "", verified, saved, desired, machines, true); err != nil {
		writeError(w, 409, "workflow_unavailable", err.Error())
		return
	}
	validated, failure := s.validatedManagedPipeline(r.Context(), resource.WorkspaceID, definition)
	if failure != nil {
		failure.write(w)
		return
	}
	pipeline := domain.Pipeline{ID: id.New("pipe"), WorkspaceID: resource.WorkspaceID, Name: fmt.Sprintf("maintain-%s-%s", resource.ID, id.New("change")), Definition: validated.Definition, Resolution: validated.Resolution, Validation: validated.Validation, Hash: validated.Hash}
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name)
	spec, _ := json.Marshal(desired)
	if err := s.store.CreateManagedClusterMaintenanceWithAutoscaling(r.Context(), resource.ID, resource.PipelineRunID, spec, pipeline, lifecycle, input.PoolAutoscaling, requestUser(r).ID); err != nil {
		var invalid *nodeautoscaling.InvalidSettings
		if errors.As(err, &invalid) {
			writeError(w, 422, "invalid_settings", invalid.Message)
		} else if errors.Is(err, storage.ErrConflict) {
			writeError(w, 409, "cluster_in_use", "Maintenance requires no queued or running experiments or other lifecycle operations.")
		} else {
			writeError(w, 500, "database_error", "Could not queue cluster maintenance.")
		}
		return
	}
	updated, err := s.store.GetManagedResource(r.Context(), resource.ID)
	if err != nil {
		writeError(w, 500, "database_error", "Could not read cluster maintenance.")
		return
	}
	writeJSON(w, 202, updated)
}

// managedClusterMachineProfiles lists the capacity of each machine, in the order of its names.
func managedClusterMachineProfiles(cluster managedKubernetesClusterInput) []managedMachineCapacity {
	profiles := appendManagedMachineProfiles(nil, cluster.ControlPlanes, cluster.ControlPlaneCapacity)
	profiles = appendManagedMachineProfiles(profiles, cluster.ManagementPool.Count, cluster.ManagementPool.Capacity)
	for _, pool := range cluster.ApplicationPools {
		profiles = appendManagedMachineProfiles(profiles, pool.Count, pool.Capacity)
	}
	return profiles
}

var errChangedCapacity = errors.New("Changed capacity must be within the supported range, and disks cannot shrink.")

const pruneStage = "prune-machines"

// isPruneStage tells the stage that removes drained VMs, of a cluster or of a member (c2-...).
func isPruneStage(id string) bool {
	return id == pruneStage || strings.HasSuffix(id, "-"+pruneStage)
}

// stageMachineNode is the template's Proxmox server in a machine stage.
func stageMachineNode(definition domain.PipelineDefinition, stageID string) string {
	var spec struct {
		Node string `json:"node"`
	}
	for _, stage := range definition.Stages {
		if stage.ID == stageID {
			_ = json.Unmarshal(stage.Spec, &spec)
		}
	}
	return spec.Node
}

// withTopologyMaintenance turns the machine and Kubernetes stages of one cluster, whose
// stage IDs start with prefix, into ones that bring its verified VMs to the planned ones.
// With prune, a stage after them removes the VMs that are no longer planned.
func withTopologyMaintenance(definition domain.PipelineDefinition, prefix string, verified verifiedTopology, saved, desired managedKubernetesClusterInput, machines []maintenanceMachine, prune bool) (domain.PipelineDefinition, error) {
	stages := []domain.PipelineStage{}
	var topology map[string]any
	var machinePlugin string
	reconciled := false
	for _, stage := range definition.Stages {
		switch stage.ID {
		case prefix + "machines":
			if json.Unmarshal(stage.Spec, &topology) != nil || topology == nil {
				return definition, errors.New("Machine configuration is invalid.")
			}
			verified.reconcile(topology, machines)
			machinePlugin = stage.PluginID
			stage.Spec, _ = json.Marshal(topology)
			stage.Title = maintenanceTitle(saved, prefix, "Reconcile VM placement and capacity")
			// The VMs keep the access they were created with.
			stage.Bindings = slices.DeleteFunc(slices.Clone(stage.Bindings), func(binding domain.PipelineBinding) bool { return binding.Path == "/machineAccessRef" })
			stages = append(stages, stage)
		case prefix + "kubernetes":
			var spec map[string]any
			if topology == nil || json.Unmarshal(stage.Spec, &spec) != nil || spec == nil {
				return definition, errors.New("Kubernetes configuration is invalid.")
			}
			delete(spec, "autoscaling")
			spec["reconcile"] = true
			spec["previousMachineSetRef"] = verified.machineSet.ID
			spec["nodePools"] = managedClusterNodePools(desired)
			spec["previousNodeSettings"] = managedApplicationNodeSettings(saved)
			stage.Spec, _ = json.Marshal(spec)
			stage.Title = maintenanceTitle(saved, prefix, "Reconcile Kubernetes nodes")
			stages = append(stages, stage)
			reconciled = true
			if prune {
				topology["prune"] = true
				topology["readyClusterRef"] = ""
				raw, _ := json.Marshal(topology)
				stages = append(stages, domain.PipelineStage{ID: prefix + pruneStage, PluginID: machinePlugin, Title: maintenanceTitle(saved, prefix, "Remove drained virtual machines"), Spec: raw, Bindings: []domain.PipelineBinding{{Path: "/readyClusterRef", FromStage: stage.ID, FromOutput: "cluster-connection"}}})
			}
		default:
			stages = append(stages, stage)
		}
	}
	if !reconciled {
		return definition, errors.New("Machine workflow is unavailable.")
	}
	definition.Stages = stages
	return definition, nil
}

func maintenanceTitle(cluster managedKubernetesClusterInput, prefix, title string) string {
	if prefix == "" {
		return title
	}
	return cluster.Name + " · " + title
}

func managedApplicationNodeSettings(input managedKubernetesClusterInput) map[string]placement.PoolSettings {
	result := map[string]placement.PoolSettings{}
	for _, pool := range input.ApplicationPools {
		for index := 1; index <= pool.Count; index++ {
			result[fmt.Sprintf("%s-%s-%d", input.Name, pool.Name, index)] = placement.PoolSettings{Labels: pool.Labels, Taints: pool.Taints}
		}
	}
	return result
}
