package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"time"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/gitsource"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/simulator"
	"kubephos.dev/kubephos/internal/storage"
	controller "kubephos.dev/kubephos/plugins/autoscalers/controller/runtime"
)

// The simulator tries the autoscalers of the Catalog against a model of a cluster, before
// a run takes a real one. It is a beta, for administrators only.

const (
	simulationTimeout     = 30 * time.Minute
	simulationAutoscalers = 3
	simulationsListed     = 50
	// comparisonName is the HPA every simulation is compared with, always first.
	comparisonName = "Kubernetes HPA"
	hpaPluginID    = "io.kubephos.autoscaler.kubernetes.hpa"
)

// simulatedAutoscaler is a Catalog entry of a simulation. Commit is the code that ran.
type simulatedAutoscaler struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Commit string `json:"commit,omitempty"`
}

// simulationSettings are what a simulation was asked, kept with its result.
type simulationSettings struct {
	simulator.Conditions
	Autoscalers []simulatedAutoscaler `json:"autoscalers"`
}

// simulatorOption is an autoscaler of the Catalog and, when the simulator cannot run it, why.
type simulatorOption struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Unavailable string `json:"unavailable,omitempty"`
}

func simulatorOptionFor(strategy domain.CatalogStrategy) simulatorOption {
	option := simulatorOption{ID: strategy.ID, Name: strategy.Name}
	switch {
	case strategy.PluginID == hpaPluginID:
		option.Type = "Horizontal Pod Autoscaler"
	case strategy.Source != nil:
		option.Type = "Git repository"
	default:
		option.Type = "Container image"
		option.Unavailable = "It runs from an image, which needs a real cluster."
	}
	return option
}

// simulatorStatus tells whether the simulator answers, what it is calibrated on and which
// autoscalers of the Catalog it can try.
func (s *Server) simulatorStatus(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	strategies, err := s.store.ListCatalogStrategies(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the Catalog.")
		return
	}
	options := []simulatorOption{}
	for _, strategy := range strategies {
		if strategy.Kind == "autoscaler" && strategy.Status == domain.OperationSucceeded {
			options = append(options, simulatorOptionFor(strategy))
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	answer := map[string]any{"available": true, "autoscalers": options}
	if reference, err := s.simulator.Reference(ctx); err == nil {
		answer["reference"] = reference
	} else {
		answer["available"] = false
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *Server) listSimulations(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	items, err := s.store.ListSimulations(r.Context(), simulationsListed)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the simulations.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getSimulation(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	simulation, err := s.store.GetSimulation(r.Context(), r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "Simulation not found.")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the simulation.")
		return
	}
	writeJSON(w, http.StatusOK, simulation)
}

func (s *Server) startSimulation(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	var input struct {
		simulator.Conditions
		AutoscalerIDs []string `json:"autoscalerIds"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if message := invalidConditions(input.Conditions); message != "" {
		writeError(w, http.StatusUnprocessableEntity, "invalid_simulation", message)
		return
	}
	if len(input.AutoscalerIDs) == 0 || len(input.AutoscalerIDs) > simulationAutoscalers {
		writeError(w, http.StatusUnprocessableEntity, "invalid_simulation", fmt.Sprintf("Choose from 1 to %d autoscalers.", simulationAutoscalers))
		return
	}
	settings := simulationSettings{Conditions: input.Conditions}
	strategies := []domain.CatalogStrategy{}
	for index, strategyID := range input.AutoscalerIDs {
		strategy, err := s.store.GetCatalogStrategy(r.Context(), strategyID)
		if err != nil || strategy.Kind != "autoscaler" || strategy.Status != domain.OperationSucceeded || slices.Contains(input.AutoscalerIDs[:index], strategyID) {
			writeError(w, http.StatusUnprocessableEntity, "invalid_simulation", "Choose different autoscalers that are ready in the Catalog.")
			return
		}
		if option := simulatorOptionFor(strategy); option.Unavailable != "" {
			writeError(w, http.StatusUnprocessableEntity, "invalid_simulation", strategy.Name+" cannot be simulated. "+option.Unavailable)
			return
		}
		strategies = append(strategies, strategy)
		settings.Autoscalers = append(settings.Autoscalers, simulatedAutoscaler{ID: strategy.ID, Name: strategy.Name})
	}
	simulationID := id.New("sim")
	if err := s.store.StartSimulation(r.Context(), simulationID, requestUser(r).ID, marshalRaw(settings)); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			writeError(w, http.StatusConflict, "simulator_busy", "Another simulation is running. Wait for it or stop it.")
		} else {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not start the simulation.")
		}
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), simulationTimeout)
	s.simulationStops.Store(simulationID, stop)
	go func() {
		defer s.simulationStops.Delete(simulationID)
		defer stop()
		s.runSimulation(ctx, simulationID, settings, strategies)
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"id": simulationID})
}

func invalidConditions(conditions simulator.Conditions) string {
	switch {
	case !slices.Contains(simulator.Loads, conditions.Load):
		return "Choose a load."
	case conditions.Hours < 1 || conditions.Hours > 10:
		return "The simulation lasts from 1 to 10 hours."
	case conditions.Trials < 1 || conditions.Trials > 20:
		return "Repeat the simulation from 1 to 20 times."
	case !validHPA(conditions.HPA):
		return "The HPA to compare with needs a CPU target from 1 to 500% and from 1 to 1000 replicas."
	}
	return ""
}

func validHPA(settings simulator.HPA) bool {
	return settings.CPUUtilization >= 1 && settings.CPUUtilization <= 500 && settings.MinReplicas >= 1 && settings.MaxReplicas >= settings.MinReplicas && settings.MaxReplicas <= 1000
}

// runSimulation reads the autoscalers, simulates them and records how it went. A panic
// would stop the whole server: it becomes a failure of the simulation.
func (s *Server) runSimulation(ctx context.Context, simulationID string, settings simulationSettings, strategies []domain.CatalogStrategy) {
	var result simulator.Result
	err := func() (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("simulation panicked", "panic", recovered, "stack", string(debug.Stack()))
				err = errors.New("The simulation stopped because of an internal error.")
			}
		}()
		request := simulator.Request{Conditions: settings.Conditions, Autoscalers: []simulator.Autoscaler{{Name: comparisonName, HPA: &settings.HPA}}}
		for index, strategy := range strategies {
			autoscaler, commit, err := s.autoscalerToSimulate(ctx, strategy)
			if err != nil {
				return fmt.Errorf("%s cannot be simulated: %w", strategy.Name, err)
			}
			settings.Autoscalers[index].Commit = commit
			request.Autoscalers = append(request.Autoscalers, autoscaler)
		}
		percent := -1
		result, err = s.simulator.Simulate(ctx, request, func(done, total int) {
			if now := 100 * done / total; now != percent {
				percent = now
				if err := s.store.SetSimulationProgress(ctx, simulationID, percent); err != nil {
					slog.Warn("record simulation progress", "simulation", simulationID, "error", err)
				}
			}
		})
		return err
	}()
	status, failure, raw := "succeeded", "", json.RawMessage(nil)
	switch {
	case err == nil:
		raw = marshalRaw(result)
	case errors.Is(ctx.Err(), context.Canceled):
		status = "stopped"
	case ctx.Err() != nil:
		status, failure = "failed", fmt.Sprintf("The simulation did not finish in %d minutes.", int(simulationTimeout.Minutes()))
	default:
		status, failure = "failed", err.Error()
	}
	if err := s.store.FinishSimulation(context.WithoutCancel(ctx), simulationID, status, marshalRaw(settings), raw, failure); err != nil {
		slog.Error("record simulation", "simulation", simulationID, "error", err)
	}
}

// autoscalerToSimulate prepares a Catalog entry as a run would: its default settings and,
// for a repository, the pinned commit or the latest one of the branch, which it returns.
func (s *Server) autoscalerToSimulate(ctx context.Context, strategy domain.CatalogStrategy) (autoscaler simulator.Autoscaler, commit string, err error) {
	if strategy.Source == nil {
		settings := simulator.HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 10}
		if json.Unmarshal(strategy.DefaultConfiguration, &settings) != nil || !validHPA(settings) {
			return autoscaler, "", errors.New("its default settings are invalid")
		}
		return simulator.Autoscaler{Name: strategy.Name, HPA: &settings}, "", nil
	}
	repository := gitsource.Repository{URL: strategy.Source.RepositoryURL}
	if strategy.SourceTokenID != "" {
		token, err := s.strategySourceToken(ctx, strategy)
		if err != nil {
			return autoscaler, "", errors.New("its access token could not be read")
		}
		repository.Token = token.Token
	}
	if commit = strategy.Source.Commit; commit == "" {
		if commit, err = repository.Resolve(ctx, strategy.Source.Branch); err != nil {
			return autoscaler, "", err
		}
	}
	code, err := autoscalersource.FetchCode(ctx, repository, commit)
	if err != nil {
		return autoscaler, "", err
	}
	settings := struct {
		IntervalSeconds int    `json:"intervalSeconds"`
		MinReplicas     int    `json:"minReplicas"`
		MaxReplicas     int    `json:"maxReplicas"`
		Parameters      string `json:"parameters"`
	}{IntervalSeconds: code.Descriptor.Spec.Defaults.IntervalSeconds}
	if json.Unmarshal(strategy.DefaultConfiguration, &settings) != nil || settings.IntervalSeconds < 5 {
		return autoscaler, "", errors.New("its default settings are invalid")
	}
	environment, err := controller.Environment(code.Descriptor.ParameterDefaults(), settings.Parameters)
	if err != nil {
		return autoscaler, "", err
	}
	for name, value := range map[string]int{"KUBEPHOS_MIN_REPLICAS": settings.MinReplicas, "KUBEPHOS_MAX_REPLICAS": settings.MaxReplicas} {
		if value != 0 {
			environment[name] = fmt.Sprint(value)
		}
	}
	return simulator.Autoscaler{Name: strategy.Name, Files: code.Files, Environment: environment, Interval: settings.IntervalSeconds}, commit, nil
}

func (s *Server) stopSimulation(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	stop, running := s.simulationStops.Load(r.PathValue("id"))
	if !running {
		writeError(w, http.StatusConflict, "not_running", "The simulation is not running.")
		return
	}
	stop.(context.CancelFunc)()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteSimulation(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	if err := s.store.DeleteSimulation(r.Context(), r.PathValue("id")); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusConflict, "not_deletable", "The simulation is running or no longer exists.")
		} else {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not delete the simulation.")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
