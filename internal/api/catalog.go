package api

import (
	"context"

	"encoding/json"
	"errors"
	"fmt"

	"log/slog"

	"net/http"

	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/catalog"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/placement"
	"kubephos.dev/kubephos/internal/plugins"
	applicationdeployer "kubephos.dev/kubephos/plugins/application-deployer/runtime"

	"kubephos.dev/kubephos/internal/schema"

	"kubephos.dev/kubephos/internal/storage"
	"kubephos.dev/kubephos/internal/strategysource"
)

func (s *Server) listCatalogApplications(response http.ResponseWriter, request *http.Request) {
	items, err := s.store.ListCatalogApplications(request.Context())
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not list catalog applications.")
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

type applicationPreview struct {
	PlacementDefaults      []placement.WorkloadDefaults     `json:"placementDefaults,omitempty"`
	PlacementDefaultsError string                           `json:"placementDefaultsError,omitempty"`
	ApplicationRef         string                           `json:"applicationRef"`
	Renderer               string                           `json:"renderer"`
	Digest                 string                           `json:"digest"`
	Content                string                           `json:"content"`
	LoadScenarioDigest     string                           `json:"loadScenarioDigest,omitempty"`
	LoadScenarios          []applicationLoadScenarioPreview `json:"loadScenarios"`
	WorkloadTargets        []applicationWorkloadPreview     `json:"workloadTargets"`
}

type applicationWorkloadPreview struct {
	ID           string            `json:"id"`
	APIVersion   string            `json:"apiVersion"`
	Kind         string            `json:"kind"`
	Name         string            `json:"name"`
	Selector     map[string]string `json:"selector"`
	Traits       []string          `json:"traits"`
	Index        *int              `json:"index,omitempty"`
	Dependencies []string          `json:"dependencies,omitempty"`
}

type applicationLoadScenarioPreview struct {
	ID             string `json:"id"`
	Engine         string `json:"engine"`
	TargetEndpoint string `json:"targetEndpoint"`
	RuntimeImage   string `json:"runtimeImage"`
	Script         string `json:"script"`
	ScriptDigest   string `json:"scriptDigest"`
}

type applicationPreviewFlight struct {
	done    chan struct{}
	preview applicationPreview
	failure *managedOperationFailure
}

func validateApplicationPreview(preview applicationPreview, applicationRef string) error {
	if preview.ApplicationRef != applicationRef || strings.TrimSpace(preview.Content) == "" || !strings.HasPrefix(preview.Digest, "sha256:") {
		return errors.New("the materializer returned no verified deployment manifest")
	}
	if len(preview.LoadScenarios) != 0 && !strings.HasPrefix(preview.LoadScenarioDigest, "sha256:") {
		return errors.New("the materializer returned unverified load scenarios")
	}
	for _, scenario := range preview.LoadScenarios {
		if strings.TrimSpace(scenario.ID) == "" || strings.TrimSpace(scenario.Engine) == "" || strings.TrimSpace(scenario.TargetEndpoint) == "" || strings.TrimSpace(scenario.RuntimeImage) == "" || strings.TrimSpace(scenario.Script) == "" || !strings.HasPrefix(scenario.ScriptDigest, "sha256:") {
			return errors.New("the materializer returned an invalid load scenario")
		}
	}
	for _, workload := range preview.WorkloadTargets {
		if strings.TrimSpace(workload.ID) == "" || strings.TrimSpace(workload.APIVersion) == "" || strings.TrimSpace(workload.Kind) == "" || strings.TrimSpace(workload.Name) == "" {
			return errors.New("the materializer returned an invalid workload target")
		}
	}
	return nil
}

func decodeApplicationPreview(result []byte, applicationRef string) (applicationPreview, error) {
	var materialized struct {
		ManifestSet struct {
			Metadata struct {
				Digest string `json:"digest"`
			} `json:"metadata"`
			Spec struct {
				Renderer string `json:"renderer"`
				Content  string `json:"content"`
			} `json:"spec"`
		} `json:"manifestSet"`
		LoadScenarioSet struct {
			Metadata struct {
				Digest string `json:"digest"`
			} `json:"metadata"`
			Spec struct {
				Scenarios []applicationLoadScenarioPreview `json:"scenarios"`
			} `json:"spec"`
		} `json:"loadScenarioSet"`
		WorkloadTargets []applicationWorkloadPreview `json:"workloadTargets"`
	}
	if err := json.Unmarshal(result, &materialized); err != nil {
		return applicationPreview{}, errors.New("the materializer returned no verified deployment manifest")
	}
	preview := applicationPreview{
		ApplicationRef: applicationRef, Renderer: materialized.ManifestSet.Spec.Renderer, Digest: materialized.ManifestSet.Metadata.Digest,
		Content: materialized.ManifestSet.Spec.Content, LoadScenarioDigest: materialized.LoadScenarioSet.Metadata.Digest, LoadScenarios: materialized.LoadScenarioSet.Spec.Scenarios, WorkloadTargets: materialized.WorkloadTargets,
	}
	return preview, validateApplicationPreview(preview, applicationRef)
}

func (s *Server) getCatalogApplicationManifest(response http.ResponseWriter, request *http.Request) {
	application, err := s.store.GetCatalogApplication(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusNotFound, "not_found", "Catalog application not found.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read the catalog application.")
		return
	}
	refresh := request.URL.Query().Get("refresh") == "true"
	preview, cached, failure := s.catalogApplicationPreview(request.Context(), application, refresh)
	if failure != nil {
		failure.write(response)
		return
	}
	if cached {
		response.Header().Set("X-KubePhos-Preview-Cache", "hit")
	} else {
		response.Header().Set("X-KubePhos-Preview-Cache", "materialized")
	}
	if refresh {
		response.Header().Set("Cache-Control", "private, no-store")
	} else {
		response.Header().Set("Cache-Control", "private, max-age=300")
	}
	writeApplicationPreview(response, preview)
}

func (s *Server) resolveCatalogApplication(response http.ResponseWriter, request *http.Request) {
	application, err := s.store.GetCatalogApplication(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusNotFound, "not_found", "Catalog application not found.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not read the catalog application.")
		return
	}
	var values map[string]any
	if err := decodeJSON(request, &values); err != nil || values == nil {
		writeError(response, http.StatusBadRequest, "invalid_request", "Application values must be a JSON object.")
		return
	}
	preview, failure := s.buildApplicationPreviewWithValues(request.Context(), application, values)
	if failure != nil {
		failure.write(response)
		return
	}
	writeApplicationPreview(response, preview)
}

func (s *Server) catalogApplicationPreview(ctx context.Context, application domain.CatalogApplication, refresh bool) (applicationPreview, bool, *managedOperationFailure) {
	if !refresh {
		raw, err := s.store.GetCatalogApplicationPreview(ctx, application.ID, application.Digest)
		if err == nil {
			var preview applicationPreview
			if json.Unmarshal(raw, &preview) == nil && validateApplicationPreview(preview, application.Reference) == nil {
				return preview, true, nil
			}
			slog.Warn("discard invalid application preview", "application", application.Reference)
		} else if !errors.Is(err, storage.ErrNotFound) {
			return applicationPreview{}, false, &managedOperationFailure{status: http.StatusInternalServerError, code: "database_error", message: "Could not read the application preview."}
		}
	}
	preview, failure := s.materializeApplicationPreview(ctx, application)
	return preview, false, failure
}

func (s *Server) materializeApplicationPreview(ctx context.Context, application domain.CatalogApplication) (applicationPreview, *managedOperationFailure) {
	key := application.Reference + ":" + application.Digest
	s.previewMu.Lock()
	if s.previewFlights == nil {
		s.previewFlights = map[string]*applicationPreviewFlight{}
	}
	if flight := s.previewFlights[key]; flight != nil {
		s.previewMu.Unlock()
		select {
		case <-flight.done:
			return flight.preview, flight.failure
		case <-ctx.Done():
			return applicationPreview{}, &managedOperationFailure{status: http.StatusRequestTimeout, code: "materialization_canceled", message: "Application preview preparation was canceled."}
		}
	}
	flight := &applicationPreviewFlight{done: make(chan struct{})}
	s.previewFlights[key] = flight
	s.previewMu.Unlock()

	preview, failure := s.buildApplicationPreview(ctx, application)
	if failure == nil {
		raw, err := json.Marshal(preview)
		if err != nil {
			failure = &managedOperationFailure{status: http.StatusInternalServerError, code: "materialization_failed", message: "Could not encode the application preview."}
		} else if err := s.store.PutCatalogApplicationPreview(ctx, application.ID, application.Digest, raw); err != nil {
			slog.Warn("store application preview", "application", application.Reference, "error", err)
		}
	}

	s.previewMu.Lock()
	flight.preview = preview
	flight.failure = failure
	close(flight.done)
	delete(s.previewFlights, key)
	s.previewMu.Unlock()
	return preview, failure
}

func (s *Server) buildApplicationPreview(ctx context.Context, application domain.CatalogApplication) (applicationPreview, *managedOperationFailure) {
	return s.buildApplicationPreviewWithValues(ctx, application, nil)
}

func (s *Server) buildApplicationPreviewWithValues(ctx context.Context, application domain.CatalogApplication, overrides map[string]any) (applicationPreview, *managedOperationFailure) {
	var descriptor catalog.Descriptor
	if err := json.Unmarshal(application.Descriptor, &descriptor); err != nil {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusConflict, code: "invalid_application", message: "The catalog application descriptor is invalid."}
	}
	plugin, err := s.applicationMaterializer(ctx, application.Reference)
	if err != nil {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusConflict, code: "materializer_unavailable", message: err.Error()}
	}
	values := map[string]any{}
	for name, value := range descriptor.Spec.Defaults {
		values[name] = value
	}
	for name, value := range overrides {
		values[name] = value
	}
	configuration, err := json.Marshal(map[string]any{"applicationRef": application.Reference, "values": values})
	if err != nil {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusInternalServerError, code: "materialization_failed", message: "Could not prepare application defaults."}
	}
	issues, err := schema.Validate(plugin.Manifest().Schema, configuration)
	if err != nil || len(issues) != 0 {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusConflict, code: "invalid_defaults", message: "Application defaults do not satisfy the materializer schema."}
	}
	validation := plugin.Validate(ctx, configuration)
	if !validation.Valid {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, payload: map[string]any{"code": "validation_failed", "validation": validation}}
	}
	plan, err := plugin.Plan(ctx, configuration)
	if err != nil || len(plan.Steps) != 1 {
		message := "The application materializer produced an invalid plan."
		if err != nil {
			message = err.Error()
		}
		return applicationPreview{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "planning_failed", message: message}
	}
	step := plan.Steps[0]
	if step.Mutating || len(step.Effects) != 0 || len(step.ArtifactInputs) != 0 {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "unsafe_materializer", message: "Application manifest previews must be side-effect free."}
	}
	quiet := func(string, string) error { return nil }
	precheck, err := plugin.Precheck(ctx, step, quiet)
	if err != nil || precheck.Status != domain.HealthHealthy {
		message := precheck.Summary
		if err != nil {
			message = err.Error()
		}
		return applicationPreview{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "precheck_failed", message: message}
	}
	result, err := plugin.Execute(ctx, step, quiet)
	if err != nil {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "materialization_failed", message: err.Error()}
	}
	health, err := plugin.Verify(ctx, step, result, quiet)
	if err != nil || health.Status != domain.HealthHealthy {
		message := health.Summary
		if err != nil {
			message = err.Error()
		}
		return applicationPreview{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "verification_failed", message: message}
	}
	preview, err := decodeApplicationPreview(result, application.Reference)
	if err != nil {
		return applicationPreview{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "materialization_failed", message: err.Error() + "."}
	}
	return preview, nil
}

func (s *Server) warmApplicationPreviews() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	applications, err := s.store.ListCatalogApplications(ctx)
	if err != nil {
		slog.Warn("list applications for preview warmup", "error", err)
		return
	}
	jobs := make(chan domain.CatalogApplication)
	var workers sync.WaitGroup
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for application := range jobs {
				if _, _, failure := s.catalogApplicationPreview(ctx, application, false); failure != nil {
					slog.Warn("warm application preview", "application", application.Reference, "error", failure.message)
				}
			}
		}()
	}
	for _, application := range applications {
		select {
		case jobs <- application:
		case <-ctx.Done():
			close(jobs)
			workers.Wait()
			return
		}
	}
	close(jobs)
	workers.Wait()
}

func (s *Server) warmApplicationPreview(application domain.CatalogApplication) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if _, _, failure := s.catalogApplicationPreview(ctx, application, false); failure != nil {
		slog.Warn("warm application preview", "application", application.Reference, "error", failure.message)
	}
}

func (s *Server) listCatalogStrategies(response http.ResponseWriter, request *http.Request) {
	items, err := s.store.ListCatalogStrategies(request.Context())
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not list strategy images.")
		return
	}
	user := requestUser(request)
	for index := range items {
		describeStrategySource(&items[index], user)
		if items[index].ArtifactID == "" {
			continue
		}
		artifact, err := s.store.GetArtifact(request.Context(), items[index].ArtifactID)
		if err != nil {
			continue
		}
		raw, err := s.readArtifactPayload(request.Context(), artifact)
		if err != nil {
			continue
		}
		var value struct {
			StrategyImage struct {
				Spec struct {
					SourceDigest   string `json:"sourceDigest"`
					MirroredImage  string `json:"mirroredImage"`
					MirroredDigest string `json:"mirroredDigest"`
				} `json:"spec"`
			} `json:"strategyImage"`
		}
		if json.Unmarshal(raw, &value) == nil {
			items[index].SourceDigest = value.StrategyImage.Spec.SourceDigest
			items[index].MirroredImage = value.StrategyImage.Spec.MirroredImage
			items[index].MirroredDigest = value.StrategyImage.Spec.MirroredDigest
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) importCatalogStrategy(response http.ResponseWriter, request *http.Request) {
	var input struct {
		WorkspaceID          string               `json:"workspaceId"`
		Name                 string               `json:"name"`
		Kind                 string               `json:"kind"`
		PluginID             string               `json:"pluginId"`
		SourceImage          string               `json:"sourceImage"`
		Source               *strategySourceInput `json:"source"`
		DefaultConfiguration json.RawMessage      `json:"defaultConfiguration"`
	}
	if err := decodeJSON(request, &input); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var existing domain.CatalogStrategy
	if request.Method == http.MethodPut {
		var err error
		existing, err = s.store.GetCatalogStrategy(request.Context(), request.PathValue("id"))
		if errors.Is(err, storage.ErrNotFound) {
			writeError(response, http.StatusNotFound, "not_found", "Catalog image not found.")
			return
		}
		if err != nil {
			writeError(response, http.StatusInternalServerError, "database_error", "Could not read the strategy image.")
			return
		}
		input.WorkspaceID, input.Kind, input.PluginID = existing.WorkspaceID, existing.Kind, existing.PluginID
		if input.Name == "" {
			input.Name = existing.Name
		}
		if len(input.DefaultConfiguration) == 0 {
			input.DefaultConfiguration = existing.DefaultConfiguration
		}
	}
	input.WorkspaceID = strings.TrimSpace(input.WorkspaceID)
	input.Name = strings.TrimSpace(input.Name)
	input.Kind = strings.TrimSpace(input.Kind)
	input.SourceImage = strings.TrimSpace(input.SourceImage)
	if len(input.DefaultConfiguration) == 0 {
		input.DefaultConfiguration = json.RawMessage(`{}`)
	}
	if !strategyNamePattern.MatchString(input.Name) || !map[string]bool{"scheduler": true, "descheduler": true, "autoscaler": true}[input.Kind] {
		writeError(response, http.StatusUnprocessableEntity, "invalid_strategy", "Name or type is invalid.")
		return
	}
	strategyPlugin, err := s.strategyPlugin(input.Kind, input.PluginID)
	if errors.Is(err, errStrategyPluginAmbiguous) {
		writeError(response, http.StatusUnprocessableEntity, "strategy_plugin_required", "Several plugins can run this strategy type: choose one.")
		return
	}
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "strategy_unsupported", "No installed plugin can run this strategy type.")
		return
	}
	input.PluginID = strategyPlugin.Manifest().ID
	runsImage := strategyRunsImage(strategyPlugin.Manifest())
	user := requestUser(request)
	// An entry runs a published image or builds from a repository. Without either, an
	// existing entry keeps its repository.
	var connected *connectedSource
	switch {
	case input.Source != nil:
		if input.SourceImage != "" || !manifestNeedsArtifact(strategyPlugin.Manifest(), autoscalersource.Kind.ArtifactType, strategysource.ArtifactVersion) {
			writeError(response, http.StatusUnprocessableEntity, "invalid_strategy", "This strategy type cannot be built from a repository.")
			return
		}
		value, failure := s.connectStrategySource(request.Context(), user, *input.Source, existing)
		if failure != nil {
			failure.write(response)
			return
		}
		connected = &value
	case input.SourceImage != "" && existing.Source != nil && !sourceTokenEditable(existing, user):
		writeError(response, http.StatusForbidden, "source_token_owner", "Only the person who added the access token can change the repository of this entry.")
		return
	case input.SourceImage == "" && existing.Source != nil:
		connected = &connectedSource{Source: *existing.Source}
	}
	if connected == nil && (runsImage && (input.SourceImage == "" || len(input.SourceImage) > 512 || strings.ContainsAny(input.SourceImage, "\n\r\t ")) || !runsImage && input.SourceImage != "") {
		writeError(response, http.StatusUnprocessableEntity, "invalid_strategy", "The Docker image is invalid for this strategy type.")
		return
	}
	if connected != nil && connected.Descriptor.Metadata.Name != "" && (request.Method == http.MethodPost || string(input.DefaultConfiguration) == "{}") {
		defaults := connected.Descriptor.Spec.Defaults
		settings := defaults.Settings()
		settings["parameters"] = connected.Descriptor.ParameterDefaults()
		input.DefaultConfiguration, _ = json.Marshal(settings)
	}
	strategyConfiguration := map[string]any{}
	if json.Unmarshal(input.DefaultConfiguration, &strategyConfiguration) != nil {
		writeError(response, http.StatusUnprocessableEntity, "invalid_strategy_configuration", "Default strategy configuration must be a JSON object.")
		return
	}
	strategyConfiguration["clusterConnectionRef"] = "art_validation_cluster"
	strategyConfiguration["applicationDeploymentRef"] = "art_validation_application"
	strategyConfiguration["targetBindingRef"] = "art_validation_binding"
	if connected != nil {
		strategyConfiguration["buildRef"] = "art_validation_build"
	} else if runsImage {
		strategyConfiguration["image"] = input.SourceImage
	}
	strategyRaw, _ := json.Marshal(strategyConfiguration)
	strategyReport := strategyPlugin.Validate(request.Context(), strategyRaw)
	if !strategyReport.Valid {
		writeJSON(response, http.StatusUnprocessableEntity, map[string]any{"code": "invalid_strategy_configuration", "validation": strategyReport})
		return
	}
	strategy := domain.CatalogStrategy{ID: id.New("strategy"), WorkspaceID: input.WorkspaceID, Name: input.Name, Kind: input.Kind, PluginID: input.PluginID, SourceImage: input.SourceImage, DefaultConfiguration: input.DefaultConfiguration}
	if connected != nil {
		strategy.Source = &connected.Source
	}
	if request.Method == http.MethodPut {
		strategy.ID = existing.ID
		strategy, err = s.store.UpdateCatalogStrategy(request.Context(), strategy)
	} else {
		strategy, err = s.store.CreateCatalogStrategy(request.Context(), strategy)
	}
	if errors.Is(err, storage.ErrConflict) {
		writeError(response, http.StatusConflict, "strategy_conflict", "The strategy conflicts with an existing entry or has an import in progress.")
		return
	}
	if err != nil {
		var databaseError *pgconn.PgError
		if errors.As(err, &databaseError) && databaseError.Code == "23505" {
			writeError(response, http.StatusConflict, "strategy_conflict", "A strategy with this name and type already exists in the environment.")
			return
		}
		writeError(response, http.StatusInternalServerError, "database_error", "Could not save the strategy image.")
		return
	}
	// The token follows the repository: it is saved again when the repository is
	// connected, and removed when the entry no longer builds from it.
	if input.Source != nil || input.SourceImage != "" && existing.SourceTokenID != "" {
		token := ""
		if input.Source != nil {
			token = connected.Token
		}
		strategy.SourceTokenID = existing.SourceTokenID
		if err := s.saveStrategySourceToken(request.Context(), user, strategy, token); err != nil {
			writeError(response, http.StatusInternalServerError, "database_error", "Could not store the access token of the repository.")
			return
		}
		if strategy, err = s.store.GetCatalogStrategy(request.Context(), strategy.ID); err != nil {
			writeError(response, http.StatusInternalServerError, "database_error", "Could not read the saved strategy.")
			return
		}
	}
	describeStrategySource(&strategy, user)
	if request.Method == http.MethodPut {
		writeJSON(response, http.StatusOK, strategy)
	} else {
		writeJSON(response, http.StatusCreated, strategy)
	}
}

// errStrategyPluginAmbiguous means that several installed plugins can run images of a
// strategy kind, such as the Custom Pod Autoscaler and the autoscaler controller.
var errStrategyPluginAmbiguous = errors.New("several plugins run images of this strategy type")

// strategyPlugin returns the plugin that runs a catalog strategy of the kind. Without an
// explicit plugin, the only installed plugin that runs images of the kind is used.
func (s *Server) strategyPlugin(kind, pluginID string) (plugins.Plugin, error) {
	capability := kind + ".kubernetes.install"
	if pluginID != "" {
		plugin, err := s.registry.Get(pluginID)
		if err != nil || !plugin.Manifest().HasCapability(capability) {
			return nil, fmt.Errorf("plugin %s cannot run %s strategies", pluginID, kind)
		}
		return plugin, nil
	}
	var candidates []string
	for _, manifest := range s.registry.Manifests() {
		if manifest.HasCapability(capability) && strategyRunsImage(manifest) {
			candidates = append(candidates, manifest.ID)
		}
	}
	switch len(candidates) {
	case 0:
		return nil, fmt.Errorf("no installed plugin runs %s images", kind)
	case 1:
		return s.registry.Get(candidates[0])
	default:
		return nil, errStrategyPluginAmbiguous
	}
}

// strategyRunsImage reports whether the plugin runs a catalog image, such as the Custom
// Pod Autoscaler; built-in strategies, such as the Kubernetes HPA, carry only settings.
func strategyRunsImage(manifest plugins.Manifest) bool {
	for _, property := range strategySettings(manifest) {
		if property.Format == "kubephos-strategy-image" {
			return true
		}
	}
	return false
}

func strategyHasSetting(manifest plugins.Manifest, name string) bool {
	_, ok := strategySettings(manifest)[name]
	return ok
}

type strategySetting struct {
	Format string `json:"format"`
}

// strategySettings returns the configuration properties declared by a strategy plugin.
func strategySettings(manifest plugins.Manifest) map[string]strategySetting {
	var schema struct {
		Properties map[string]strategySetting `json:"properties"`
	}
	_ = json.Unmarshal(manifest.Schema, &schema)
	return schema.Properties
}

func (s *Server) deleteCatalogStrategy(response http.ResponseWriter, request *http.Request) {
	err := s.store.DeleteCatalogStrategy(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusNotFound, "not_found", "Catalog image not found.")
		return
	}
	if errors.Is(err, storage.ErrConflict) {
		writeError(response, http.StatusConflict, "strategy_in_use", "Wait for the import to finish and remove experiment configurations that use this image first.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not remove the catalog image.")
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func (s *Server) importCatalogApplication(response http.ResponseWriter, request *http.Request) {
	var input struct {
		Descriptor string `json:"descriptor"`
	}
	if err := decodeJSON(request, &input); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	application, err := catalog.Parse([]byte(input.Descriptor), "imported")
	if err != nil {
		writeError(response, http.StatusUnprocessableEntity, "invalid_application", err.Error())
		return
	}
	application, err = s.store.CreateCatalogApplication(request.Context(), application)
	if errors.Is(err, storage.ErrConflict) {
		writeError(response, http.StatusConflict, "application_conflict", "This application already exists.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not store application.")
		return
	}
	go s.warmApplicationPreview(application)
	writeJSON(response, http.StatusCreated, application)
}

func (s *Server) deleteCatalogApplication(response http.ResponseWriter, request *http.Request) {
	err := s.store.DeleteCatalogApplication(request.Context(), request.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(response, http.StatusNotFound, "not_found", "Application not found.")
		return
	}
	if errors.Is(err, storage.ErrConflict) {
		writeError(response, http.StatusConflict, "application_in_use", "Delete the experiment configurations that use this application first.")
		return
	}
	if err != nil {
		writeError(response, http.StatusInternalServerError, "database_error", "Could not remove the application from the catalog.")
		return
	}
	response.WriteHeader(http.StatusNoContent)
}

func writeApplicationPreview(response http.ResponseWriter, preview applicationPreview) {
	targets, _ := json.Marshal(preview.WorkloadTargets)
	defaults, err := applicationdeployer.PlacementDefaults(preview.Content, targets)
	if err != nil {
		preview.PlacementDefaultsError = "Application placement defaults could not be resolved."
	} else {
		preview.PlacementDefaults = defaults
	}
	writeJSON(response, http.StatusOK, preview)
}
