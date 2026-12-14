package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/modelai"
	"kubephos.dev/kubephos/internal/storage"
)

// The AI server KubePhos creates for Angelo: a dedicated Proxmox machine running a model server
// with a catalog model, set up by the ai-server plugin. Angelo connects to it on its own:
// the connection follows the server from creation to removal.

const assistantServerPort = "8443"

// assistantState is what Angelo can do now, and, for administrators, through what.
type assistantState struct {
	Configured bool `json:"configured"`
	// Status is disconnected, disabled, preparing, failed or connected.
	Status  string `json:"status"`
	Model   string `json:"model,omitempty"`
	Enabled bool   `json:"enabled"`
	// An existing model server.
	BaseURL   string `json:"baseUrl,omitempty"`
	HasAPIKey bool   `json:"hasApiKey,omitempty"`
	// An AI server KubePhos created.
	Server *assistantServer `json:"server,omitempty"`
}

type assistantServer struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Address   string          `json:"address"`
	Node      string          `json:"node"`
	Cores     int             `json:"cores"`
	MemoryMiB int             `json:"memoryMiB"`
	DiskGiB   int             `json:"diskGiB"`
	Status    string          `json:"status"`
	Error     string          `json:"error,omitempty"`
	Steps     []assistantStep `json:"steps"`
}

type assistantStep struct {
	Title    string             `json:"title"`
	Status   string             `json:"status"`
	Progress *assistantProgress `json:"progress,omitempty"`
}

// assistantProgress is how far a running step got, as its plugin last reported.
type assistantProgress struct {
	Percent int    `json:"percent"`
	Detail  string `json:"detail"`
}

func (s *Server) assistantState(ctx context.Context) (assistantState, error) {
	connection, err := s.store.AssistantConnection(ctx)
	if errors.Is(err, storage.ErrNotFound) {
		return assistantState{Status: "disconnected"}, nil
	}
	if err != nil {
		return assistantState{}, err
	}
	state := assistantState{Configured: true, Model: connection.Model, Enabled: connection.Enabled, Status: "connected"}
	if connection.ServerID == "" {
		state.BaseURL, state.HasAPIKey = connection.BaseURL, connection.KeyCiphertext != nil
	} else {
		resource, err := s.store.GetManagedResource(ctx, connection.ServerID)
		if errors.Is(err, storage.ErrNotFound) {
			return assistantState{Status: "disconnected"}, nil
		}
		if err != nil {
			return assistantState{}, err
		}
		if state.Server, err = s.describeAssistantServer(ctx, resource); err != nil {
			return assistantState{}, err
		}
		state.Status = state.Server.Status
	}
	if state.Status == "connected" && !connection.Enabled {
		state.Status = "disabled"
	}
	return state, nil
}

func (s *Server) describeAssistantServer(ctx context.Context, resource domain.ManagedResource) (*assistantServer, error) {
	var spec infrastructureServiceInput
	_ = json.Unmarshal(resource.Spec, &spec)
	server := &assistantServer{ID: resource.ID, Name: resource.Name, Address: spec.Address, Node: spec.Node, Cores: spec.Cores, MemoryMiB: spec.MemoryMiB, DiskGiB: spec.DiskGiB, Steps: []assistantStep{}}
	switch resource.Status {
	case "ready":
		server.Status = "connected"
	case "failed", "recreation-failed", "maintenance-failed":
		server.Status, server.Error = "failed", resource.Error
	case "deleting", "deleted":
		server.Status = "disconnected"
	default:
		server.Status = "preparing"
	}
	// A retry follows its own run, which first removes the failed attempt.
	runID := resource.PipelineRunID
	if resource.RecreationPipelineRunID != "" {
		runID = resource.RecreationPipelineRunID
	}
	if runID == "" {
		return server, nil
	}
	run, err := s.store.GetPipelineRun(ctx, runID)
	if errors.Is(err, storage.ErrNotFound) {
		return server, nil
	}
	if err != nil {
		return nil, err
	}
	for _, stage := range run.Stages {
		step := assistantStep{Title: stage.Title, Status: stage.Status}
		if stage.Status == "running" {
			step.Progress, err = s.stageProgress(ctx, run.ID, stage.StageID)
			if err != nil {
				return nil, err
			}
		}
		server.Steps = append(server.Steps, step)
	}
	return server, nil
}

// stageProgress reads the latest progress a stage reported, if any.
func (s *Server) stageProgress(ctx context.Context, runID, stageID string) (*assistantProgress, error) {
	message, err := s.store.LatestPipelineStageLog(ctx, runID, stageID, modelai.ProgressPrefix)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	percent, detail, ok := modelai.ParseProgress(message)
	if !ok {
		return nil, nil
	}
	return &assistantProgress{Percent: percent, Detail: detail}, nil
}

// assistantCatalog rates the catalog models for a machine's CPU, memory and disk, so the
// administrator sees which models fit, which would be slow, and why the others do not.
func (s *Server) assistantCatalog(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	query := r.URL.Query()
	number := func(key string) int {
		value, err := strconv.Atoi(query.Get(key))
		if err != nil || value < 0 {
			return 0
		}
		return value
	}
	machine := modelai.Capacity{Cores: number("cores"), MemoryMiB: number("memoryMiB"), DiskGiB: number("diskGiB")}
	writeJSON(w, 200, map[string]any{"sizes": modelai.Sizes, "assessments": modelai.Assess(machine)})
}

// createAssistantServer creates the AI server and connects Angelo to it. Angelo stays
// "preparing" until the server has been installed and verified.
func (s *Server) createAssistantServer(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	var input infrastructureServiceInput
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, 400, "invalid_request", err.Error())
		return
	}
	model, ok := modelai.FindModel(strings.TrimSpace(input.Model))
	if !ok {
		writeError(w, 422, "invalid_model", "Choose a model from the catalog.")
		return
	}
	machine := modelai.Capacity{Cores: input.Cores, MemoryMiB: input.MemoryMiB, DiskGiB: input.DiskGiB}
	if !modelai.Runs(machine, model) {
		for _, assessment := range modelai.Assess(machine) {
			if assessment.Model.ID == model.ID {
				writeError(w, 422, "insufficient_capacity", fmt.Sprintf("%s does not fit this machine. %s", model.Name, strings.Join(assessment.Reasons, " ")))
				return
			}
		}
	}
	current, err := s.assistantState(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load the assistant settings.")
		return
	}
	if current.Server != nil && current.Server.Status != "failed" && current.Server.Status != "disconnected" {
		writeError(w, 409, "assistant_server_exists", "Angelo already has an AI server. Delete it before creating another one.")
		return
	}
	input.Kind, input.Model, input.Address = "ai-server", model.ID, strings.TrimSpace(input.Address)
	resource, ok := s.provisionInfrastructureService(w, r, input)
	if !ok {
		return
	}
	connection := storage.AssistantConnection{ServerID: resource.ID, BaseURL: "https://" + net.JoinHostPort(input.Address, assistantServerPort) + "/v1", Model: model.ID, Enabled: true}
	if err := s.store.SaveAssistantConnection(r.Context(), connection); err != nil {
		writeError(w, 500, "database_error", "The AI server is being created, but Angelo could not be connected to it.")
		return
	}
	state, err := s.assistantState(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load the assistant settings.")
		return
	}
	writeJSON(w, http.StatusAccepted, state)
}
