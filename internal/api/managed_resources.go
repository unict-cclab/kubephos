package api

import (
	"context"
	"encoding/json"
	"errors"

	"log/slog"

	"net/http"
	"regexp"

	"slices"

	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/placement"

	"kubephos.dev/kubephos/internal/storage"
)

func (s *Server) listMachineTemplates(response http.ResponseWriter, request *http.Request) {
	items, err := s.store.ListManagedResources(request.Context(), "machine-template")
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not list machine templates.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getMachineTemplate(response http.ResponseWriter, request *http.Request) {
	resource, err := s.store.GetManagedResource(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) || err == nil && resource.Kind != "machine-template" {
		writeError(response, http.StatusNotFound, "not_found", "Machine template not found.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read machine template.")
		return
	}
	writeJSON(response, http.StatusOK, resource)
}

func (s *Server) createMachineTemplate(response http.ResponseWriter, request *http.Request) {
	var input struct {
		WorkspaceID   string          `json:"workspaceId"`
		ConnectionID  string          `json:"connectionId"`
		Name          string          `json:"name"`
		Configuration json.RawMessage `json:"configuration"`
	}
	if err := decodeJSON(request, &input); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.ConnectionID = strings.TrimSpace(input.ConnectionID)
	if input.Name == "" || len(input.Name) > 32 || !shortResourceNamePattern.MatchString(input.Name) {
		writeError(response, http.StatusUnprocessableEntity, "invalid_name", "Template name must be a lowercase label with at most 32 characters.")
		return
	}
	connection, err := s.store.GetProviderConnectionConfiguration(request.Context(), input.ConnectionID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusUnprocessableEntity, "invalid_connection", "Select an existing infrastructure connection.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not validate the infrastructure connection.")
		return
	}
	plugin, err := s.pluginForCapability(connection.Provider, "infrastructure.machine-template.provision")
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "capability_unavailable", err.Error())
		return
	}
	configuration := map[string]any{}
	if len(input.Configuration) > 0 {
		if err := json.Unmarshal(input.Configuration, &configuration); err != nil {
			writeError(response, http.StatusBadRequest, "invalid_request", "Configuration must be a JSON object.")
			return
		}
	}
	configuration["connectionRef"] = connection.ID
	configuration["name"] = input.Name
	spec, err := json.Marshal(configuration)
	if err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", "Configuration could not be encoded.")
		return
	}
	release, valid := s.validateProvisioning(response, request, connection.ID, configuration, 1)
	if !valid {
		return
	}
	defer release()
	operation, failure := s.validatedManagedOperation(request.Context(), input.WorkspaceID, plugin, "Create VM template "+input.Name, spec)
	if failure != nil {
		failure.write(response)
		return
	}
	operation.Status = domain.OperationQueued
	manifest := plugin.Manifest()
	resource, err := s.store.CreateManagedResource(request.Context(), domain.ManagedResource{ID: id.New("tmpl"), WorkspaceID: input.WorkspaceID, Name: input.Name, Kind: "machine-template", Provider: connection.Provider, ConnectionID: connection.ID, PluginID: manifest.ID, PluginVersion: manifest.Version, PluginDigest: manifest.Runtime.Digest, Spec: spec}, operation)
	if err != nil {
		var databaseError *pgconn.PgError
		if errors.As(err, &databaseError) && databaseError.Code == "23505" {
			writeError(response, http.StatusConflict, "template_conflict", "A template with this name already exists for the selected connection.")
			return
		}
		writeError(response, http.StatusInternalServerError, "database_error", "Could not create the machine template workflow.")
		return
	}
	writeJSON(response, http.StatusAccepted, resource)
}

func (s *Server) deleteMachineTemplate(response http.ResponseWriter, request *http.Request) {
	resource, err := s.store.GetManagedResource(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) || err == nil && resource.Kind != "machine-template" {
		writeError(response, http.StatusNotFound, "not_found", "Machine template not found.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read machine template.")
		return
	}
	if resource.Status == "deletion-failed" {
		if err := s.store.ResetFailedManagedResourceDeletion(request.Context(), resource.ID); err != nil {
			writeError(response, http.StatusConflict, "cleanup_unavailable", "The failed template deletion cannot be retried in its current state.")
			return
		}
		resource, err = s.store.GetManagedResource(request.Context(), resource.ID)
		if err != nil {
			writeError(response, http.StatusInternalServerError, "database_error", "Could not reload the machine template lifecycle.")
			return
		}
	}
	if resource.Status != "ready" && resource.Status != "failed" && resource.Status != "canceled" {
		writeError(response, http.StatusConflict, "template_not_ready", "Only a completed machine template lifecycle can be deleted.")
		return
	}
	source, err := s.store.GetOperation(request.Context(), resource.OperationID)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read the template lifecycle.")
		return
	}
	operation, failure := s.validatedManagedCleanup(request.Context(), source)
	if failure != nil {
		failure.write(response)
		return
	}
	operation.Status = domain.OperationQueued
	if err := s.store.CreateManagedResourceDeletion(request.Context(), resource.ID, operation); errors.Is(err, storage.ErrConflict) {
		writeError(response, http.StatusConflict, "template_in_use", "The template is still in use or already being deleted.")
		return
	} else if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not create the template deletion workflow.")
		return
	}
	resource, err = s.store.GetManagedResource(request.Context(), resource.ID)
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read the template deletion workflow.")
		return
	}
	writeJSON(response, http.StatusAccepted, resource)
}

func (s *Server) listInfrastructureServices(response http.ResponseWriter, request *http.Request) {
	kind := strings.TrimSpace(request.URL.Query().Get("kind"))
	kinds := []string{"harbor", "nfs", "vm", "ai-server"}
	if kind != "" {
		if !infrastructureServiceKind(kind) {
			writeError(response, http.StatusUnprocessableEntity, "invalid_kind", "Resource kind must be harbor, nfs, vm or ai-server.")
			return
		}
		kinds = []string{kind}
	}
	items := []domain.ManagedResource{}
	for _, current := range kinds {
		resources, err := s.store.ListManagedResources(request.Context(), current)
		if err != nil {
			writeError(response, http.StatusInternalServerError, "database_error", "Could not list infrastructure services.")
			return
		}
		items = append(items, resources...)
	}
	slices.SortFunc(items, func(left, right domain.ManagedResource) int { return right.CreatedAt.Compare(left.CreatedAt) })
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getInfrastructureService(response http.ResponseWriter, request *http.Request) {
	resource, err := s.store.GetManagedResource(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) || err == nil && !infrastructureServiceKind(resource.Kind) {
		writeError(response, http.StatusNotFound, "not_found", "Infrastructure service not found.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read the infrastructure service.")
		return
	}
	writeJSON(response, http.StatusOK, resource)
}

type infrastructureServiceInput struct {
	Node         string `json:"node"`
	WorkspaceID  string `json:"workspaceId"`
	ConnectionID string `json:"connectionId"`
	TemplateID   string `json:"templateId"`
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	VMID         int    `json:"vmid"`
	Address      string `json:"address"`
	PrefixLength int    `json:"prefixLength"`
	Gateway      string `json:"gateway"`
	DNSServer    string `json:"dnsServer"`
	Cores        int    `json:"cores"`
	MemoryMiB    int    `json:"memoryMiB"`
	DiskGiB      int    `json:"diskGiB"`
	// Model is the catalog model of an AI server.
	Model string `json:"model,omitempty"`
}

func (s *Server) createInfrastructureService(response http.ResponseWriter, request *http.Request) {
	var input infrastructureServiceInput
	if err := decodeJSON(request, &input); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	// The AI server is created from the Angelo settings, which also check its model.
	if kind := strings.TrimSpace(input.Kind); kind == "ai-server" || !infrastructureServiceKind(kind) {
		writeError(response, http.StatusUnprocessableEntity, "invalid_kind", "Resource kind must be harbor, nfs or vm.")
		return
	}
	if resource, ok := s.provisionInfrastructureService(response, request, input); ok {
		writeJSON(response, http.StatusAccepted, resource)
	}
}

// provisionInfrastructureService validates a dedicated machine service and queues its
// workflow: the machine from the template, then the service installed on it. It writes
// the error response itself when it fails.
func (s *Server) provisionInfrastructureService(response http.ResponseWriter, request *http.Request, input infrastructureServiceInput) (domain.ManagedResource, bool) {
	input.WorkspaceID = strings.TrimSpace(input.WorkspaceID)
	input.ConnectionID = strings.TrimSpace(input.ConnectionID)
	input.TemplateID = strings.TrimSpace(input.TemplateID)
	input.Kind = strings.TrimSpace(input.Kind)
	input.Name = strings.TrimSpace(input.Name)
	input.Node = strings.TrimSpace(input.Node)
	input.Address = strings.TrimSpace(input.Address)
	input.Gateway = strings.TrimSpace(input.Gateway)
	input.DNSServer = strings.TrimSpace(input.DNSServer)
	if !infrastructureServiceKind(input.Kind) {
		writeError(response, http.StatusUnprocessableEntity, "invalid_kind", "Resource kind must be harbor, nfs, vm or ai-server.")
		return domain.ManagedResource{}, false
	}
	if input.Name == "" || len(input.Name) > 32 || !shortResourceNamePattern.MatchString(input.Name) {
		writeError(response, http.StatusUnprocessableEntity, "invalid_name", "Service name must be a lowercase label with at most 32 characters.")
		return domain.ManagedResource{}, false
	}
	connection, err := s.store.GetProviderConnectionConfiguration(request.Context(), input.ConnectionID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusUnprocessableEntity, "invalid_connection", "Select an existing infrastructure connection.")
		return domain.ManagedResource{}, false
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not validate the infrastructure connection.")
		return domain.ManagedResource{}, false
	}
	template, err := s.store.GetManagedResource(request.Context(), input.TemplateID)
	if errors.Is(err, storage.ErrNotFound) || err == nil && template.Kind != "machine-template" {
		writeError(response, http.StatusUnprocessableEntity, "invalid_template", "Select an existing machine template.")
		return domain.ManagedResource{}, false
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not validate the machine template.")
		return domain.ManagedResource{}, false
	}
	if template.Status != "ready" || template.ArtifactID == "" {
		writeError(response, http.StatusConflict, "template_not_ready", "The selected machine template is not ready.")
		return domain.ManagedResource{}, false
	}
	if template.ConnectionID != connection.ID || template.Provider != connection.Provider || template.WorkspaceID != input.WorkspaceID {
		writeError(response, http.StatusUnprocessableEntity, "template_mismatch", "The template must belong to the selected connection and workspace.")
		return domain.ManagedResource{}, false
	}
	var templateSpec struct {
		Node    string `json:"node"`
		VMID    int    `json:"vmid"`
		DiskGiB int    `json:"diskGiB"`
		SSHUser string `json:"sshUser"`
	}
	if err := json.Unmarshal(template.Spec, &templateSpec); err != nil || templateSpec.Node == "" || templateSpec.VMID < 100 || templateSpec.SSHUser == "" {
		writeError(response, http.StatusConflict, "template_invalid", "The saved machine template configuration is incomplete.")
		return domain.ManagedResource{}, false
	}
	if input.Node == "" {
		input.Node = templateSpec.Node
	}
	if !regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`).MatchString(input.Node) {
		writeError(response, 422, "invalid_node", "Select a valid Proxmox server.")
		return domain.ManagedResource{}, false
	}
	if input.VMID < 100 || input.VMID > 999999999 {
		writeError(response, http.StatusUnprocessableEntity, "invalid_vmid", "VM ID must be between 100 and 999999999.")
		return domain.ManagedResource{}, false
	}
	if input.Cores == 0 {
		input.Cores = map[string]int{"harbor": 4, "nfs": 2, "vm": 2, "ai-server": 8}[input.Kind]
	}
	if input.MemoryMiB == 0 {
		input.MemoryMiB = map[string]int{"harbor": 8192, "nfs": 4096, "vm": 2048, "ai-server": 16384}[input.Kind]
	}
	if input.DiskGiB == 0 {
		input.DiskGiB = map[string]int{"harbor": 100, "nfs": 200, "vm": max(32, templateSpec.DiskGiB), "ai-server": max(48, templateSpec.DiskGiB)}[input.Kind]
	}
	if input.Cores < 1 || input.Cores > 64 || input.MemoryMiB < 512 || input.MemoryMiB > 131072 || input.DiskGiB < templateSpec.DiskGiB || input.DiskGiB > 2048 {
		writeError(response, http.StatusUnprocessableEntity, "invalid_capacity", "Capacity is outside the supported range or smaller than the template disk.")
		return domain.ManagedResource{}, false
	}
	topologyPlugin, err := s.pluginForCapability(connection.Provider, "infrastructure.machine-topology.provision")
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "capability_unavailable", err.Error())
		return domain.ManagedResource{}, false
	}
	resourcePlugin := topologyPlugin
	if input.Kind != "vm" {
		serviceCapability := map[string]string{"harbor": "registry.oci.provision", "nfs": "storage.shared.provision", "ai-server": "assistant.model-server.provision"}[input.Kind]
		resourcePlugin, err = s.pluginForCapability("", serviceCapability)
		if err != nil {
			writeError(response, http.StatusUnprocessableEntity, "capability_unavailable", err.Error())
			return domain.ManagedResource{}, false
		}
	}

	topologySpec, _ := json.Marshal(map[string]any{
		"connectionRef": connection.ID, "machineTemplateRef": template.ArtifactID, "node": templateSpec.Node,
		"templateVMID": templateSpec.VMID, "baseVMID": input.VMID, "namePrefix": input.Name, "machineCount": 1,
		"machineNames": []string{input.Name}, "machineNodes": []string{input.Node},
		"addressStart": input.Address, "prefixLength": input.PrefixLength, "gateway": input.Gateway, "dnsServer": input.DNSServer,
		"cores": input.Cores, "memoryMiB": input.MemoryMiB, "diskGiB": input.DiskGiB, "sshUser": templateSpec.SSHUser, "cleanupAfterTest": false,
	})
	var allocationSpec map[string]any
	json.Unmarshal(topologySpec, &allocationSpec)
	release, valid := s.validateProvisioning(response, request, connection.ID, allocationSpec, 1)
	if !valid {
		return domain.ManagedResource{}, false
	}
	defer release()
	definition := infrastructureMachineDefinition(input.Kind, input.Name, input.Model, topologyPlugin.Manifest().ID, resourcePlugin.Manifest().ID, topologySpec)

	validated, failure := s.validatedManagedPipeline(request.Context(), input.WorkspaceID, definition)
	if failure != nil {
		failure.write(response)
		return domain.ManagedResource{}, false
	}
	resourceID := id.New("svc")
	if input.Kind == "vm" {
		resourceID = id.New("vm")
	}
	pipeline := domain.Pipeline{ID: id.New("pipe"), WorkspaceID: input.WorkspaceID, Name: "managed-" + input.Kind + "-" + resourceID, Description: "", Definition: validated.Definition, Resolution: validated.Resolution, Validation: validated.Validation, Hash: validated.Hash}
	run := domain.PipelineRun{ID: id.New("run"), PipelineID: pipeline.ID, WorkspaceID: input.WorkspaceID, Name: "Provision " + input.Name, PipelineHash: pipeline.Hash, ResultType: pipeline.Resolution.Result.Type, ResultVersion: pipeline.Resolution.Result.Version}
	for position, stage := range pipeline.Definition.Stages {
		run.Stages = append(run.Stages, domain.PipelineRunStage{ID: run.ID + "_" + stage.ID, RunID: run.ID, Position: position + 1, StageID: stage.ID, PluginID: stage.PluginID, Title: stage.Title, Status: domain.StepPending})
	}
	managedSpec, _ := json.Marshal(input)
	manifest := resourcePlugin.Manifest()
	resource, err := s.store.CreateManagedPipelineResource(request.Context(), domain.ManagedResource{ID: resourceID, WorkspaceID: input.WorkspaceID, Name: input.Name, Kind: input.Kind, Provider: connection.Provider, ConnectionID: connection.ID, PluginID: manifest.ID, PluginVersion: manifest.Version, PluginDigest: manifest.Runtime.Digest, Spec: managedSpec}, pipeline, run, []domain.ManagedResourceDependency{{ResourceID: resourceID, DependsOnID: template.ID, Relation: "machine-template"}})
	if err != nil {
		var databaseError *pgconn.PgError
		if errors.As(err, &databaseError) && databaseError.Code == "23505" {
			writeError(response, http.StatusConflict, "service_conflict", "A service with this name already exists for the selected connection.")
			return domain.ManagedResource{}, false
		}
		writeError(response, http.StatusInternalServerError, "database_error", "Could not create the infrastructure service workflow.")
		return domain.ManagedResource{}, false
	}
	return resource, true
}

type managedNodePoolInput struct {
	Taints   []placement.Taint      `json:"taints,omitempty"`
	Labels   map[string]string      `json:"labels,omitempty"`
	Name     string                 `json:"name"`
	Count    int                    `json:"count"`
	Zones    []string               `json:"zones"`
	Capacity managedMachineCapacity `json:"capacity"`
}

type managedMachineCapacity struct {
	Cores     int `json:"cores"`
	MemoryMiB int `json:"memoryMiB"`
	DiskGiB   int `json:"diskGiB"`
}

type managedMachineAllocation struct {
	VMID    int    `json:"vmid"`
	Address string `json:"address"`
}
type managedKubernetesClusterInput struct {
	MachineAllocations map[string]managedMachineAllocation `json:"machineAllocations,omitempty"`
	SharedSSHKey       bool                                `json:"sharedSSHKey,omitempty"`
	Mode               string                              `json:"mode,omitempty"`
	Members            []managedKubernetesClusterInput     `json:"members,omitempty"`
	Networking         string                              `json:"networking,omitempty"`
	ClusterID          int                                 `json:"clusterId,omitempty"`
	PodCIDR            string                              `json:"podCIDR,omitempty"`
	ServiceCIDR        string                              `json:"serviceCIDR,omitempty"`
	MachineNodes       map[string]string                   `json:"machineNodes"`
	// MachineStorages names the disk storage of the VMs that do not use the template's.
	MachineStorages      map[string]string      `json:"machineStorages,omitempty"`
	WorkspaceID          string                 `json:"workspaceId"`
	ConnectionID         string                 `json:"connectionId"`
	TemplateID           string                 `json:"templateId"`
	HarborID             string                 `json:"harborId"`
	NFSID                string                 `json:"nfsId"`
	Name                 string                 `json:"name"`
	BaseVMID             int                    `json:"baseVMID"`
	AddressStart         string                 `json:"addressStart"`
	PrefixLength         int                    `json:"prefixLength"`
	Gateway              string                 `json:"gateway"`
	DNSServer            string                 `json:"dnsServer"`
	ControlPlanes        int                    `json:"controlPlanes"`
	ControlPlaneZones    []string               `json:"controlPlaneZones"`
	ControlPlaneCapacity managedMachineCapacity `json:"controlPlaneCapacity"`
	ManagementPool       managedNodePoolInput   `json:"managementPool"`
	ApplicationPools     []managedNodePoolInput `json:"applicationPools"`
	ManagedProfile       string                 `json:"managedProfile"`
	ScrapeInterval       string                 `json:"scrapeInterval"`
	Retention            string                 `json:"retention"`
	// HostMetricsTargets are exporters outside the clusters, such as the ones on the Proxmox hosts.
	HostMetricsTargets []string `json:"hostMetricsTargets,omitempty"`
	// Latency is what a multi cluster environment emulates between its clusters.
	Latency *environmentLatency `json:"latency,omitempty"`
	// Components lists the installed cluster components; absent on clusters created before selection existed.
	Components []string `json:"components,omitempty"`
}

func (s *Server) listKubernetesClusters(response http.ResponseWriter, request *http.Request) {
	items, err := s.visibleKubernetesClusters(request.Context(), requestUser(request))
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not list Kubernetes clusters.")
		return
	}
	for index := range items {
		items[index] = withInstalledComponents(items[index])
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

// visibleKubernetesClusters are every cluster for an administrator, and the clusters
// assigned to anyone else.
func (s *Server) visibleKubernetesClusters(ctx context.Context, user domain.User) ([]domain.ManagedResource, error) {
	items, err := s.store.ListManagedResources(ctx, "kubernetes-cluster")
	if err != nil || user.Role == "admin" {
		return items, err
	}
	assignments, err := s.store.ListClusterAssignments(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, assignment := range assignments {
		allowed[assignment.ClusterResourceID] = true
	}
	return slices.DeleteFunc(items, func(item domain.ManagedResource) bool { return !allowed[item.ID] }), nil
}

func (s *Server) getKubernetesCluster(response http.ResponseWriter, request *http.Request) {
	resource, err := s.store.GetManagedResource(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) || err == nil && resource.Kind != "kubernetes-cluster" {
		writeError(response, http.StatusNotFound, "not_found", "Kubernetes cluster not found.")
		return
	}
	if err != nil {
		slog.Error("read managed cluster", "error", err)
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read the Kubernetes cluster.")
		return
	}
	if !s.validateClusterAssignment(response, request, requestUser(request), resource.ID) {
		return
	}
	writeJSON(response, http.StatusOK, withInstalledComponents(resource))
}

func infrastructureServiceKind(kind string) bool {
	return kind == "harbor" || kind == "nfs" || kind == "vm" || kind == "ai-server"
}

func infrastructureMachineDefinition(kind, name, model, topologyPluginID, servicePluginID string, topologySpec json.RawMessage) domain.PipelineDefinition {
	definition := domain.PipelineDefinition{
		Stages: []domain.PipelineStage{{ID: "machine", PluginID: topologyPluginID, Title: "Provision dedicated machine", Spec: topologySpec}},
		Result: domain.PipelineOutput{Stage: "machine", Output: "machine-set"},
	}
	if kind == "vm" {
		definition.Stages[0].Title = "Provision VM"
		return definition
	}
	spec := map[string]any{"machineSetRef": "", "machineAccessRef": ""}
	switch kind {
	case "harbor":
		spec["registryName"] = name
	case "nfs":
		spec["storageName"] = name
	case "ai-server":
		spec["model"] = model
	}
	raw, _ := json.Marshal(spec)
	definition.Stages = append(definition.Stages, domain.PipelineStage{
		ID: "service", PluginID: servicePluginID, Title: map[string]string{"harbor": "Install and verify harbor", "nfs": "Install and verify nfs", "ai-server": "Install and verify the AI server"}[kind], Spec: raw,
		Bindings: []domain.PipelineBinding{{Path: "/machineSetRef", FromStage: "machine", FromOutput: "machine-set"}, {Path: "/machineAccessRef", FromStage: "machine", FromOutput: "machine-access"}},
	})
	definition.Result = domain.PipelineOutput{Stage: "service", Output: map[string]string{"harbor": "registry-endpoint", "nfs": "shared-storage-endpoint", "ai-server": "model-server"}[kind]}
	return definition
}
