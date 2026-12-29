package api

import (
	"context"

	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"net/http"
	"slices"
	"sort"
	"strings"

	"time"

	"kubephos.dev/kubephos/internal/catalog"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"

	"kubephos.dev/kubephos/internal/plugins"

	"kubephos.dev/kubephos/internal/storage"

	"kubephos.dev/kubephos/internal/workflows"
)

type experimentExecutionInput struct {
	ConfigurationID string     `json:"configurationId"`
	Name            string     `json:"name"`
	Runs            int        `json:"runs"`
	ScheduledFor    *time.Time `json:"scheduledFor"`
	trialScheduleInput
}

type experimentArtifactSource struct {
	ExternalID string
	StageID    string
}

func (s *Server) createExperimentExecution(response http.ResponseWriter, request *http.Request) {
	var input experimentExecutionInput
	if err := decodeJSON(request, &input); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.Runs == 0 {
		input.Runs = 3
	}
	input.ConfigurationID = strings.TrimSpace(input.ConfigurationID)
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len([]rune(input.Name)) > 120 || input.Runs < 1 || input.Runs > 20 {
		writeError(response, http.StatusUnprocessableEntity, "invalid_instance", "Name is required and runs must be between 1 and 20.")
		return
	}
	if input.ScheduledFor != nil {
		value := input.ScheduledFor.UTC()
		if value.Before(time.Now().UTC().Add(-time.Minute)) {
			writeError(response, http.StatusUnprocessableEntity, "invalid_schedule", "Scheduled time cannot be in the past.")
			return
		}
		input.ScheduledFor = &value
	}
	configuration, err := s.store.GetExperimentConfiguration(request.Context(), input.ConfigurationID)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusNotFound, "not_found", "Experiment configuration not found.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read the experiment configuration.")
		return
	}
	user := requestUser(request)
	if !ownsResource(user, configuration.OwnerUserID) {
		writeError(response, http.StatusNotFound, "not_found", "Experiment configuration not found.")
		return
	}
	if !s.validateClusterAssignment(response, request, user, configuration.ClusterResourceID) {
		return
	}
	if configuration.Kind == "suite" {
		var definition experimentConfigurationDefinitionInput
		if err := json.Unmarshal(configuration.Definition, &definition); err != nil {
			writeError(response, http.StatusConflict, "invalid_snapshot", "The suite configuration is invalid.")
			return
		}
		s.executeExperimentSuite(response, request, experimentSuiteInput{Name: input.Name, Description: configuration.Description, Variants: definition.Variants, Runs: definition.Runs, ScheduledFor: input.ScheduledFor, RestSecondsBetweenTrials: definition.RestSecondsBetweenTrials, FirstTrialPilot: definition.FirstTrialPilot, ManualStartScope: definition.ManualStartScope, trialScheduleInput: input.trialScheduleInput}, configuration)
		return
	}
	created, failure := s.queueExperiment(request.Context(), user, configuration, input)
	if failure != nil {
		failure.write(response)
		return
	}
	writeJSON(response, http.StatusCreated, created)
}

// queueExperiment checks a single configuration again and queues its runs.
func (s *Server) queueExperiment(ctx context.Context, user domain.User, configuration domain.ExperimentConfiguration, input experimentExecutionInput) (domain.Experiment, *managedOperationFailure) {
	var definition experimentConfigurationDefinitionInput
	if err := json.Unmarshal(configuration.Definition, &definition); err != nil {
		return domain.Experiment{}, &managedOperationFailure{status: http.StatusConflict, code: "invalid_snapshot", message: "The saved experiment configuration is invalid."}
	}
	schedule, err := input.trialScheduleInput.resolve(definition.RestSecondsBetweenTrials, definition.FirstTrialPilot, definition.ManualStartScope)
	if err != nil {
		return domain.Experiment{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_trial_schedule", message: err.Error()}
	}
	revalidated, failure := s.validatedExperimentConfiguration(ctx, experimentConfigurationInput{
		WorkspaceID: configuration.WorkspaceID, ClusterResourceID: configuration.ClusterResourceID,
		Name: configuration.Name, Description: configuration.Description, ApplicationRef: configuration.ApplicationRef, Definition: definition,
	})
	if failure != nil {
		return domain.Experiment{}, failure
	}
	configuration, failure = s.persistRevalidatedExperimentConfiguration(ctx, configuration, revalidated)
	if failure != nil {
		return domain.Experiment{}, failure
	}
	if err := json.Unmarshal(configuration.Definition, &definition); err != nil {
		return domain.Experiment{}, &managedOperationFailure{status: http.StatusConflict, code: "invalid_snapshot", message: "The refreshed experiment configuration is invalid."}
	}
	pipelineDefinition, failure := s.experimentInstancePipeline(ctx, configuration, definition)
	if failure != nil {
		return domain.Experiment{}, failure
	}
	validated, failure := s.validatedManagedPipeline(ctx, configuration.WorkspaceID, pipelineDefinition)
	if failure != nil {
		return domain.Experiment{}, failure
	}
	instanceID := id.New("exp")
	pipeline, err := s.store.CreatePipeline(ctx, domain.Pipeline{
		ID: id.New("pipe"), WorkspaceID: configuration.WorkspaceID, Name: input.Name + " · " + instanceID,
		Description: "Immutable execution pipeline for " + configuration.Name,
		Definition:  validated.Definition, Resolution: validated.Resolution, Validation: validated.Validation, Hash: validated.Hash,
	})
	if err != nil {
		return domain.Experiment{}, &managedOperationFailure{status: http.StatusInternalServerError, code: "database_error", message: "Could not save the validated execution pipeline."}
	}
	variantID := id.New("variant")
	manualStartScope := effectiveManualStartScope(schedule.ManualStartScope, definition.ManualStartScope)
	if definition.TwoPhaseStart {
		schedule.ManualStartScope = manualStartScope
	}
	experiment := domain.Experiment{
		ID: instanceID, WorkspaceID: configuration.WorkspaceID, ConfigurationID: configuration.ID,
		OwnerUserID:              user.ID,
		ConfigurationSnapshot:    executionConfigurationSnapshot(configuration, nil, input.Runs, schedule),
		Kind:                     "instance",
		RestSecondsBetweenTrials: schedule.RestSeconds, FirstTrialPilot: schedule.Pilot,
		Name: input.Name, Description: configuration.Description, Status: domain.OperationQueued,
		ResultType: validated.Resolution.Result.Type, ResultVersion: validated.Resolution.Result.Version, ScheduledFor: input.ScheduledFor,
		Variants: []domain.ExperimentVariant{{ID: variantID, ExperimentID: instanceID, Position: 1, Name: configuration.Name, PipelineID: pipeline.ID, PipelineHash: pipeline.Hash, ConfigurationID: configuration.ID, Configuration: configuration.Definition}},
	}
	runs := map[string]domain.PipelineRun{}
	isolationMode := experimentIsolationMode(definition)
	for slotIndex, slot := range schedule.slots(input.Runs) {
		trialID := id.New("trial")
		run := domain.PipelineRun{
			ID: id.New("run"), PipelineID: pipeline.ID, WorkspaceID: configuration.WorkspaceID, ClusterResourceID: configuration.ClusterResourceID,
			OwnerUserID: user.ID, IsolationMode: isolationMode,
			Name: fmt.Sprintf("%s · %s", input.Name, slot.runLabel("Run")), Status: domain.OperationQueued, PipelineHash: pipeline.Hash,
			ResultType: experiment.ResultType, ResultVersion: experiment.ResultVersion, ScheduledFor: input.ScheduledFor,
		}
		configureInitializationRun(&run, definition, manualStartScope, slotIndex)
		for stagePosition, stage := range validated.Definition.Stages {
			run.Stages = append(run.Stages, domain.PipelineRunStage{ID: id.New("runstage"), RunID: run.ID, Position: stagePosition + 1, StageID: stage.ID, PluginID: stage.PluginID, Title: stage.Title, Status: domain.StepPending, CleanupStatus: domain.StepPending})
		}
		experiment.Variants[0].Trials = append(experiment.Variants[0].Trials, domain.ExperimentTrial{ID: trialID, VariantID: variantID, Position: slot.Position, Pilot: slot.Pilot, Status: domain.OperationQueued, PipelineRunID: run.ID})
		runs[trialID] = run
	}
	created, err := s.store.CreatePipelineExperiment(ctx, experiment, runs)
	if err != nil {
		slog.Error("queue experiment", "error", err)
		return domain.Experiment{}, &managedOperationFailure{status: http.StatusInternalServerError, code: "database_error", message: "Could not queue the experiment."}
	}
	return created, nil
}

type experimentSuiteInput struct {
	Name             string                        `json:"name"`
	Description      string                        `json:"description"`
	ConfigurationIDs []string                      `json:"configurationIds"`
	Variants         []experimentSuiteVariantInput `json:"variants"`
	Runs             int                           `json:"runs"`
	ScheduledFor     *time.Time                    `json:"scheduledFor"`
	// Saved suite settings; explicit trialScheduleInput values override them.
	RestSecondsBetweenTrials int    `json:"-"`
	FirstTrialPilot          bool   `json:"-"`
	ManualStartScope         string `json:"-"`
	trialScheduleInput
}

type experimentSuiteVariantInput struct {
	ConfigurationID string `json:"configurationId"`
	Alias           string `json:"alias"`
	Color           string `json:"color"`
}

type validatedSuiteVariant struct {
	Configuration domain.ExperimentConfiguration
	Definition    experimentConfigurationDefinitionInput
	Pipeline      workflows.Result
	Alias         string
	Color         string
}

var suitePlotColors = []string{"#1f77b4", "#d55e00", "#009e73", "#cc79a7", "#e69f00", "#56b4e9", "#000000", "#7f7f7f"}

func (s *Server) createExperimentSuite(response http.ResponseWriter, request *http.Request) {
	var input experimentSuiteInput
	if err := decodeJSON(request, &input); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	schedule, err := input.trialScheduleInput.resolve(0, false, "")
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "invalid_trial_schedule", err.Error())
		return
	}
	suiteDefinition := func() experimentConfigurationDefinitionInput {
		return experimentConfigurationDefinitionInput{Kind: "suite", Variants: input.Variants, Runs: input.Runs, RestSecondsBetweenTrials: schedule.RestSeconds, FirstTrialPilot: schedule.Pilot, ManualStartScope: schedule.ManualStartScope}
	}
	configuration, failure := s.validatedComparativeConfiguration(request.Context(), experimentConfigurationInput{Name: input.Name, Description: input.Description, Kind: "suite", Definition: suiteDefinition()})
	if len(input.Variants) == 0 && len(input.ConfigurationIDs) > 0 {
		for _, member := range input.ConfigurationIDs {
			input.Variants = append(input.Variants, experimentSuiteVariantInput{ConfigurationID: member})
		}
		configuration, failure = s.validatedComparativeConfiguration(request.Context(), experimentConfigurationInput{Name: input.Name, Description: input.Description, Kind: "suite", Definition: suiteDefinition()})
	}
	if failure != nil {
		failure.write(response)
		return
	}
	configuration.OwnerUserID = requestUser(request).ID
	configuration, err = s.store.CreateExperimentConfiguration(request.Context(), configuration)
	if err != nil {
		writeError(response, http.StatusConflict, "configuration_conflict", "Could not save the suite configuration. Use a unique configuration name.")
		return
	}
	var savedDefinition experimentConfigurationDefinitionInput
	if err := json.Unmarshal(configuration.Definition, &savedDefinition); err != nil {
		writeError(response, http.StatusConflict, "invalid_snapshot", "The suite configuration is invalid.")
		return
	}
	input.Variants, input.Runs = savedDefinition.Variants, savedDefinition.Runs
	input.RestSecondsBetweenTrials, input.FirstTrialPilot = savedDefinition.RestSecondsBetweenTrials, savedDefinition.FirstTrialPilot
	input.ManualStartScope = savedDefinition.ManualStartScope
	input.trialScheduleInput = trialScheduleInput{}
	s.executeExperimentSuite(response, request, input, configuration)
}

func (s *Server) executeExperimentSuite(response http.ResponseWriter, request *http.Request, input experimentSuiteInput, suiteConfiguration domain.ExperimentConfiguration) {
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	if len(input.Variants) == 0 {
		for index, configurationID := range input.ConfigurationIDs {
			input.Variants = append(input.Variants, experimentSuiteVariantInput{ConfigurationID: configurationID, Color: suitePlotColors[index%len(suitePlotColors)]})
		}
	}
	if input.Name == "" || len([]rune(input.Name)) > 120 || len([]rune(input.Description)) > 1000 || input.Runs < 1 || input.Runs > 20 || len(input.Variants) < 2 || len(input.Variants) > 8 {
		writeError(response, http.StatusUnprocessableEntity, "invalid_suite", "A suite requires a name, two to eight configurations and one to twenty runs per configuration.")
		return
	}
	schedule, err := input.trialScheduleInput.resolve(input.RestSecondsBetweenTrials, input.FirstTrialPilot, input.ManualStartScope)
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "invalid_trial_schedule", err.Error())
		return
	}
	if input.ScheduledFor != nil {
		value := input.ScheduledFor.UTC()
		if value.Before(time.Now().UTC().Add(-time.Minute)) {
			writeError(response, http.StatusUnprocessableEntity, "invalid_schedule", "Scheduled time cannot be in the past.")
			return
		}
		input.ScheduledFor = &value
	}
	seen := map[string]bool{}
	seenAliases := map[string]bool{}
	seenColors := map[string]bool{}
	variants := make([]validatedSuiteVariant, 0, len(input.Variants))
	user := requestUser(request)
	for position, requested := range input.Variants {
		configurationID := strings.TrimSpace(requested.ConfigurationID)
		if configurationID == "" || seen[configurationID] {
			writeError(response, http.StatusUnprocessableEntity, "invalid_suite", "Suite configurations must be unique.")
			return
		}
		seen[configurationID] = true
		configuration, err := s.store.GetExperimentConfiguration(request.Context(), configurationID)
		if errors.Is(err, storage.ErrNotFound) {
			writeError(response, http.StatusUnprocessableEntity, "invalid_configuration", "A selected experiment configuration is unavailable.")
			return
		}
		if err != nil {
			writeError(response, http.StatusInternalServerError, "database_error", "Could not read suite configurations.")
			return
		}
		if !ownsResource(user, configuration.OwnerUserID) {
			writeError(response, http.StatusUnprocessableEntity, "invalid_configuration", "A selected experiment configuration is unavailable.")
			return
		}
		if !s.validateClusterAssignment(response, request, user, configuration.ClusterResourceID) {
			return
		}
		if configuration.Kind == "suite" {
			writeError(response, http.StatusUnprocessableEntity, "nested_suite", "Suites may contain only single configurations.")
			return
		}
		alias := strings.TrimSpace(requested.Alias)
		if alias == "" {
			alias = configuration.Name
		}
		color := strings.ToLower(strings.TrimSpace(requested.Color))
		if color == "" {
			color = suitePlotColors[position%len(suitePlotColors)]
		}
		aliasKey := strings.ToLower(alias)
		if len([]rune(alias)) > 80 || seenAliases[aliasKey] || !plotColorPattern.MatchString(color) || seenColors[color] {
			writeError(response, http.StatusUnprocessableEntity, "invalid_suite_presentation", "Every strategy requires a unique alias and a unique six-digit plot color.")
			return
		}
		seenAliases[aliasKey] = true
		seenColors[color] = true
		var definition experimentConfigurationDefinitionInput
		if err := json.Unmarshal(configuration.Definition, &definition); err != nil {
			writeError(response, http.StatusConflict, "invalid_snapshot", "A saved experiment configuration is invalid.")
			return
		}
		revalidated, failure := s.validatedExperimentConfiguration(request.Context(), experimentConfigurationInput{
			WorkspaceID: configuration.WorkspaceID, ClusterResourceID: configuration.ClusterResourceID,
			Name: configuration.Name, Description: configuration.Description, ApplicationRef: configuration.ApplicationRef, Definition: definition,
		})
		if failure != nil {
			failure.write(response)
			return
		}
		configuration, failure = s.persistRevalidatedExperimentConfiguration(request.Context(), configuration, revalidated)
		if failure != nil {
			failure.write(response)
			return
		}
		if err := json.Unmarshal(configuration.Definition, &definition); err != nil {
			writeError(response, http.StatusConflict, "invalid_snapshot", "The refreshed experiment configuration is invalid.")
			return
		}
		if len(variants) > 0 {
			first := variants[0].Configuration
			if configuration.WorkspaceID != first.WorkspaceID || configuration.ClusterResourceID != first.ClusterResourceID || configuration.ApplicationRef != first.ApplicationRef {
				writeError(response, http.StatusUnprocessableEntity, "incompatible_suite", "Suite configurations must use the same environment, cluster and application.")
				return
			}
		}
		pipelineDefinition, failure := s.experimentInstancePipeline(request.Context(), configuration, definition)
		if failure != nil {
			failure.write(response)
			return
		}
		validated, failure := s.validatedManagedPipeline(request.Context(), configuration.WorkspaceID, pipelineDefinition)
		if failure != nil {
			failure.write(response)
			return
		}
		if len(variants) > 0 && (validated.Resolution.Result.Type != variants[0].Pipeline.Resolution.Result.Type || validated.Resolution.Result.Version != variants[0].Pipeline.Resolution.Result.Version) {
			writeError(response, http.StatusUnprocessableEntity, "incompatible_results", "Every suite configuration must produce the same result contract.")
			return
		}
		variants = append(variants, validatedSuiteVariant{Configuration: configuration, Definition: definition, Pipeline: validated, Alias: alias, Color: color})
	}
	suiteID := id.New("exp")
	experiment := domain.Experiment{
		ID: suiteID, ConfigurationID: suiteConfiguration.ID, ConfigurationSnapshot: executionConfigurationSnapshot(suiteConfiguration, variants, input.Runs, schedule), RestSecondsBetweenTrials: schedule.RestSeconds, FirstTrialPilot: schedule.Pilot, WorkspaceID: variants[0].Configuration.WorkspaceID, Kind: "suite", Name: input.Name, Description: input.Description,
		OwnerUserID: user.ID,
		Status:      domain.OperationQueued, ResultType: variants[0].Pipeline.Resolution.Result.Type, ResultVersion: variants[0].Pipeline.Resolution.Result.Version, ScheduledFor: input.ScheduledFor,
	}
	runs := map[string]domain.PipelineRun{}
	for variantPosition, item := range variants {
		pipeline, err := s.store.CreatePipeline(request.Context(), domain.Pipeline{
			ID: id.New("pipe"), WorkspaceID: experiment.WorkspaceID, Name: fmt.Sprintf("%s · Variant %d · %s", input.Name, variantPosition+1, suiteID),
			Description: "Immutable suite pipeline for " + item.Configuration.Name,
			Definition:  item.Pipeline.Definition, Resolution: item.Pipeline.Resolution, Validation: item.Pipeline.Validation, Hash: item.Pipeline.Hash,
		})
		if err != nil {
			writeError(response, http.StatusInternalServerError, "database_error", "Could not save a validated suite pipeline.")
			return
		}
		variantID := id.New("variant")
		variant := domain.ExperimentVariant{ID: variantID, ExperimentID: suiteID, Position: variantPosition + 1, Name: item.Configuration.Name, Alias: item.Alias, Color: item.Color, PipelineID: pipeline.ID, PipelineHash: pipeline.Hash, ConfigurationID: item.Configuration.ID, Configuration: item.Configuration.Definition}
		manualStartScope := effectiveManualStartScope(schedule.ManualStartScope, item.Definition.ManualStartScope)
		for slotIndex, slot := range schedule.slots(input.Runs) {
			trialID := id.New("trial")
			run := domain.PipelineRun{
				ID: id.New("run"), PipelineID: pipeline.ID, WorkspaceID: experiment.WorkspaceID, ClusterResourceID: item.Configuration.ClusterResourceID,
				OwnerUserID: user.ID, IsolationMode: experimentIsolationMode(item.Definition),
				Name: fmt.Sprintf("%s · %s · %s", input.Name, item.Configuration.Name, slot.runLabel("Run")), Status: domain.OperationQueued,
				PipelineHash: pipeline.Hash, ResultType: experiment.ResultType, ResultVersion: experiment.ResultVersion, ScheduledFor: input.ScheduledFor,
			}
			configureInitializationRun(&run, item.Definition, manualStartScope, slotIndex)
			for stagePosition, stage := range item.Pipeline.Definition.Stages {
				run.Stages = append(run.Stages, domain.PipelineRunStage{ID: id.New("runstage"), RunID: run.ID, Position: stagePosition + 1, StageID: stage.ID, PluginID: stage.PluginID, Title: stage.Title, Status: domain.StepPending, CleanupStatus: domain.StepPending})
			}
			variant.Trials = append(variant.Trials, domain.ExperimentTrial{ID: trialID, VariantID: variantID, Position: slot.Position, Pilot: slot.Pilot, Status: domain.OperationQueued, PipelineRunID: run.ID})
			runs[trialID] = run
		}
		experiment.Variants = append(experiment.Variants, variant)
	}
	created, err := s.store.CreatePipelineExperiment(request.Context(), experiment, runs)
	if err != nil {
		slog.Error("queue experiment suite", "error", err)
		writeError(response, http.StatusInternalServerError, "database_error", "Could not queue the validated experiment suite.")
		return
	}
	writeJSON(response, http.StatusCreated, created)
}

func (s *Server) experimentInstancePipeline(ctx context.Context, configuration domain.ExperimentConfiguration, definition experimentConfigurationDefinitionInput) (domain.PipelineDefinition, *managedOperationFailure) {
	if definition.Namespace != "" {
		reserved, err := s.store.ApplicationNamespaceReserved(ctx, configuration.ClusterResourceID, definition.Namespace)
		if err != nil {
			return domain.PipelineDefinition{}, &managedOperationFailure{status: 500, code: "database_error", message: "Could not check the application namespace."}
		}
		if reserved {
			return domain.PipelineDefinition{}, &managedOperationFailure{status: 409, code: "namespace_in_use", message: "This namespace is reserved by an application deployment. Choose another namespace."}
		}
	}
	cluster, err := s.store.GetManagedResource(ctx, configuration.ClusterResourceID)
	if err != nil || cluster.Status != "ready" || cluster.PipelineRunID == "" {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "cluster_not_ready", message: "The configured cluster is not ready."}
	}
	if _, multi := multiClusterSpec(cluster.Spec); multi {
		return s.multiClusterExperimentPipeline(ctx, configuration, definition, cluster)
	}
	clusterConnection, err := s.store.GetPipelineRunArtifact(ctx, cluster.PipelineRunID, "cluster-connection")
	if err != nil || clusterConnection.Type != "ClusterConnection" || clusterConnection.Version != "v1alpha1" {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "cluster_invalid", message: "The cluster connection is unavailable."}
	}
	observability, err := s.store.GetPipelineRunArtifact(ctx, cluster.PipelineRunID, "observability-capability")
	if err != nil || observability.Type != "ObservabilityCapability" || observability.Version != "v1alpha1" {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "observability_invalid", message: "Managed observability is unavailable on the cluster."}
	}
	return s.experimentPipelineForCluster(ctx, configuration, definition, cluster, clusterConnection, observability, domain.Artifact{})
}
func (s *Server) experimentPipelineForCluster(ctx context.Context, configuration domain.ExperimentConfiguration, definition experimentConfigurationDefinitionInput, cluster domain.ManagedResource, clusterConnection, observability, platform domain.Artifact) (domain.PipelineDefinition, *managedOperationFailure) {
	// The cluster's components may have changed since the configuration was saved.
	if failure := s.validateClusterComponents(cluster, definition); failure != nil {
		return domain.PipelineDefinition{}, failure
	}
	if definition.DestinationMode == "external" {
		return s.externalDestinationPipeline(configuration, definition, clusterConnection, observability)
	}
	inspectPlugin, err := s.applicationMaterializer(ctx, configuration.ApplicationRef)
	if err != nil {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "capability_unavailable", message: err.Error()}
	}
	deployPlugin, err := s.pluginForCapability("", "applications.kubernetes.deploy")
	if err != nil {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "capability_unavailable", message: err.Error()}
	}
	bindingPlugin, err := s.pluginForCapability("", "targets.bind")
	if err != nil {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "capability_unavailable", message: err.Error()}
	}
	applicationValues := definition.ApplicationValues
	if len(applicationValues) == 0 {
		applicationValues = json.RawMessage(`{}`)
	}
	inspectSpec := map[string]any{"applicationRef": configuration.ApplicationRef}
	var values any
	if err := json.Unmarshal(applicationValues, &values); err != nil {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "invalid_snapshot", message: "Application values are invalid."}
	}
	inspectSpec["values"] = values
	definitionResult := domain.PipelineDefinition{CleanupAfterRun: true}
	definitionResult.Stages = append(definitionResult.Stages, domain.PipelineStage{ID: "application", PluginID: inspectPlugin.Manifest().ID, Title: "Prepare application package", Spec: marshalRaw(inspectSpec)})
	sources := map[string]experimentArtifactSource{
		artifactContractKey("ClusterConnection", "v1alpha1"):       {ExternalID: clusterConnection.ID},
		artifactContractKey("ObservabilityCapability", "v1alpha1"): {ExternalID: observability.ID},
	}
	controlNamespace := false
	managedPlatformLoaded := false
	for _, component := range definition.Components {
		plugin, err := s.registry.Get(component.PluginID)
		if err != nil {
			return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "plugin_changed", message: err.Error()}
		}
		manifest := plugin.Manifest()
		if manifest.HasCapability("scheduler.kubernetes.install") || manifest.HasCapability("descheduler.kubernetes.install") {
			controlNamespace = true
		}
		if !managedPlatformLoaded && manifestNeedsArtifact(manifest, "ManagedPlatformCapability", "v1alpha1") {
			managedPlatform := platform
			var err error
			if managedPlatform.ID == "" {
				managedPlatform, err = s.store.GetPipelineRunArtifact(ctx, cluster.PipelineRunID, "managed-platform-capability")
			}
			if err != nil || managedPlatform.Type != "ManagedPlatformCapability" || managedPlatform.Version != "v1alpha1" {
				return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "platform_invalid", message: "Managed Istio and Chaos Mesh are unavailable on the cluster."}
			}
			sources[artifactContractKey("ManagedPlatformCapability", "v1alpha1")] = experimentArtifactSource{ExternalID: managedPlatform.ID}
			managedPlatformLoaded = true
		}
	}
	registerExperimentOutputs(sources, "application", inspectPlugin.Manifest())
	prepareSpec := map[string]any{"mode": "prepare"}
	if definition.Namespace != "" {
		prepareSpec["applicationNamespace"] = definition.Namespace
	}
	if controlNamespace {
		prepareSpec["controlNamespace"] = true
	}
	if definition.PodDisruptionBudgetMinAvailable > 0 {
		prepareSpec["podDisruptionBudgetMinAvailable"] = definition.PodDisruptionBudgetMinAvailable
	}
	prepareBindings, failure := experimentArtifactBindings(prepareSpec, deployPlugin.Manifest(), sources, configuration.ApplicationRef)
	if failure != nil {
		return domain.PipelineDefinition{}, failure
	}
	definitionResult.Stages = append(definitionResult.Stages, domain.PipelineStage{ID: "prepare", PluginID: deployPlugin.Manifest().ID, Title: "Prepare isolated application namespace", Spec: marshalRaw(prepareSpec), Bindings: prepareBindings})
	registerExperimentOutputs(sources, "prepare", deployPlugin.Manifest())
	// Autoscalers kept in a repository are built first: a failed build stops the run
	// before the application is deployed.
	builds := map[int]experimentBuild{}
	for index, component := range definition.Components {
		if component.StrategyID == "" {
			continue
		}
		stage, failure := s.strategyBuildStage(ctx, component.StrategyID, cluster, clusterConnection.ID, index)
		if failure != nil {
			return domain.PipelineDefinition{}, failure
		}
		if stage == nil {
			continue
		}
		plugin, err := s.registry.Get(stage.PluginID)
		if err != nil {
			return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "plugin_changed", message: err.Error()}
		}
		definitionResult.Stages = append(definitionResult.Stages, *stage)
		builds[index] = experimentBuild{stageID: stage.ID, manifest: plugin.Manifest()}
	}
	appendComponent := func(index int) *managedOperationFailure {
		component := definition.Components[index]
		plugin, err := s.registry.Get(component.PluginID)
		if err != nil {
			return &managedOperationFailure{status: http.StatusConflict, code: "plugin_changed", message: err.Error()}
		}
		manifest := plugin.Manifest()
		if manifestNeedsArtifact(manifest, "TargetBinding", "v1alpha1") {
			if manifest.Targeting == nil || manifest.Targeting.RequiredTrait == "" {
				return &managedOperationFailure{status: http.StatusConflict, code: "invalid_plugin", message: "Plugin " + manifest.ID + " does not declare the required workload trait."}
			}
			bindingID := fmt.Sprintf("targets-%d", index+1)
			bindingSpec := map[string]any{"requiredTrait": manifest.Targeting.RequiredTrait, "includeComponentIds": component.Targets.Include, "excludeComponentIds": component.Targets.Exclude}
			bindings, failure := experimentArtifactBindings(bindingSpec, bindingPlugin.Manifest(), sources, configuration.ApplicationRef)
			if failure != nil {
				return failure
			}
			definitionResult.Stages = append(definitionResult.Stages, domain.PipelineStage{ID: bindingID, PluginID: bindingPlugin.Manifest().ID, Title: "Select targets for " + component.ID, Spec: marshalRaw(bindingSpec), Bindings: bindings})
			registerExperimentOutputs(sources, bindingID, bindingPlugin.Manifest())
		}
		if build, ok := builds[index]; ok {
			registerExperimentOutputs(sources, build.stageID, build.manifest)
		}
		var componentSpec map[string]any
		if err := json.Unmarshal(component.Configuration, &componentSpec); err != nil || componentSpec == nil {
			return &managedOperationFailure{status: http.StatusConflict, code: "invalid_snapshot", message: "Component configuration " + component.ID + " is invalid."}
		}
		if component.Capability == "load.session.control" && hasNetworkTimeline(definition) {
			componentSpec["networkTimeline"] = true
		}
		bindings, failure := experimentArtifactBindings(componentSpec, manifest, sources, configuration.ApplicationRef)
		if failure != nil {
			return failure
		}
		stageID := fmt.Sprintf("capability-%d", index+1)
		definitionResult.Stages = append(definitionResult.Stages, domain.PipelineStage{ID: stageID, PluginID: component.PluginID, Title: component.Capability, Spec: marshalRaw(componentSpec), Bindings: bindings})
		registerExperimentOutputs(sources, stageID, manifest)
		if len(manifest.ArtifactOutputs) == 1 {
			definitionResult.Result = domain.PipelineOutput{Stage: stageID, Type: manifest.ArtifactOutputs[0].Type, Version: manifest.ArtifactOutputs[0].Version}
		}
		return nil
	}
	manifests := make([]plugins.Manifest, 0, len(definition.Components))
	schedulerName := ""
	var schedulerInclude, schedulerExclude []string
	for _, component := range definition.Components {
		plugin, err := s.registry.Get(component.PluginID)
		if err != nil {
			return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "plugin_changed", message: err.Error()}
		}
		manifest := plugin.Manifest()
		manifests = append(manifests, manifest)
		if manifest.HasCapability("scheduler.kubernetes.install") {
			schedulerName = "kubephos-" + domain.RuntimeExecutionIDToken
			schedulerInclude = component.Targets.Include
			schedulerExclude = component.Targets.Exclude
		}
	}
	beforeDeploy, afterDeploy := orderAroundDeployment(manifests)
	for _, index := range beforeDeploy {
		if failure := appendComponent(index); failure != nil {
			return domain.PipelineDefinition{}, failure
		}
	}
	if definition.IstioDataPlane == "ambient" {
		stage, failure := s.istioAmbientStage(sources, configuration.ApplicationRef)
		if failure != nil {
			return domain.PipelineDefinition{}, failure
		}
		definitionResult.Stages = append(definitionResult.Stages, stage)
	}
	deploySpec := map[string]any{"mode": "deploy"}
	if definition.IstioDataPlane == "ambient" {
		deploySpec["istioDataPlane"] = "ambient"
		if len(definition.IstioWaypoint) > 0 {
			deploySpec["istioWaypoint"] = definition.IstioWaypoint
		}
	}
	if len(definition.IstioProxyResources) > 0 {
		deploySpec["istioProxyResources"] = definition.IstioProxyResources
	}
	if definition.ApplicationPlacement != nil {
		deploySpec["applicationPlacement"] = definition.ApplicationPlacement
	}
	if definition.Namespace != "" {
		deploySpec["applicationNamespace"] = definition.Namespace
	}
	if injection := defaultIstioInjection(cluster, definition); injection != nil {
		deploySpec["istioInjection"] = *injection
	}
	if len(definition.IstioInjectionOverrides) > 0 {
		deploySpec["istioInjectionOverrides"] = definition.IstioInjectionOverrides
	}
	if controlNamespace {
		deploySpec["controlNamespace"] = true
	}
	if definition.PodDisruptionBudgetMinAvailable > 0 {
		deploySpec["podDisruptionBudgetMinAvailable"] = definition.PodDisruptionBudgetMinAvailable
	}
	if schedulerName != "" {
		deploySpec["schedulerName"] = schedulerName
		deploySpec["schedulerInclude"] = schedulerInclude
		deploySpec["schedulerExclude"] = schedulerExclude
	}
	deployBindings, failure := experimentArtifactBindings(deploySpec, deployPlugin.Manifest(), sources, configuration.ApplicationRef)
	if failure != nil {
		return domain.PipelineDefinition{}, failure
	}
	definitionResult.Stages = append(definitionResult.Stages, domain.PipelineStage{ID: "deploy", PluginID: deployPlugin.Manifest().ID, Title: "Deploy isolated application", Spec: marshalRaw(deploySpec), Bindings: deployBindings})
	registerExperimentOutputs(sources, "deploy", deployPlugin.Manifest())
	for _, index := range afterDeploy {
		if failure := appendComponent(index); failure != nil {
			return domain.PipelineDefinition{}, failure
		}
	}
	if definitionResult.Result.Stage == "" {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "missing_result", message: "Add a result-producing capability such as the metrics collector."}
	}
	if len(definitionResult.Stages) > 32 {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "too_many_stages", message: "The configuration expands to more than 32 validated stages."}
	}
	return definitionResult, nil
}

// experimentBuild is the stage that builds the image of a component, and its plugin.
type experimentBuild struct {
	stageID  string
	manifest plugins.Manifest
}

// orderAroundDeployment splits the components of an experiment, by index, into those the
// application is deployed on, such as its scheduler, and those that need it ready.
// Autoscalers and deschedulers start before the traffic, but only on a ready application:
// earlier they would react to its bootstrap, such as the loading of its data.
func orderAroundDeployment(manifests []plugins.Manifest) (before, after []int) {
	var autoscalers, deschedulers, measurements []int
	for index, manifest := range manifests {
		switch {
		case manifest.HasCapability("autoscaler.kubernetes.install"):
			autoscalers = append(autoscalers, index)
		case manifest.HasCapability("descheduler.kubernetes.install"):
			deschedulers = append(deschedulers, index)
		case manifest.HasCapability("load.session.control"), manifest.HasCapability("metrics.timeseries.collect"):
			measurements = append(measurements, index)
		default:
			before = append(before, index)
		}
	}
	return before, slices.Concat(autoscalers, deschedulers, measurements)
}

func (s *Server) externalDestinationPipeline(configuration domain.ExperimentConfiguration, definition experimentConfigurationDefinitionInput, clusterConnection, observability domain.Artifact) (domain.PipelineDefinition, *managedOperationFailure) {
	preparePlugin, err := s.pluginForCapability("", "loads.external.prepare")
	if err != nil {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "capability_unavailable", message: err.Error()}
	}
	sources := map[string]experimentArtifactSource{
		artifactContractKey("ClusterConnection", "v1alpha1"):       {ExternalID: clusterConnection.ID},
		artifactContractKey("ObservabilityCapability", "v1alpha1"): {ExternalID: observability.ID},
	}
	parameters := definition.ExternalDestination.Parameters
	if parameters == nil {
		parameters = map[string]string{}
	}
	targetSpec := map[string]any{
		"targetUrl": definition.ExternalDestination.TargetURL, "runtimeImage": definition.ExternalDestination.RuntimeImage,
		"script": definition.ExternalDestination.Script, "parameters": parameters,
	}
	if len(definition.ExternalDestination.Endpoints) > 0 {
		targetSpec["endpoints"] = definition.ExternalDestination.Endpoints
	}
	bindings, failure := experimentArtifactBindings(targetSpec, preparePlugin.Manifest(), sources, configuration.ApplicationRef)
	if failure != nil {
		return domain.PipelineDefinition{}, failure
	}
	result := domain.PipelineDefinition{CleanupAfterRun: true, Stages: []domain.PipelineStage{{ID: "external-destination", PluginID: preparePlugin.Manifest().ID, Title: "Prepare external destination", Spec: marshalRaw(targetSpec), Bindings: bindings}}}
	registerExperimentOutputs(sources, "external-destination", preparePlugin.Manifest())
	ordered := make([]int, 0, len(definition.Components))
	for _, capability := range []string{"load.session.control", "metrics.timeseries.collect"} {
		for index, component := range definition.Components {
			if component.Capability == capability {
				ordered = append(ordered, index)
			}
		}
	}
	for _, index := range ordered {
		component := definition.Components[index]
		plugin, err := s.registry.Get(component.PluginID)
		if err != nil {
			return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "plugin_changed", message: err.Error()}
		}
		var spec map[string]any
		if json.Unmarshal(component.Configuration, &spec) != nil || spec == nil {
			return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusConflict, code: "invalid_snapshot", message: "External load component configuration is invalid."}
		}
		bindings, failure := experimentArtifactBindings(spec, plugin.Manifest(), sources, configuration.ApplicationRef)
		if failure != nil {
			return domain.PipelineDefinition{}, failure
		}
		stageID := fmt.Sprintf("capability-%d", index+1)
		result.Stages = append(result.Stages, domain.PipelineStage{ID: stageID, PluginID: component.PluginID, Title: component.Capability, Spec: marshalRaw(spec), Bindings: bindings})
		registerExperimentOutputs(sources, stageID, plugin.Manifest())
		if component.Capability == "metrics.timeseries.collect" {
			result.Result = domain.PipelineOutput{Stage: stageID, Type: "TimeSeriesDataset", Version: "v1alpha1"}
		}
	}
	if len(ordered) != 2 || result.Result.Stage == "" {
		return domain.PipelineDefinition{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_external_components", message: "External destination pipeline requires load and metrics components."}
	}
	return result, nil
}

func (s *Server) applicationMaterializer(ctx context.Context, applicationRef string) (plugins.Plugin, error) {
	applicationID, err := catalog.ParseReference(applicationRef)
	if err != nil {
		return nil, err
	}
	raw, err := s.store.GetCatalogApplicationDescriptor(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	var descriptor catalog.Descriptor
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return nil, errors.New("catalog application descriptor is invalid")
	}
	if descriptor.Spec.Materializer == "" {
		return s.pluginForCapability("", "applications.inspect")
	}
	plugin, err := s.registry.Get(descriptor.Spec.Materializer)
	if err != nil {
		return nil, err
	}
	if !plugin.Manifest().HasCapability("applications.materialize") {
		return nil, fmt.Errorf("plugin %s cannot materialize applications", descriptor.Spec.Materializer)
	}
	return plugin, nil
}

func experimentArtifactBindings(spec map[string]any, manifest plugins.Manifest, sources map[string]experimentArtifactSource, applicationRef string) ([]domain.PipelineBinding, *managedOperationFailure) {
	var schemaDefinition struct {
		Properties map[string]struct {
			Format  string `json:"format"`
			Type    string `json:"x-kubephos-artifact-type"`
			Version string `json:"x-kubephos-artifact-version"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(manifest.Schema, &schemaDefinition); err != nil {
		return nil, &managedOperationFailure{status: http.StatusConflict, code: "invalid_plugin", message: "Plugin " + manifest.ID + " has an invalid schema."}
	}
	// Sorted names keep bindings, their placeholder tokens and the pipeline hash
	// identical every time the same configuration is executed.
	names := make([]string, 0, len(schemaDefinition.Properties))
	for name := range schemaDefinition.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	bindings := []domain.PipelineBinding{}
	for _, name := range names {
		property := schemaDefinition.Properties[name]
		switch property.Format {
		case "kubephos-application-ref":
			spec[name] = applicationRef
		case "kubephos-artifact-ref":
			source, ok := sources[artifactContractKey(property.Type, property.Version)]
			if !ok && !slices.Contains(schemaDefinition.Required, name) {
				// An optional input, such as an image built from a repository, is bound
				// only when an earlier stage produces it.
				continue
			}
			if !ok {
				return nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "missing_input", message: "Plugin " + manifest.ID + " requires unavailable " + property.Type + "/" + property.Version + "."}
			}
			if source.ExternalID != "" {
				spec[name] = source.ExternalID
			} else {
				spec[name] = ""
				bindings = append(bindings, domain.PipelineBinding{Path: "/" + name, FromStage: source.StageID})
			}
		}
	}
	return bindings, nil
}

func registerExperimentOutputs(sources map[string]experimentArtifactSource, stageID string, manifest plugins.Manifest) {
	for _, output := range manifest.ArtifactOutputs {
		sources[artifactContractKey(output.Type, output.Version)] = experimentArtifactSource{StageID: stageID}
	}
}

func manifestNeedsArtifact(manifest plugins.Manifest, artifactType, version string) bool {
	for _, input := range manifest.ArtifactInputs {
		if input.Type == artifactType && input.Version == version {
			return true
		}
	}
	return false
}

func artifactContractKey(artifactType, version string) string {
	return artifactType + "\x00" + version
}

func marshalRaw(value any) json.RawMessage {
	raw, _ := json.Marshal(value)
	return raw
}

// istioAmbientStage enables the cluster-wide ambient layer, which must be running
// before the application namespace joins it.
func (s *Server) istioAmbientStage(sources map[string]experimentArtifactSource, applicationRef string) (domain.PipelineStage, *managedOperationFailure) {
	plugin, err := s.pluginForCapability("", "istio.ambient.install")
	if err != nil {
		return domain.PipelineStage{}, &managedOperationFailure{status: http.StatusConflict, code: "capability_unavailable", message: err.Error()}
	}
	spec := map[string]any{}
	bindings, failure := experimentArtifactBindings(spec, plugin.Manifest(), sources, applicationRef)
	if failure != nil {
		return domain.PipelineStage{}, failure
	}
	return domain.PipelineStage{ID: "istio-ambient", PluginID: plugin.Manifest().ID, Title: "Enable Istio ambient mode", Spec: marshalRaw(spec), Bindings: bindings}, nil
}
