package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/storage"
	"kubephos.dev/kubephos/internal/workflows"
)

const (
	meshPluginID               = "io.kubephos.cluster.cilium.mesh"
	memberAdditionPipelineName = "add-member-"
	memberDiscardPipelineName  = "discard-member-"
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
	provision, err := memberRemovalDefinition(failedPipeline.Definition, added)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", err.Error())
		return
	}
	definition := domain.PipelineDefinition{}
	resolution := domain.PipelineResolution{}
	for position := len(failedRun.Stages) - 1; position >= 0; position-- {
		stage := failedRun.Stages[position]
		if stage.OperationID == "" || !strings.HasPrefix(stage.StageID, prefix) {
			continue
		}
		source, err := s.store.GetOperation(r.Context(), stage.OperationID)
		if err != nil {
			writeError(w, http.StatusConflict, "cleanup_unavailable", "A stage of the added cluster is unavailable.")
			return
		}
		if _, err := cleanupPlan(source); err != nil {
			continue
		}
		cleanup, failure := s.validatedManagedCleanup(r.Context(), source)
		if failure != nil {
			failure.write(w)
			return
		}
		stageID := "cleanup-" + stage.StageID
		definition.Stages = append(definition.Stages, domain.PipelineStage{ID: stageID, PluginID: cleanup.PluginID, Title: "Remove " + strings.ToLower(stage.Title), Spec: cleanup.Spec})
		resolution.Stages = append(resolution.Stages, domain.ResolvedPipelineStage{ID: stageID, PluginID: cleanup.PluginID, PluginVersion: cleanup.PluginVersion, PluginDigest: cleanup.PluginDigest, Spec: cleanup.Spec, Plan: cleanup.Plan})
	}
	pipeline, reused, failure := s.membershipPipeline(r, resource, failedRun, provision, memberDiscardPipelineName)
	if failure != nil {
		failure.write(w)
		return
	}
	// Cleanup first, then the reused members and the mesh, one stage at a time.
	offset := len(definition.Stages)
	for index := range pipeline.Resolution.Stages {
		shiftPipelineTokens(&pipeline.Resolution.Stages[index], index+1, offset+index+1)
	}
	definition.Stages = append(definition.Stages, pipeline.Definition.Stages...)
	definition.Result = pipeline.Definition.Result
	resolution.Stages = append(resolution.Stages, pipeline.Resolution.Stages...)
	resolution.Result = pipeline.Resolution.Result
	pipeline.Definition, pipeline.Resolution = definition, resolution
	pipeline.Validation.CheckedAt = time.Now().UTC()
	pipeline.Validation.Issues = append(pipeline.Validation.Issues, domain.ValidationIssue{Level: "info", Message: "The added cluster is removed before the mesh is connected again."})
	if pipeline.Hash, err = workflows.Fingerprint(pipeline.Definition, pipeline.Resolution); err != nil {
		writeError(w, http.StatusInternalServerError, "planning_failed", "Could not fingerprint the discarded addition.")
		return
	}
	previous := saved
	previous.Members = slices.Clone(saved.Members[:added-1])
	previousSpec, _ := json.Marshal(previous)
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name+": discard "+saved.Members[added-1].Name)
	s.queueMembershipChange(w, r, resource, resource.RecreationPipelineRunID, previousSpec, pipeline, lifecycle, reused, nil)
}

// retryMembershipDiscard runs a failed discard again. Completed stages, the
// removed cluster's cleanups included, are reused; the rest runs again.
func (s *Server) retryMembershipDiscard(w http.ResponseWriter, r *http.Request, resource domain.ManagedResource, failedRun domain.PipelineRun, failedPipeline domain.Pipeline) {
	reused := []string{}
	for _, stage := range failedRun.Stages {
		if stage.StageID != "mesh" && stage.Status == domain.StepSucceeded && stage.OperationID != "" {
			reused = append(reused, stage.StageID)
		}
	}
	pipeline := failedPipeline
	pipeline.ID = id.New("pipe")
	pipeline.Name = memberDiscardPipelineName + resource.ID + "-" + id.New("change")
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name+": retry discard")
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
		writeError(w, http.StatusConflict, "multi_cluster_required", "Clusters can be added only to a multi cluster environment.")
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
	validated, err := workflows.ValidateDeferred(r.Context(), s.registry, definition)
	if err != nil {
		return domain.Pipeline{}, nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_pipeline", message: err.Error()}
	}
	if !validated.Validation.Valid {
		return domain.Pipeline{}, nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, payload: map[string]any{"code": "validation_failed", "validation": validated.Validation}}
	}
	reusedStages := slices.DeleteFunc(slices.Clone(run.Stages), func(stage domain.PipelineRunStage) bool {
		return stage.StageID == "mesh" || stage.Status != domain.StepSucceeded || !slices.ContainsFunc(validated.Definition.Stages, func(item domain.PipelineStage) bool { return item.ID == stage.StageID })
	})
	if _, err := s.completedStageOutputs(r.Context(), resource.WorkspaceID, reusedStages); err != nil || len(reusedStages) == 0 {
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
	if errors.Is(err, storage.ErrConflict) {
		writeError(w, http.StatusConflict, "cluster_in_use", "Changing the clusters requires no queued or running experiments or other lifecycle operations.")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue the cluster change.")
		return
	}
	updated, err := s.store.GetManagedResource(r.Context(), resource.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the cluster change.")
		return
	}
	writeJSON(w, http.StatusAccepted, updated)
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

// memberRemovalDefinition returns the workflow without its last member: the
// other member stages and the mesh stage restricted to them.
func memberRemovalDefinition(source domain.PipelineDefinition, members int) (domain.PipelineDefinition, error) {
	stages, mesh, meshSpec, err := splitMeshStage(source)
	if err != nil {
		return domain.PipelineDefinition{}, err
	}
	saved, _ := meshSpec["members"].([]any)
	if len(saved) != members || members < 3 {
		return domain.PipelineDefinition{}, errors.New("the saved mesh does not match the environment's clusters")
	}
	prefix := fmt.Sprintf("c%d-", members)
	stages = slices.DeleteFunc(stages, func(stage domain.PipelineStage) bool { return strings.HasPrefix(stage.ID, prefix) })
	meshSpec["members"] = saved[:members-1]
	mesh.Spec = marshalRaw(meshSpec)
	removed := fmt.Sprintf("/members/%d/", members-1)
	mesh.Bindings = slices.DeleteFunc(slices.Clone(mesh.Bindings), func(binding domain.PipelineBinding) bool { return strings.HasPrefix(binding.Path, removed) })
	mesh.DependsOn = slices.DeleteFunc(slices.Clone(mesh.DependsOn), func(dependency string) bool { return strings.HasPrefix(dependency, prefix) })
	return domain.PipelineDefinition{Stages: append(stages, mesh), Result: source.Result, MaxParallelStages: source.MaxParallelStages}, nil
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
