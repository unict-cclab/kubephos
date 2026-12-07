package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/modelai"
	"kubephos.dev/kubephos/internal/storage"
)

// Angelo answers through a model server: one the administrator already runs, or the AI
// server KubePhos creates for it (assistant_server.go). Administrators manage the
// connection; everyone can see whether Angelo can answer.

var assistantKeyBinding = []byte("assistant-connection")

// administrator answers 403 to anyone else. The middleware already guards these routes;
// the handlers check again, like the other administration integrations.
func administrator(w http.ResponseWriter, r *http.Request) bool {
	if requestUser(r).Role == "admin" {
		return true
	}
	writeError(w, 403, "permission_denied", "Administrator access is required.")
	return false
}

// assistantStatus tells a user who may chat with Angelo whether it can answer, and with
// which model; never where the service is or how to reach it.
func (s *Server) assistantStatus(w http.ResponseWriter, r *http.Request) {
	if !s.assistantAllowed(w, r, requestUser(r)) {
		return
	}
	state, err := s.assistantState(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load the assistant status.")
		return
	}
	writeJSON(w, 200, map[string]any{"status": state.Status, "model": state.Model})
}

func (s *Server) assistantSettings(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	state, err := s.assistantState(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load the assistant settings.")
		return
	}
	writeJSON(w, 200, state)
}

type assistantServiceInput struct {
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"`
	Model   string `json:"model"`
	Enabled *bool  `json:"enabled"`
}

// assistantModels connects to an existing model server and lists its models, before
// anything is saved.
func (s *Server) assistantModels(w http.ResponseWriter, r *http.Request) {
	input, ok := readAssistantServiceInput(w, r)
	if !ok {
		return
	}
	key, ok := s.assistantKey(w, r, input)
	if !ok {
		return
	}
	models, err := s.listAssistantModels(r.Context(), modelai.Endpoint{BaseURL: input.BaseURL, APIKey: key})
	if err != nil {
		writeError(w, 422, "assistant_unavailable", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"models": models})
}

// saveAssistant connects Angelo to an existing model server, once the service answers
// and offers the model.
func (s *Server) saveAssistant(w http.ResponseWriter, r *http.Request) {
	input, ok := readAssistantServiceInput(w, r)
	if !ok {
		return
	}
	if input.Model == "" || len(input.Model) > 200 {
		writeError(w, 422, "invalid_model", "Choose a model.")
		return
	}
	if s.vault == nil {
		writeError(w, 503, "unavailable", "Encrypted credential storage is unavailable.")
		return
	}
	key, ok := s.assistantKey(w, r, input)
	if !ok {
		return
	}
	models, err := s.listAssistantModels(r.Context(), modelai.Endpoint{BaseURL: input.BaseURL, APIKey: key})
	if err != nil {
		writeError(w, 422, "assistant_unavailable", err.Error())
		return
	}
	if !slices.Contains(models, input.Model) {
		writeError(w, 422, "invalid_model", "The service does not offer this model.")
		return
	}
	connection := storage.AssistantConnection{BaseURL: input.BaseURL, Model: input.Model, Enabled: input.Enabled == nil || *input.Enabled}
	if key != "" {
		if connection.KeyNonce, connection.KeyCiphertext, err = s.vault.EncryptBound([]byte(key), assistantKeyBinding); err != nil {
			writeError(w, 500, "encryption_failed", "Could not protect the API key.")
			return
		}
	}
	if err = s.store.SaveAssistantConnection(r.Context(), connection); err != nil {
		writeError(w, 500, "database_error", "Could not save the assistant settings.")
		return
	}
	s.assistantSettings(w, r)
}

// enableAssistant turns Angelo on or off for users, keeping its connection.
func (s *Server) enableAssistant(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	var input struct {
		Enabled bool `json:"enabled"`
	}
	if decodeJSON(r, &input) != nil {
		writeError(w, 400, "invalid_request", "Assistant settings are invalid.")
		return
	}
	if err := s.store.SetAssistantEnabled(r.Context(), input.Enabled); errors.Is(err, storage.ErrNotFound) {
		writeError(w, 409, "assistant_unavailable", "Connect Angelo to a model server first.")
		return
	} else if err != nil {
		writeError(w, 500, "database_error", "Could not save the assistant settings.")
		return
	}
	s.assistantSettings(w, r)
}

// deleteAssistant disconnects Angelo. An AI server stays in the infrastructure until it
// is deleted there or from the Angelo settings.
func (s *Server) deleteAssistant(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	if err := s.store.DeleteAssistantConnection(r.Context()); err != nil {
		writeError(w, 500, "database_error", "Could not remove the assistant settings.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func readAssistantServiceInput(w http.ResponseWriter, r *http.Request) (assistantServiceInput, bool) {
	var input assistantServiceInput
	if !administrator(w, r) {
		return input, false
	}
	if decodeJSON(r, &input) != nil {
		writeError(w, 400, "invalid_request", "Assistant settings are invalid.")
		return input, false
	}
	input.BaseURL, input.APIKey, input.Model = strings.TrimRight(strings.TrimSpace(input.BaseURL), "/"), strings.TrimSpace(input.APIKey), strings.TrimSpace(input.Model)
	switch {
	case len(input.BaseURL) > 2048 || !modelai.ValidURL(input.BaseURL):
		writeError(w, 422, "invalid_address", "Enter the server address, for example "+modelai.DefaultURL+".")
	case len(input.APIKey) > 4096:
		writeError(w, 422, "invalid_api_key", "The API key is too long.")
	default:
		return input, true
	}
	return input, false
}

// assistantKey returns the API key for the address: the one entered, else the saved one.
// The saved key only ever goes back to the address it was saved for.
func (s *Server) assistantKey(w http.ResponseWriter, r *http.Request, input assistantServiceInput) (string, bool) {
	if input.APIKey != "" {
		return input.APIKey, true
	}
	saved, err := s.store.AssistantConnection(r.Context())
	if errors.Is(err, storage.ErrNotFound) || err == nil && (saved.ServerID != "" || saved.BaseURL != input.BaseURL) {
		return "", true
	}
	if err == nil {
		var key string
		if key, err = s.savedAssistantKey(saved); err == nil {
			return key, true
		}
	}
	writeError(w, 500, "database_error", "Could not read the saved API key.")
	return "", false
}

// savedAssistantKey decrypts the key of a service connection; one without a key gives "".
func (s *Server) savedAssistantKey(saved storage.AssistantConnection) (string, error) {
	if saved.KeyCiphertext == nil {
		return "", nil
	}
	if s.vault == nil {
		return "", errors.New("encrypted credential storage is unavailable")
	}
	key, err := s.vault.DecryptBound(saved.KeyNonce, saved.KeyCiphertext, assistantKeyBinding)
	return string(key), err
}

// assistantEndpoint is where Angelo sends a conversation. For a KubePhos AI server, the
// key and the certificate to pin come from the server's encrypted result artifact, and
// must match the address the connection was created with.
func (s *Server) assistantEndpoint(ctx context.Context, connection storage.AssistantConnection) (modelai.Endpoint, error) {
	if connection.ServerID == "" {
		key, err := s.savedAssistantKey(connection)
		return modelai.Endpoint{BaseURL: connection.BaseURL, APIKey: key}, err
	}
	resource, err := s.store.GetManagedResource(ctx, connection.ServerID)
	if err != nil || resource.Status != "ready" || resource.ArtifactID == "" {
		return modelai.Endpoint{}, errors.New("the AI server is not ready")
	}
	artifact, err := s.store.GetArtifact(ctx, resource.ArtifactID)
	if err != nil || artifact.Type != "ModelServerEndpoint" || !artifact.Sensitive {
		return modelai.Endpoint{}, errors.New("the AI server endpoint is unavailable")
	}
	payload, err := s.readArtifactPayload(ctx, artifact)
	if err != nil {
		return modelai.Endpoint{}, err
	}
	var server struct {
		Kind string `json:"kind"`
		Spec struct {
			BaseURL           string `json:"baseUrl"`
			Model             string `json:"model"`
			APIKey            string `json:"apiKey"`
			CertificateSHA256 string `json:"certificateSha256"`
		} `json:"spec"`
	}
	if json.Unmarshal(payload, &server) != nil || server.Kind != "ModelServerEndpoint" || server.Spec.BaseURL != connection.BaseURL || server.Spec.Model != connection.Model || server.Spec.APIKey == "" || server.Spec.CertificateSHA256 == "" {
		return modelai.Endpoint{}, errors.New("the AI server endpoint does not match the connection")
	}
	return modelai.Endpoint{BaseURL: server.Spec.BaseURL, APIKey: server.Spec.APIKey, CertificateSHA256: server.Spec.CertificateSHA256}, nil
}

func (s *Server) listAssistantModels(ctx context.Context, endpoint modelai.Endpoint) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.modelServer.Models(ctx, endpoint)
}
