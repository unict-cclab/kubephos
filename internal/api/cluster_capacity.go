package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"kubephos.dev/kubephos/internal/clustercapacity"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/storage"
)

type clusterCapacityApplication struct {
	ID        string                     `json:"id"`
	Name      string                     `json:"name"`
	Workloads []clustercapacity.Workload `json:"workloads"`
	Placement clustercapacity.Placement  `json:"placement"`
}

// readyCluster returns a ready Kubernetes cluster the signed-in person may use.
func (s *Server) readyCluster(w http.ResponseWriter, r *http.Request) (domain.ManagedResource, bool) {
	if !s.validateClusterAssignment(w, r, requestUser(r), r.PathValue("id")) {
		return domain.ManagedResource{}, false
	}
	cluster, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || cluster.Kind != "kubernetes-cluster" {
		writeError(w, http.StatusNotFound, "not_found", "Kubernetes cluster not found.")
		return domain.ManagedResource{}, false
	}
	if cluster.Status != "ready" {
		writeError(w, http.StatusConflict, "cluster_not_ready", "The cluster is not ready.")
		return domain.ManagedResource{}, false
	}
	return cluster, true
}

// clusterNodes reads the nodes of every member of a cluster; those of a multi cluster
// environment are named after their member.
func clusterNodes(ctx context.Context, connections []clusterConnection) ([][]clustercapacity.Node, error) {
	members := make([][]clustercapacity.Node, len(connections))
	for index, connection := range connections {
		nodes, err := clustercapacity.Read(ctx, connection.Kubeconfig)
		if err != nil {
			return nil, err
		}
		if len(connections) > 1 {
			for item := range nodes {
				nodes[item].Name = fmt.Sprintf("c%d/%s", index+1, nodes[item].Name)
			}
		}
		members[index] = nodes
	}
	return members, nil
}

// getClusterCapacity tells what the nodes of a cluster have left and, for the application
// in the application query parameter, whether and how many times it fits.
func (s *Server) getClusterCapacity(w http.ResponseWriter, r *http.Request) {
	cluster, ok := s.readyCluster(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	connections, err := s.clusterConnections(ctx, cluster)
	if err != nil {
		writeError(w, http.StatusConflict, "capacity_unavailable", err.Error())
		return
	}
	members, err := clusterNodes(ctx, connections)
	if err != nil {
		writeError(w, http.StatusBadGateway, "capacity_unavailable", "Could not read the nodes of the cluster.")
		return
	}
	var nodes []clustercapacity.Node
	for _, member := range members {
		nodes = append(nodes, member...)
	}
	response := map[string]any{"nodes": nodes}
	if applicationID := r.URL.Query().Get("application"); applicationID != "" {
		application, err := s.store.GetCatalogApplication(ctx, applicationID)
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "Catalog application not found.")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read the catalog application.")
			return
		}
		preview, _, failure := s.catalogApplicationPreview(ctx, application, false)
		if failure != nil {
			failure.write(w)
			return
		}
		workloads, err := clustercapacity.Demand(preview.Content)
		if err != nil {
			writeError(w, http.StatusUnprocessableEntity, "invalid_manifest", "The resources the application requests cannot be read.")
			return
		}
		response["application"] = clusterCapacityApplication{ID: application.ID, Name: application.Name, Workloads: workloads, Placement: clustercapacity.Place(nodes, workloads)}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, response)
}
