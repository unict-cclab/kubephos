package api

import (
	"errors"
	"net/http"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/storage"
)

// Who may chat with Angelo: administrators always; other users when an administrator lets
// everyone, or chose them. Anyone else gets 403 from Angelo's status and chat, so the
// interface does not show Angelo to them.

// assistantAllowed answers 403 to a user who may not chat with Angelo.
func (s *Server) assistantAllowed(w http.ResponseWriter, r *http.Request, user domain.User) bool {
	if user.Role == "admin" {
		return true
	}
	allowed, err := s.store.AssistantAllowed(r.Context(), user.ID)
	switch {
	case err != nil:
		writeError(w, 500, "database_error", "Could not check access to the assistant.")
	case !allowed:
		writeError(w, 403, "assistant_not_allowed", "Angelo is not available to you.")
	default:
		return true
	}
	return false
}

func (s *Server) assistantAccess(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	access, err := s.store.AssistantAccess(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load who can chat with Angelo.")
		return
	}
	writeJSON(w, 200, access)
}

func (s *Server) saveAssistantAccess(w http.ResponseWriter, r *http.Request) {
	if !administrator(w, r) {
		return
	}
	var input storage.AssistantAccess
	if decodeJSON(r, &input) != nil {
		writeError(w, 400, "invalid_request", "The assistant access is invalid.")
		return
	}
	if err := s.store.SaveAssistantAccess(r.Context(), input); errors.Is(err, storage.ErrInvalidAssistantAccess) {
		writeError(w, 422, "invalid_assistant_access", "Choose users who exist, are enabled and are not administrators.")
		return
	} else if err != nil {
		writeError(w, 500, "database_error", "Could not save who can chat with Angelo.")
		return
	}
	s.assistantAccess(w, r)
}
