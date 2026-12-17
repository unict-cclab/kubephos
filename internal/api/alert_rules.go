package api

import (
	"errors"
	"net/http"

	"kubephos.dev/kubephos/internal/alerting"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/storage"
)

func alertAdmin(w http.ResponseWriter, r *http.Request) bool {
	if requestUser(r).Role != "admin" {
		writeError(w, 403, "permission_denied", "Administrator access is required.")
		return false
	}
	return true
}
func (s *Server) listAlertRules(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	rules, err := s.store.ListAlertRules(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load alert rules.")
		return
	}
	if rules == nil {
		rules = []storage.AlertRule{}
	}
	writeJSON(w, 200, map[string]any{"items": rules})
}
func (s *Server) alertRuleOptions(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	type target struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	targets := []target{}
	connections, err := s.store.ListProviderConnections(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load resources.")
		return
	}
	for _, c := range connections {
		if c.Provider == "proxmox" {
			targets = append(targets, target{c.ID, "proxmox-connection", c.Name})
		}
	}
	for _, kind := range alerting.ResourceKinds[1:] {
		resources, err := s.store.ListManagedResources(r.Context(), kind)
		if err != nil {
			writeError(w, 500, "database_error", "Could not load resources.")
			return
		}
		for _, res := range resources {
			if res.Status != "deleted" && res.DeletionOperationID == "" && res.DeletionPipelineRunID == "" {
				targets = append(targets, target{res.ID, kind, res.Name})
			}
		}
	}
	recipients, err := s.store.AlertRecipients(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load recipients.")
		return
	}
	if recipients == nil {
		recipients = []storage.AlertRecipient{}
	}
	writeJSON(w, 200, map[string]any{"targets": targets, "recipients": recipients})
}
func (s *Server) saveAlertRule(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	var rule storage.AlertRule
	if decodeJSON(r, &rule) != nil {
		writeError(w, 400, "invalid_request", "Alert rule settings are invalid.")
		return
	}
	if err := storage.ValidateAlertRule(rule); err != nil {
		writeError(w, 422, "invalid_rule", err.Error())
		return
	}
	create := r.Method == http.MethodPost
	rule.ID = r.PathValue("id")
	if create {
		rule.ID = id.New("rule")
	}
	if err := s.store.SaveAlertRule(r.Context(), rule, requestUser(r).ID, create); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, 404, "not_found", "Alert rule not found.")
		} else if errors.Is(err, storage.ErrConflict) {
			writeError(w, 409, "selection_changed", "Some resources or Telegram recipients are no longer available. Refresh your selection.")
		} else {
			writeError(w, 500, "database_error", "Could not save the alert rule.")
		}
		return
	}
	writeJSON(w, 200, map[string]string{"id": rule.ID})
}
func (s *Server) deleteAlertRule(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	if err := s.store.DeleteAlertRule(r.Context(), r.PathValue("id")); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, 404, "not_found", "Alert rule not found.")
		} else {
			writeError(w, 500, "database_error", "Could not delete the alert rule.")
		}
		return
	}
	writeJSON(w, 200, map[string]bool{"deleted": true})
}

func (s *Server) testAlertRule(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	count, err := s.store.QueueAlertRuleTest(r.Context(), r.PathValue("id"))
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, 404, "not_found", "Alert rule not found.")
	} else if errors.Is(err, storage.ErrConflict) {
		writeError(w, 409, "test_unavailable", "Enable Telegram for at least one recipient and wait 30 seconds between tests.")
	} else if err != nil {
		writeError(w, 500, "database_error", "Could not queue the test notification.")
	} else {
		writeJSON(w, 202, map[string]any{"queued": true, "recipients": count})
	}
}
