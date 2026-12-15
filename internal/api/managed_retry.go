package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/storage"
	"kubephos.dev/kubephos/internal/workflows"
)

// recreationWorkflow first removes, in reverse creation order, what the source run created,
// then provisions the resource again: how a failed or a ready resource is created anew.
// label names the resource in the messages: "cluster", "AI server".
// recreationWorkflow removes what targets created, the first one first, then provisions
// provisionDefinition.
func (s *Server) recreationWorkflow(ctx context.Context, workspaceID string, targets []clusterCleanupTarget, provisionDefinition domain.PipelineDefinition, label string) (domain.PipelineDefinition, domain.PipelineResolution, domain.ValidationReport, *managedOperationFailure) {
	definition := domain.PipelineDefinition{}
	resolution := domain.PipelineResolution{}
	validation := domain.ValidationReport{Valid: true, CheckedAt: time.Now().UTC()}
	refuse := func(status int, code, message string) (domain.PipelineDefinition, domain.PipelineResolution, domain.ValidationReport, *managedOperationFailure) {
		return definition, resolution, validation, &managedOperationFailure{status: status, code: code, message: message}
	}
	var kept []clusterCleanupTarget
	var sources []domain.Operation
	for _, target := range targets {
		source, err := s.store.GetOperation(ctx, target.OperationID)
		if err != nil {
			return refuse(http.StatusConflict, "recreation_unavailable", "A "+label+" lifecycle stage is unavailable.")
		}
		if _, err := cleanupPlan(source); errors.Is(err, workflows.ErrNoCleanupSteps) {
			continue
		}
		kept = append(kept, target)
		sources = append(sources, source)
	}
	redundant := redundantCleanups(sources, s.lineage(ctx))
	if len(redundant) > 0 {
		validation.Issues = append(validation.Issues, skippedCleanupIssue)
	}
	for index, target := range kept {
		source := sources[index]
		if redundant[source.ID] {
			continue
		}
		cleanup, failure := s.validatedManagedCleanup(ctx, source)
		if failure != nil {
			return definition, resolution, validation, failure
		}
		definition.Stages = append(definition.Stages, domain.PipelineStage{ID: target.StageID, PluginID: cleanup.PluginID, Title: target.Title, Spec: cleanup.Spec})
		resolution.Stages = append(resolution.Stages, domain.ResolvedPipelineStage{ID: target.StageID, PluginID: cleanup.PluginID, PluginVersion: cleanup.PluginVersion, PluginDigest: cleanup.PluginDigest, Spec: cleanup.Spec, Plan: cleanup.Plan})
		validation.Issues = append(validation.Issues, cleanup.Validation.Issues...)
	}
	provision, err := workflows.ValidateDeferred(ctx, s.registry, provisionDefinition)
	if err != nil || !provision.Validation.Valid {
		message := "The saved " + label + " configuration is no longer valid."
		if err != nil {
			message = err.Error()
		}
		return refuse(http.StatusUnprocessableEntity, "recreation_invalid", message)
	}
	for _, stage := range provision.Resolution.Stages {
		plugin, err := s.registry.Get(stage.PluginID)
		if err != nil || validatePlanEffects(plugin.Manifest(), stage.Plan) != nil {
			return refuse(http.StatusUnprocessableEntity, "recreation_invalid", "A provisioning plugin no longer satisfies its saved contract.")
		}
		if err := s.validateExternalArtifactInputs(ctx, workspaceID, withoutPipelineBindings(stage.Plan)); err != nil {
			return refuse(http.StatusUnprocessableEntity, "recreation_invalid", err.Error())
		}
	}
	offset := len(definition.Stages)
	for index := range provision.Resolution.Stages {
		shiftPipelineTokens(&provision.Resolution.Stages[index], index+1, offset+index+1)
	}
	definition.Stages = append(definition.Stages, provision.Definition.Stages...)
	definition.Result = provision.Definition.Result
	resolution.Stages = append(resolution.Stages, provision.Resolution.Stages...)
	resolution.Result = provision.Resolution.Result
	validation.Issues = append(validation.Issues, provision.Validation.Issues...)
	validation.Issues = append(validation.Issues, domain.ValidationIssue{Level: "info", Message: "Provisioning health checks will run after the current " + label + " has been removed."})
	return definition, resolution, validation, nil
}

var serviceLabels = map[string]string{"vm": "VM", "harbor": "Harbor server", "nfs": "NFS server", "ai-server": "AI server"}

// retryInfrastructureService creates a VM, Harbor, NFS or AI server whose setup failed
// anew, with the same settings: it removes what the failed attempt left behind, then
// provisions the service again.
func (s *Server) retryInfrastructureService(w http.ResponseWriter, r *http.Request) {
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || !infrastructureServiceKind(resource.Kind) {
		writeError(w, http.StatusNotFound, "not_found", "Infrastructure service not found.")
		return
	}
	label := serviceLabels[resource.Kind]
	runID, pipelineID := resource.PipelineRunID, resource.PipelineID
	switch resource.Status {
	case "failed":
	case "recreation-failed":
		runID, pipelineID = resource.RecreationPipelineRunID, resource.RecreationPipelineID
	default:
		writeError(w, http.StatusConflict, "retry_unavailable", "Only a "+label+" whose setup failed can be retried.")
		return
	}
	var spec infrastructureServiceInput
	if json.Unmarshal(resource.Spec, &spec) != nil {
		writeError(w, http.StatusConflict, "configuration_invalid", "The saved "+label+" configuration is invalid.")
		return
	}
	if _, failure := s.managedDependency(r.Context(), spec.TemplateID, "machine-template", resource.WorkspaceID, resource.ConnectionID); failure != nil {
		failure.write(w)
		return
	}
	sourceRun, err := s.store.GetPipelineRun(r.Context(), runID)
	if err != nil || sourceRun.Status != domain.OperationFailed && sourceRun.Status != domain.OperationCanceled || len(sourceRun.Stages) == 0 {
		writeError(w, http.StatusConflict, "retry_unavailable", "The failed "+label+" lifecycle is unavailable.")
		return
	}
	sourcePipeline, err := s.store.GetPipeline(r.Context(), pipelineID)
	if err != nil {
		writeError(w, http.StatusConflict, "retry_unavailable", "The saved "+label+" workflow is unavailable.")
		return
	}
	targets, err := clusterRecreationCleanupTargets(sourceRun, sourcePipeline.Definition)
	if err != nil {
		writeError(w, http.StatusConflict, "recreation_unavailable", err.Error())
		return
	}
	definition, resolution, validation, failure := s.recreationWorkflow(r.Context(), resource.WorkspaceID, targets, serviceProvisioningStages(sourcePipeline.Definition), strings.ToLower(label))
	if failure != nil {
		failure.write(w)
		return
	}
	hash, err := workflows.Fingerprint(definition, resolution)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "planning_failed", "Could not fingerprint the retry workflow.")
		return
	}
	pipeline := domain.Pipeline{ID: id.New("pipe"), WorkspaceID: resource.WorkspaceID, Name: "retry-managed-" + resource.ID + "-" + id.New("change"), Definition: definition, Resolution: resolution, Validation: validation, Hash: hash}
	if err := s.store.CreateManagedServiceRetry(r.Context(), resource.ID, runID, resource.Spec, pipeline, pipelineRunForManagedPipeline(pipeline, "Retry "+resource.Name)); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			writeError(w, http.StatusConflict, "service_busy", "The "+label+" is already changing.")
		} else {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not queue the retry.")
		}
		return
	}
	updated, err := s.store.GetManagedResource(r.Context(), resource.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the retried "+label+".")
		return
	}
	writeJSON(w, http.StatusAccepted, updated)
}

// serviceProvisioningStages are the stages that provision a service, without the cleanup
// stages a retry put before them.
func serviceProvisioningStages(source domain.PipelineDefinition) domain.PipelineDefinition {
	definition := domain.PipelineDefinition{Result: source.Result}
	for _, stage := range source.Stages {
		if strings.HasPrefix(stage.ID, "cleanup-") {
			continue
		}
		dependencies := []string{}
		for _, dependency := range stage.DependsOn {
			if !strings.HasPrefix(dependency, "cleanup-") {
				dependencies = append(dependencies, dependency)
			}
		}
		stage.DependsOn = dependencies
		definition.Stages = append(definition.Stages, stage)
	}
	return definition
}
