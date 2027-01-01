package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/workflows"
)

const (
	meshPluginID               = "io.kubephos.cluster.cilium.mesh"
	memberAdditionPipelineName = "add-member-"
	memberDiscardPipelineName  = "discard-member-"
	memberRemovalPipelineName  = "remove-member-"
	// memberMaintenancePipelineName changes the VMs of some clusters.
	memberMaintenancePipelineName = "maintain-members-"
)

var meshMemberBindings = []struct{ field, stage, output string }{
	{"connectionRef", "kubernetes", "cluster-connection"},
	{"observabilityRef", "observability", "observability-capability"},
	{"platformRef", "platform", "managed-platform-capability"},
	{"inventoryRef", "kubernetes", "cluster-inventory"},
}

// addMultiClusterMember provisions one more cluster and connects it to the mesh
// of a ready multi cluster environment. The existing members keep their machines
// and services: their stages are reused as completed, and only the new member
// and the mesh stage run.
func (s *Server) addMultiClusterMember(w http.ResponseWriter, r *http.Request) {
	resource, saved, ok := s.readyMultiCluster(w, r)
	if !ok {
		return
	}
	var input managedKubernetesClusterInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	member := multiClusterMemberInput(saved, input)
	members := append(slices.Clone(saved.Members), member)
	if err := validateMultiClusterMembers(managedKubernetesClusterInput{Name: saved.Name, Members: members}); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_multicluster", err.Error())
		return
	}
	prepared := s.prepareManagedCluster(w, r, member)
	if prepared == nil {
		return
	}
	release, failure := s.validateMemberAllocations(r.Context(), []*preparedManagedCluster{prepared}, members)
	if failure != nil {
		failure.write(w)
		return
	}
	defer release()
	source, err := s.store.GetPipeline(r.Context(), resource.PipelineID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The cluster workflow is unavailable.")
		return
	}
	definition, err := memberAdditionDefinition(source.Definition, prepared.Definition, prepared.Input)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", err.Error())
		return
	}
	run, err := s.store.GetPipelineRun(r.Context(), resource.PipelineRunID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The cluster lifecycle is unavailable.")
		return
	}
	pipeline, reused, failure := s.membershipPipeline(r, resource, run, definition, memberAdditionPipelineName)
	if failure != nil {
		failure.write(w)
		return
	}
	// The new member has no completed stage yet: check it live as a cluster of its own.
	checked, failure := s.validatedManagedPipeline(r.Context(), resource.WorkspaceID, prepared.Definition)
	if failure != nil {
		failure.write(w)
		return
	}
	pipeline.Validation = checked.Validation
	if pipeline.Hash, err = workflows.Fingerprint(pipeline.Definition, pipeline.Resolution); err != nil {
		writeError(w, http.StatusInternalServerError, "planning_failed", "Could not fingerprint the cluster addition.")
		return
	}
	desired := saved
	desired.Members = append(slices.Clone(saved.Members), prepared.Input)
	desiredSpec, _ := json.Marshal(desired)
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name+": add "+prepared.Input.Name)
	dependencies := managedClusterDependencies(resource.ID, prepared.DependencyIDs)
	s.queueMembershipChange(w, r, resource, resource.PipelineRunID, desiredSpec, pipeline, lifecycle, reused, dependencies)
}

// discardMultiClusterMemberAddition undoes an addition whose new member failed
// before the mesh stage: it removes only what the new member created, keeps the
// other members as they are and connects the mesh again without the new member.
func (s *Server) discardMultiClusterMemberAddition(w http.ResponseWriter, r *http.Request) {
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || resource.Kind != "kubernetes-cluster" {
		writeError(w, http.StatusNotFound, "not_found", "Kubernetes cluster not found.")
		return
	}
	var saved managedKubernetesClusterInput
	if json.Unmarshal(resource.Spec, &saved) != nil || saved.Mode != "multi" || len(saved.Members) < 3 {
		writeError(w, http.StatusConflict, "multi_cluster_required", "Only a multi cluster environment with an added cluster can discard it.")
		return
	}
	if resource.Status != "maintenance-failed" || resource.RecreationPipelineID == "" || resource.RecreationPipelineRunID == "" {
		writeError(w, http.StatusConflict, "discard_unavailable", "Only a failed cluster addition can be discarded.")
		return
	}
	failedPipeline, err := s.store.GetPipeline(r.Context(), resource.RecreationPipelineID)
	if err != nil || !strings.HasPrefix(failedPipeline.Name, memberAdditionPipelineName) {
		writeError(w, http.StatusConflict, "discard_unavailable", "The failed workflow did not add a cluster.")
		return
	}
	failedRun, err := s.store.GetPipelineRun(r.Context(), resource.RecreationPipelineRunID)
	if err != nil || failedRun.Status != domain.OperationFailed && failedRun.Status != domain.OperationCanceled {
		writeError(w, http.StatusConflict, "discard_unavailable", "The failed cluster addition is unavailable.")
		return
	}
	added := len(saved.Members)
	prefix := fmt.Sprintf("c%d-", added)
	provision, err := memberRemovalDefinition(failedPipeline.Definition, added, added-1)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", err.Error())
		return
	}
	removed := []domain.PipelineRunStage{}
	for _, stage := range slices.Backward(failedRun.Stages) {
		if strings.HasPrefix(stage.StageID, prefix) {
			removed = append(removed, stage)
		}
	}
	cleanups, failure := s.stageCleanups(r.Context(), removed, false)
	if failure != nil {
		failure.write(w)
		return
	}
	pipeline, reused, failure := s.membershipPipeline(r, resource, failedRun, provision, memberDiscardPipelineName)
	if failure != nil {
		failure.write(w)
		return
	}
	if pipeline, err = withCleanupsFirst(pipeline, cleanups, "The added cluster is removed before the mesh is connected again."); err != nil {
		writeError(w, http.StatusInternalServerError, "planning_failed", "Could not fingerprint the discarded addition.")
		return
	}
	previous := saved
	previous.Members = slices.Clone(saved.Members[:added-1])
	previousSpec, _ := json.Marshal(previous)
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name+": discard "+saved.Members[added-1].Name)
	s.queueMembershipChange(w, r, resource, resource.RecreationPipelineRunID, previousSpec, pipeline, lifecycle, reused, nil)
}

// membershipRetryPrefix returns the name prefix of a failed change that a retry continues
// from its failed stage, so that it never recreates the other clusters.
func membershipRetryPrefix(pipelineName string) (string, bool) {
	for _, prefix := range []string{memberDiscardPipelineName, memberRemovalPipelineName, memberMaintenancePipelineName, meshLatencyPipelineName} {
		if strings.HasPrefix(pipelineName, prefix) {
			return prefix, true
		}
	}
	return "", false
}

// retryMembershipChange runs a failed change of an environment again. Completed stages,
// a removed cluster's cleanups included, are reused; the rest runs again.
func (s *Server) retryMembershipChange(w http.ResponseWriter, r *http.Request, resource domain.ManagedResource, failedRun domain.PipelineRun, failedPipeline domain.Pipeline) {
	reused := []string{}
	for _, stage := range failedRun.Stages {
		if stage.StageID != "mesh" && stage.Status == domain.StepSucceeded && stage.OperationID != "" {
			reused = append(reused, stage.StageID)
		}
	}
	pipeline := failedPipeline
	pipeline.ID = id.New("pipe")
	prefix, _ := membershipRetryPrefix(failedPipeline.Name)
	pipeline.Name = prefix + resource.ID + "-" + id.New("change")
	lifecycle := pipelineRunForManagedPipeline(pipeline, strings.TrimSuffix(failedRun.Name, " (retry)")+" (retry)")
	s.queueMembershipChange(w, r, resource, failedRun.ID, resource.Spec, pipeline, lifecycle, reused, nil)
}

func (s *Server) readyMultiCluster(w http.ResponseWriter, r *http.Request) (domain.ManagedResource, managedKubernetesClusterInput, bool) {
	var saved managedKubernetesClusterInput
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || resource.Kind != "kubernetes-cluster" {
		writeError(w, http.StatusNotFound, "not_found", "Kubernetes cluster not found.")
		return resource, saved, false
	}
	if json.Unmarshal(resource.Spec, &saved) != nil || saved.Mode != "multi" {
		writeError(w, http.StatusConflict, "multi_cluster_required", "Select a multi cluster environment.")
		return resource, saved, false
	}
	if resource.Status != "ready" || resource.PipelineID == "" || resource.PipelineRunID == "" {
		writeError(w, http.StatusConflict, "cluster_not_ready", "Only a ready environment can change its clusters.")
		return resource, saved, false
	}
	return resource, saved, true
}

// membershipPipeline validates a changed environment workflow and lists the
// stages of the current run to reuse: every completed member stage the new
// workflow still contains. The mesh always runs again.
func (s *Server) membershipPipeline(r *http.Request, resource domain.ManagedResource, run domain.PipelineRun, definition domain.PipelineDefinition, name string) (domain.Pipeline, []string, *managedOperationFailure) {
	return s.membershipPipelineContext(r.Context(), resource, run, definition, name)
}
func (s *Server) membershipPipelineContext(ctx context.Context, resource domain.ManagedResource, run domain.PipelineRun, definition domain.PipelineDefinition, name string) (domain.Pipeline, []string, *managedOperationFailure) {
	validated, err := workflows.ValidateDeferred(ctx, s.registry, definition)
	if err != nil {
		return domain.Pipeline{}, nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_pipeline", message: err.Error()}
	}
	if !validated.Validation.Valid {
		return domain.Pipeline{}, nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, payload: map[string]any{"code": "validation_failed", "validation": validated.Validation}}
	}
	reusedStages := slices.DeleteFunc(slices.Clone(run.Stages), func(stage domain.PipelineRunStage) bool {
		return stage.StageID == "mesh" || stage.Status != domain.StepSucceeded || !slices.ContainsFunc(validated.Definition.Stages, func(item domain.PipelineStage) bool { return item.ID == stage.StageID })
	})
	if _, err := s.completedStageOutputs(ctx, resource.WorkspaceID, reusedStages); err != nil || len(reusedStages) == 0 {
		return domain.Pipeline{}, nil, &managedOperationFailure{status: http.StatusConflict, code: "workflow_unavailable", message: "The completed clusters are no longer available to reuse."}
	}
	reused := make([]string, len(reusedStages))
	for index, stage := range reusedStages {
		reused[index] = stage.StageID
	}
	pipeline := domain.Pipeline{ID: id.New("pipe"), WorkspaceID: resource.WorkspaceID, Name: name + resource.ID + "-" + id.New("change"), Definition: validated.Definition, Resolution: validated.Resolution, Validation: validated.Validation}
	return pipeline, reused, nil
}

func (s *Server) queueMembershipChange(w http.ResponseWriter, r *http.Request, resource domain.ManagedResource, expectedRunID string, spec json.RawMessage, pipeline domain.Pipeline, run domain.PipelineRun, reused []string, dependencies []domain.ManagedResourceDependency) {
	err := s.store.CreateManagedClusterMemberAddition(r.Context(), resource.ID, expectedRunID, spec, pipeline, run, reused, dependencies)
	s.writeMembershipChange(w, r, resource, err)
}

// memberAdditionDefinition returns the environment workflow with one more
// member: the saved member stages, the new member's stages under the next
// prefix, and the mesh stage extended with the new member.
func memberAdditionDefinition(source, member domain.PipelineDefinition, input managedKubernetesClusterInput) (domain.PipelineDefinition, error) {
	stages, mesh, meshSpec, err := splitMeshStage(source)
	if err != nil {
		return domain.PipelineDefinition{}, err
	}
	members, _ := meshSpec["members"].([]any)
	index := len(members)
	prefix := fmt.Sprintf("c%d-", index+1)
	for _, stage := range stages {
		if strings.HasPrefix(stage.ID, prefix) {
			return domain.PipelineDefinition{}, errors.New("the saved workflow already has stages for the new cluster")
		}
	}
	for _, stage := range member.Stages {
		stage.ID = prefix + stage.ID
		stage.Title = input.Name + " · " + stage.Title
		stage.DependsOn = nil
		stage.Bindings = slices.Clone(stage.Bindings)
		for i := range stage.Bindings {
			stage.Bindings[i].FromStage = prefix + stage.Bindings[i].FromStage
		}
		stages = append(stages, stage)
	}
	meshSpec["members"] = append(members, map[string]any{"name": input.Name, "clusterId": input.ClusterID, "podCIDR": input.PodCIDR, "connectionRef": "", "observabilityRef": "", "platformRef": "", "inventoryRef": ""})
	mesh.Spec = marshalRaw(meshSpec)
	mesh.DependsOn = nil
	mesh.Bindings = slices.Clone(mesh.Bindings)
	for _, binding := range meshMemberBindings {
		mesh.Bindings = append(mesh.Bindings, domain.PipelineBinding{Path: fmt.Sprintf("/members/%d/%s", index, binding.field), FromStage: prefix + binding.stage, FromOutput: binding.output})
	}
	definition := domain.PipelineDefinition{Stages: append(stages, mesh), Result: source.Result}
	return withParallelClusterProvisioning(withSharedMultiClusterSSHKey(definition, index+1), index+1), nil
}

// memberRemovalDefinition returns the workflow of an environment with members clusters
// without the one at index: the other clusters' stages, renumbered after the removed one,
// and the mesh stage restricted to them.
func memberRemovalDefinition(source domain.PipelineDefinition, members, index int) (domain.PipelineDefinition, error) {
	stages, mesh, meshSpec, err := splitMeshStage(source)
	if err != nil {
		return domain.PipelineDefinition{}, err
	}
	saved, _ := meshSpec["members"].([]any)
	if len(saved) != members || members < 3 || index < 0 || index >= members {
		return domain.PipelineDefinition{}, errors.New("the saved mesh does not match the environment's clusters")
	}
	kept := []domain.PipelineStage{}
	for _, stage := range append(stages, mesh) {
		id, removed := stageAfterRemoval(stage.ID, index)
		if removed {
			continue
		}
		stage.ID = id
		dependencies := []string{}
		for _, dependency := range stage.DependsOn {
			if id, removed := stageAfterRemoval(dependency, index); !removed {
				dependencies = append(dependencies, id)
			}
		}
		stage.DependsOn = dependencies
		bindings := []domain.PipelineBinding{}
		for _, binding := range stage.Bindings {
			from, removed := stageAfterRemoval(binding.FromStage, index)
			if removed {
				continue
			}
			var member int
			var field string
			if _, err := fmt.Sscanf(binding.Path, "/members/%d/%s", &member, &field); err == nil && member > index {
				binding.Path = fmt.Sprintf("/members/%d/%s", member-1, field)
			}
			binding.FromStage = from
			bindings = append(bindings, binding)
		}
		stage.Bindings = bindings
		kept = append(kept, stage)
	}
	removed, _ := saved[index].(map[string]any)
	if latency, ok := meshSpec["latency"].([]any); ok {
		meshSpec["latency"] = slices.DeleteFunc(latency, func(item any) bool {
			link, _ := item.(map[string]any)
			clusters, _ := link["clusters"].([]any)
			return slices.Contains(clusters, removed["name"])
		})
	}
	meshSpec["members"] = slices.Delete(slices.Clone(saved), index, index+1)
	kept[len(kept)-1].Spec = marshalRaw(meshSpec)
	// Without the first cluster, the next one provides the shared SSH key: it already has it.
	for position, stage := range kept {
		var spec map[string]any
		if stage.ID == "c1-machines" && json.Unmarshal(stage.Spec, &spec) == nil && spec["machineAccessRef"] == "" {
			delete(spec, "machineAccessRef")
			kept[position].Spec = marshalRaw(spec)
		}
	}
	definition := domain.PipelineDefinition{Stages: kept, Result: source.Result, MaxParallelStages: source.MaxParallelStages}
	return withSharedMultiClusterSSHKey(definition, members-1), nil
}

var memberStagePattern = regexp.MustCompile(`^c([0-9]+)-(.+)$`)

// stageAfterRemoval renumbers a stage ID (c3-machines becomes c2-machines) once the cluster
// at index is gone, or tells that the stage belongs to that cluster.
func stageAfterRemoval(id string, index int) (string, bool) {
	match := memberStagePattern.FindStringSubmatch(id)
	if match == nil {
		return id, false
	}
	member, _ := strconv.Atoi(match[1])
	if member == index+1 {
		return "", true
	}
	if member > index+1 {
		member--
	}
	return fmt.Sprintf("c%d-%s", member, match[2]), false
}

// splitMeshStage returns the provisioning stages without the mesh, the mesh
// stage and its decoded specification.
func splitMeshStage(source domain.PipelineDefinition) ([]domain.PipelineStage, domain.PipelineStage, map[string]any, error) {
	stages := []domain.PipelineStage{}
	var mesh domain.PipelineStage
	found := false
	for _, stage := range clusterProvisioningStages(source).Stages {
		if stage.ID == "mesh" {
			mesh, found = stage, true
			continue
		}
		stages = append(stages, stage)
	}
	var spec map[string]any
	if !found || mesh.PluginID != meshPluginID || json.Unmarshal(mesh.Spec, &spec) != nil || spec == nil {
		return nil, mesh, nil, errors.New("the saved workflow has no Cilium mesh stage")
	}
	if _, ok := spec["members"].([]any); !ok {
		return nil, mesh, nil, errors.New("the saved Cilium mesh has no members")
	}
	return stages, mesh, spec, nil
}
