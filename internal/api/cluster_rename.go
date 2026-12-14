package api

import (
	"errors"
	"net/http"
	"strings"

	"kubephos.dev/kubephos/internal/storage"
)

// renameKubernetesCluster changes the name a cluster or multi cluster
// environment is shown with. The machines, Kubernetes nodes, Cilium cluster
// names and kubeconfig contexts keep the name they were created with: those
// are part of running clusters and certificates, and change only on recreation.
func (s *Server) renameKubernetesCluster(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !shortResourceNamePattern.MatchString(input.Name) || strings.HasSuffix(input.Name, "-") {
		writeError(w, http.StatusUnprocessableEntity, "invalid_name", "Use a lowercase name of at most 32 letters, numbers and hyphens, starting and ending with a letter or number.")
		return
	}
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || resource.Kind != "kubernetes-cluster" {
		writeError(w, http.StatusNotFound, "not_found", "Kubernetes cluster not found.")
		return
	}
	if strings.HasSuffix(resource.Status, "ing") {
		writeError(w, http.StatusConflict, "cluster_busy", "Rename the cluster when no lifecycle operation is running.")
		return
	}
	if resource.Name == input.Name {
		writeJSON(w, http.StatusOK, resource)
		return
	}
	err = s.store.RenameManagedCluster(r.Context(), resource.ID, input.Name)
	if errors.Is(err, storage.ErrConflict) {
		writeError(w, http.StatusConflict, "name_conflict", "Another cluster on this Proxmox connection already uses this name.")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not rename the cluster.")
		return
	}
	updated, err := s.store.GetManagedResource(r.Context(), resource.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the renamed cluster.")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
