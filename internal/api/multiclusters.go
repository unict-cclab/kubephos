package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/provisioning"
)

// maxMultiClusterMembers bounds a Cilium ClusterMesh environment. Cilium accepts
// up to 255 cluster IDs; the managed profile keeps the full mesh small enough to
// connect and verify every pair in one workflow.
const maxMultiClusterMembers = 8

func validateMultiClusterMembers(input managedKubernetesClusterInput) error {
	if !shortResourceNamePattern.MatchString(input.Name) || strings.HasSuffix(input.Name, "-") {
		return fmt.Errorf("Use a lowercase environment name of letters, numbers and hyphens that starts and ends with a letter or number.")
	}
	if len(input.Members) < 2 || len(input.Members) > maxMultiClusterMembers {
		return fmt.Errorf("A multi cluster environment requires two to %d clusters.", maxMultiClusterMembers)
	}
	names, ids := map[string]bool{}, map[int]bool{}
	networks := []netip.Prefix{}
	for _, member := range input.Members {
		if !shortResourceNamePattern.MatchString(member.Name) || strings.HasSuffix(member.Name, "-") || names[member.Name] || member.Name == "default" {
			return fmt.Errorf("Each cluster requires a unique lowercase name of letters, numbers and hyphens that starts and ends with a letter or number.")
		}
		names[member.Name] = true
		if member.ClusterID < 1 || member.ClusterID > 255 || ids[member.ClusterID] {
			return fmt.Errorf("Each cluster requires a unique Cilium ID between 1 and 255.")
		}
		ids[member.ClusterID] = true
		if len(member.Members) > 0 {
			return fmt.Errorf("Clusters cannot contain nested environments.")
		}
		for _, value := range []string{member.PodCIDR, member.ServiceCIDR} {
			prefix, err := netip.ParsePrefix(value)
			if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() || prefix.Bits() < 16 || prefix.Bits() > 24 {
				return fmt.Errorf("Each cluster requires aligned IPv4 pod and service CIDRs with a prefix between 16 and 24.")
			}
			for _, previous := range networks {
				if previous.Overlaps(prefix) {
					return fmt.Errorf("Cluster pod and service networks must not overlap: %s and %s.", prefix, previous)
				}
			}
			networks = append(networks, prefix)
		}
	}
	return nil
}
func (s *Server) createMultiCluster(response http.ResponseWriter, request *http.Request, input managedKubernetesClusterInput) {
	if err := validateMultiClusterMembers(input); err != nil {
		writeError(response, http.StatusUnprocessableEntity, "invalid_multicluster", err.Error())
		return
	}
	meshPlugin, err := s.pluginForCapability("", "cluster.mesh.connect")
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "capability_unavailable", err.Error())
		return
	}
	preparedMembers := []*preparedManagedCluster{}
	definition := domain.PipelineDefinition{}
	meshMembers := []map[string]any{}
	bindings := []domain.PipelineBinding{}
	for index, member := range input.Members {
		prepared := s.prepareManagedCluster(response, request, multiClusterMemberInput(input, member))
		if prepared == nil {
			return
		}
		preparedMembers = append(preparedMembers, prepared)
		prefix := fmt.Sprintf("c%d-", index+1)
		for _, stage := range prepared.Definition.Stages {
			stage.ID = prefix + stage.ID
			stage.Title = member.Name + " · " + stage.Title
			for i := range stage.Bindings {
				stage.Bindings[i].FromStage = prefix + stage.Bindings[i].FromStage
			}
			definition.Stages = append(definition.Stages, stage)
		}
		meshMembers = append(meshMembers, map[string]any{"name": member.Name, "clusterId": member.ClusterID, "podCIDR": member.PodCIDR, "connectionRef": "", "observabilityRef": "", "platformRef": "", "inventoryRef": ""})
		for _, binding := range []struct{ field, stage, output string }{{"connectionRef", "kubernetes", "cluster-connection"}, {"observabilityRef", "observability", "observability-capability"}, {"platformRef", "platform", "managed-platform-capability"}, {"inventoryRef", "kubernetes", "cluster-inventory"}} {
			bindings = append(bindings, domain.PipelineBinding{Path: fmt.Sprintf("/members/%d/%s", index, binding.field), FromStage: prefix + binding.stage, FromOutput: binding.output})
		}
	}
	release, failure := s.validateMemberAllocations(request.Context(), preparedMembers, input.Members)
	if failure != nil {
		failure.write(response)
		return
	}
	defer release()
	meshSpec := map[string]any{"name": input.Name, "members": meshMembers}
	delays, err := meshLatency(input.Latency, memberInputs(preparedMembers))
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "invalid_latency", err.Error())
		return
	}
	if len(delays) > 0 {
		meshSpec["latency"] = delays
	}
	definition.Stages = append(definition.Stages, domain.PipelineStage{ID: "mesh", PluginID: meshPlugin.Manifest().ID, Title: "Connect and verify Cilium ClusterMesh", Spec: marshalRaw(meshSpec), Bindings: bindings})
	definition.Result = domain.PipelineOutput{Stage: "mesh", Output: "cluster-environment"}
	definition = withParallelClusterProvisioning(withSharedMultiClusterSSHKey(definition, len(input.Members)), len(input.Members))
	input.SharedSSHKey = true
	input.Networking = "cilium"
	input.ManagedProfile = "2026.10.multicluster"
	input.Members = memberInputs(preparedMembers)
	input.Components = preparedMembers[0].Input.Components
	input.HostMetricsTargets = preparedMembers[0].Input.HostMetricsTargets
	prepared := *preparedMembers[0]
	prepared.Input = input
	prepared.Definition = definition
	prepared.Manifest = meshPlugin.Manifest()
	for _, member := range preparedMembers[1:] {
		prepared.ExtraDependencyIDs = append(prepared.ExtraDependencyIDs, member.DependencyIDs...)
	}
	s.persistManagedCluster(response, request, &prepared)
}

// multiClusterMemberInput applies the environment settings to one member. A
// member may name its own Proxmox connection, template, Harbor and NFS, for
// clusters placed on another Proxmox cluster; otherwise it uses the environment's.
func multiClusterMemberInput(environment, member managedKubernetesClusterInput) managedKubernetesClusterInput {
	member.WorkspaceID = environment.WorkspaceID
	if strings.TrimSpace(member.ConnectionID) == "" {
		member.ConnectionID, member.TemplateID, member.HarborID, member.NFSID = environment.ConnectionID, environment.TemplateID, environment.HarborID, environment.NFSID
	}
	member.ScrapeInterval, member.Retention = environment.ScrapeInterval, environment.Retention
	member.HostMetricsTargets = environment.HostMetricsTargets
	member.Components = environment.Components
	member.Mode, member.Networking = "single", "cilium"
	member.Members, member.Latency = nil, nil
	member.ControlPlaneZones = []string{member.Name}
	member.ManagementPool.Zones = []string{member.Name}
	for i := range member.ApplicationPools {
		member.ApplicationPools[i].Zones = []string{member.Name}
	}
	return member
}

func memberInputs(prepared []*preparedManagedCluster) []managedKubernetesClusterInput {
	members := make([]managedKubernetesClusterInput, len(prepared))
	for index, member := range prepared {
		members[index] = member.Input
	}
	return members
}

// validateMemberAllocations locks every Proxmox connection the new members use,
// in a fixed order, and checks their VM IDs and addresses against that
// connection's inventory and the networks of the whole mesh.
func (s *Server) validateMemberAllocations(ctx context.Context, prepared []*preparedManagedCluster, mesh []managedKubernetesClusterInput) (func(), *managedOperationFailure) {
	connections := []string{}
	for _, member := range prepared {
		if !slices.Contains(connections, member.Connection.ID) {
			connections = append(connections, member.Connection.ID)
		}
	}
	slices.Sort(connections)
	releases := []func(){}
	release := func() {
		for index := len(releases) - 1; index >= 0; index-- {
			releases[index]()
		}
	}
	inventories := map[string]*provisioning.Inventory{}
	for _, connectionID := range connections {
		unlock, err := s.store.LockProvisioning(ctx, connectionID)
		if err != nil {
			release()
			return nil, &managedOperationFailure{status: http.StatusConflict, code: "allocation_busy", message: "Another provisioning request is being validated. Please retry."}
		}
		releases = append(releases, unlock)
		inventory, _, err := s.provisioningInventory(ctx, connectionID, "", true)
		if err != nil {
			release()
			return nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "inventory_unavailable", message: err.Error()}
		}
		inventories[connectionID] = inventory
	}
	for _, member := range prepared {
		inventory := inventories[member.Connection.ID]
		allocation := provisioning.Allocation{VMID: member.Input.BaseVMID, Network: provisioning.Network{Address: member.Input.AddressStart, PrefixLength: member.Input.PrefixLength, Gateway: member.Input.Gateway, DNSServer: member.Input.DNSServer}}
		if err := inventory.Validate(allocation, member.MachineCount); err != nil {
			release()
			return nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "allocation_conflict", message: member.Input.Name + ": " + err.Error()}
		}
		if meshNetworksOverlap(allocation.Address, allocation.PrefixLength, mesh) {
			release()
			return nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "network_conflict", message: "VM, pod and service networks must not overlap."}
		}
		inventory.Reserve(allocation.VMID, member.MachineCount, allocation.Network)
	}
	return release, nil
}

func meshNetworksOverlap(address string, prefixLength int, mesh []managedKubernetesClusterInput) bool {
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return false
	}
	vms := netip.PrefixFrom(ip, prefixLength)
	for _, member := range mesh {
		for _, cidr := range []string{member.PodCIDR, member.ServiceCIDR} {
			if network, err := netip.ParsePrefix(cidr); err == nil && network.Overlaps(vms) {
				return true
			}
		}
	}
	return false
}

func multiClusterSpec(raw json.RawMessage) (managedKubernetesClusterInput, bool) {
	var value managedKubernetesClusterInput
	err := json.Unmarshal(raw, &value)
	return value, err == nil && value.Mode == "multi"
}
