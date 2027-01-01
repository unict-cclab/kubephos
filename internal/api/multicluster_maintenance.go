package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
	"kubephos.dev/kubephos/internal/storage"
	"kubephos.dev/kubephos/internal/workflows"
)

// stageCleanup is the validated removal of what one completed or failed stage created.
type stageCleanup struct {
	stage     domain.PipelineRunStage
	operation domain.Operation
}

// stageCleanups validates the removal of what stages created, in the given order. With
// skipRedundant it leaves out the cleanups that would only reach machines these stages
// destroy anyway.
func (s *Server) stageCleanups(ctx context.Context, stages []domain.PipelineRunStage, skipRedundant bool) ([]stageCleanup, *managedOperationFailure) {
	sources, kept := []domain.Operation{}, []domain.PipelineRunStage{}
	for _, stage := range stages {
		if stage.OperationID == "" || isPruneStage(stage.StageID) {
			continue
		}
		source, err := s.store.GetOperation(ctx, stage.OperationID)
		if err != nil {
			return nil, &managedOperationFailure{status: http.StatusConflict, code: "cleanup_unavailable", message: "A stage of the removed cluster is unavailable."}
		}
		if _, err := cleanupPlan(source); err != nil {
			continue
		}
		sources, kept = append(sources, source), append(kept, stage)
	}
	redundant := map[string]bool{}
	if skipRedundant {
		redundant = redundantCleanups(sources, s.lineage(ctx))
	}
	cleanups := []stageCleanup{}
	for index, source := range sources {
		if redundant[source.ID] {
			continue
		}
		cleanup, failure := s.validatedManagedCleanup(ctx, source)
		if failure != nil {
			return nil, failure
		}
		cleanups = append(cleanups, stageCleanup{stage: kept[index], operation: cleanup})
	}
	return cleanups, nil
}

// withCleanupsFirst puts cleanups before the stages of a validated workflow and runs
// everything one stage at a time.
func withCleanupsFirst(pipeline domain.Pipeline, cleanups []stageCleanup, message string) (domain.Pipeline, error) {
	definition := domain.PipelineDefinition{Result: pipeline.Definition.Result}
	resolution := domain.PipelineResolution{Result: pipeline.Resolution.Result}
	for _, cleanup := range cleanups {
		operation, stageID := cleanup.operation, "cleanup-"+cleanup.stage.StageID
		definition.Stages = append(definition.Stages, domain.PipelineStage{ID: stageID, PluginID: operation.PluginID, Title: "Remove " + strings.ToLower(cleanup.stage.Title), Spec: operation.Spec})
		resolution.Stages = append(resolution.Stages, domain.ResolvedPipelineStage{ID: stageID, PluginID: operation.PluginID, PluginVersion: operation.PluginVersion, PluginDigest: operation.PluginDigest, Spec: operation.Spec, Plan: operation.Plan})
	}
	for index := range pipeline.Resolution.Stages {
		shiftPipelineTokens(&pipeline.Resolution.Stages[index], index+1, len(cleanups)+index+1)
	}
	definition.Stages = append(definition.Stages, pipeline.Definition.Stages...)
	resolution.Stages = append(resolution.Stages, pipeline.Resolution.Stages...)
	pipeline.Definition, pipeline.Resolution = definition, resolution
	pipeline.Validation.CheckedAt = time.Now().UTC()
	pipeline.Validation.Issues = append(pipeline.Validation.Issues, domain.ValidationIssue{Level: "info", Message: message})
	hash, err := workflows.Fingerprint(definition, resolution)
	pipeline.Hash = hash
	return pipeline, err
}

// reconfigureMultiCluster changes the VMs of some clusters of a ready environment: their
// Proxmox server, disk storage, capacity and application nodes. One cluster changes at a
// time. Its services and the other clusters are reused as they are, then the mesh is
// connected and verified again.
func (s *Server) reconfigureMultiCluster(w http.ResponseWriter, r *http.Request, resource domain.ManagedResource, saved managedKubernetesClusterInput, changes []memberTopologyChange, autoscaling []storage.PoolAutoscaler) {
	if len(changes) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid_maintenance", "Select at least one cluster of the environment to change.")
		return
	}
	source, err := s.store.GetPipeline(r.Context(), resource.PipelineID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "Cluster workflow is unavailable.")
		return
	}
	run, err := s.store.GetPipelineRun(r.Context(), resource.PipelineRunID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The cluster lifecycle is unavailable.")
		return
	}
	definition := clusterProvisioningStages(source.Definition)
	desired := saved
	desired.Members = slices.Clone(saved.Members)
	names, again := []string{}, map[string]bool{}
	for _, change := range changes {
		index := slices.IndexFunc(saved.Members, func(member managedKubernetesClusterInput) bool { return member.Name == change.Name })
		if index < 0 || slices.Contains(names, change.Name) {
			writeError(w, http.StatusUnprocessableEntity, "invalid_maintenance", "Select each cluster of the environment at most once.")
			return
		}
		prefix := fmt.Sprintf("c%d-", index+1)
		verified, failure := s.verifiedTopology(r.Context(), resource, prefix+"machines")
		if failure != nil {
			failure.write(w)
			return
		}
		member, machines, err := maintenanceMachines(saved.Members[index], change.clusterTopologyChange, verified.machines, stageMachineNode(definition, prefix+"machines"))
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid_maintenance", change.Name+": "+err.Error())
			return
		}
		removes := slices.ContainsFunc(verified.machines, func(old maintenanceMachine) bool {
			return !slices.ContainsFunc(machines, func(m maintenanceMachine) bool { return m.VMID == old.VMID })
		})
		if definition, err = withTopologyMaintenance(definition, prefix, verified, saved.Members[index], member, machines, removes); err != nil {
			writeError(w, http.StatusConflict, "workflow_unavailable", change.Name+": "+err.Error())
			return
		}
		desired.Members[index] = member
		names = append(names, change.Name)
		again[prefix+"machines"], again[prefix+"kubernetes"] = true, true
	}
	definition.MaxParallelStages = 1
	pipeline, reused, failure := s.membershipPipeline(r, resource, run, definition, memberMaintenancePipelineName)
	if failure != nil {
		failure.write(w)
		return
	}
	reused = slices.DeleteFunc(reused, func(stage string) bool { return again[stage] })
	// Check the changed VMs live, before anything is queued: servers, storages, permissions
	// and ownership.
	pipeline.Validation = domain.ValidationReport{Valid: true, CheckedAt: time.Now().UTC()}
	for _, stage := range pipeline.Definition.Stages {
		if !again[stage.ID] || !strings.HasSuffix(stage.ID, "-machines") {
			continue
		}
		stage.DependsOn = nil
		checked, failure := s.validatedManagedPipeline(r.Context(), resource.WorkspaceID, domain.PipelineDefinition{Stages: []domain.PipelineStage{stage}, Result: domain.PipelineOutput{Stage: stage.ID, Output: "machine-set"}})
		if failure != nil {
			failure.write(w)
			return
		}
		pipeline.Validation.Issues = append(pipeline.Validation.Issues, checked.Validation.Issues...)
	}
	if pipeline.Hash, err = workflows.Fingerprint(pipeline.Definition, pipeline.Resolution); err != nil {
		writeError(w, http.StatusInternalServerError, "planning_failed", "Could not fingerprint the cluster maintenance.")
		return
	}
	desiredSpec, _ := json.Marshal(desired)
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name+": change "+strings.Join(names, ", "))
	err = s.store.CreateManagedClusterMemberChangeWithAutoscaling(r.Context(), resource.ID, resource.PipelineRunID, desiredSpec, pipeline, lifecycle, reused, autoscaling, requestUser(r).ID)
	var invalid *nodeautoscaling.InvalidSettings
	if errors.As(err, &invalid) {
		writeError(w, 422, "invalid_settings", invalid.Message)
		return
	}
	s.writeMembershipChange(w, r, resource, err)
}

// removeMultiClusterMember removes one cluster from a ready environment. The mesh is
// disconnected everywhere, the cluster's VMs are deleted, and the mesh is connected again
// among the other clusters, whose machines and services stay as they are.
func (s *Server) removeMultiClusterMember(w http.ResponseWriter, r *http.Request) {
	resource, saved, ok := s.readyMultiCluster(w, r)
	if !ok {
		return
	}
	name := r.PathValue("member")
	index := slices.IndexFunc(saved.Members, func(member managedKubernetesClusterInput) bool { return member.Name == name })
	if index < 0 {
		writeError(w, http.StatusNotFound, "not_found", "The environment has no such cluster.")
		return
	}
	if len(saved.Members) < 3 {
		writeError(w, http.StatusUnprocessableEntity, "too_few_clusters", "An environment keeps at least two clusters. Delete the whole environment instead.")
		return
	}
	source, err := s.store.GetPipeline(r.Context(), resource.PipelineID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The cluster workflow is unavailable.")
		return
	}
	run, err := s.store.GetPipelineRun(r.Context(), resource.PipelineRunID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The cluster lifecycle is unavailable.")
		return
	}
	definition, err := memberRemovalDefinition(source.Definition, len(saved.Members), index)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", err.Error())
		return
	}
	removed, remaining, previousID := stagesWithoutMember(run, index)
	cleanups, failure := s.stageCleanups(r.Context(), removed, true)
	if failure != nil {
		failure.write(w)
		return
	}
	if len(cleanups) == 0 || cleanups[0].stage.StageID != "mesh" {
		writeError(w, http.StatusConflict, "cleanup_unavailable", "The completed mesh of the environment is unavailable.")
		return
	}
	pipeline, reused, failure := s.membershipPipeline(r, resource, remaining, definition, memberRemovalPipelineName)
	if failure != nil {
		failure.write(w)
		return
	}
	if pipeline, err = withCleanupsFirst(pipeline, cleanups, name+" is removed, then the mesh is connected again without it."); err != nil {
		writeError(w, http.StatusInternalServerError, "planning_failed", "Could not fingerprint the cluster removal.")
		return
	}
	completed := map[string]string{}
	for _, stage := range reused {
		completed[stage] = previousID[stage]
	}
	desired := saved
	desired.Members = slices.Delete(slices.Clone(saved.Members), index, index+1)
	desired.Latency = saved.Latency.withoutCluster(name)
	desiredSpec, _ := json.Marshal(desired)
	dependsOn := []string{saved.TemplateID, saved.HarborID, saved.NFSID}
	for _, member := range desired.Members {
		dependsOn = append(dependsOn, member.TemplateID, member.HarborID, member.NFSID)
	}
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name+": remove "+name)
	err = s.store.CreateManagedClusterMemberRemoval(r.Context(), resource.ID, resource.PipelineRunID, desiredSpec, pipeline, lifecycle, completed, dependsOn)
	s.writeMembershipChange(w, r, resource, err)
}

// stagesWithoutMember splits a completed run at the cluster at index: the stages to remove,
// the mesh first and then the cluster's from the last one, and the run of the other clusters
// with their new stage IDs, each mapped to the ID it had.
func stagesWithoutMember(run domain.PipelineRun, index int) ([]domain.PipelineRunStage, domain.PipelineRun, map[string]string) {
	mesh, removed, kept := []domain.PipelineRunStage{}, []domain.PipelineRunStage{}, []domain.PipelineRunStage{}
	previousID := map[string]string{}
	for _, stage := range slices.Backward(run.Stages) {
		if stage.StageID == "mesh" {
			mesh = append(mesh, stage)
			continue
		}
		id, gone := stageAfterRemoval(stage.StageID, index)
		if gone {
			removed = append(removed, stage)
			continue
		}
		previousID[id] = stage.StageID
		stage.StageID = id
		kept = append(kept, stage)
	}
	slices.Reverse(kept)
	run.Stages = kept
	return append(mesh, removed...), run, previousID
}

// writeMembershipChange answers a request that queued a change of the environment.
func (s *Server) writeMembershipChange(w http.ResponseWriter, r *http.Request, resource domain.ManagedResource, err error) {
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
