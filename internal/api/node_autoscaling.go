package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
	"kubephos.dev/kubephos/internal/storage"
)

func (s *Server) listClusterAutoscalers(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListClusterAutoscalers(r.Context())
	if err != nil {
		writeError(w, 500, "database_error", "Could not load cluster autoscalers.")
		return
	}
	if items == nil {
		items = []nodeautoscaling.Policy{}
	}
	writeJSON(w, 200, map[string]any{"items": items})
}
func (s *Server) saveClusterAutoscaler(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	var p nodeautoscaling.Policy
	if decodeJSON(r, &p) != nil {
		writeError(w, 400, "invalid_request", "Policy settings are invalid.")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Image = strings.TrimSpace(p.Image)
	if len(p.Parameters) == 0 {
		p.Parameters = json.RawMessage(`{}`)
	}
	if err := p.Validate(); err != nil {
		writeError(w, 422, "invalid_policy", err.Error())
		return
	}
	if r.Method == http.MethodPost && p.Kind != "custom-image" {
		writeError(w, 422, "invalid_policy", "Pending Pods is built in. Select Pending Pods (Default) in the pool settings.")
		return
	}
	create := r.Method == "POST"
	p.ID = r.PathValue("policy")
	if create {
		p.ID = id.New("npol")
	}
	if p.ID == nodeautoscaling.DefaultPolicyID {
		writeError(w, 409, "built_in_policy", "The default policy cannot be changed.")
		return
	}
	if err := s.store.SaveClusterAutoscaler(r.Context(), p, requestUser(r).ID, create); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, 404, "not_found", "Cluster autoscaler not found.")
		} else if errors.Is(err, storage.ErrConflict) {
			writeError(w, 409, "policy_in_use", "Disable the pools using this policy before changing it.")
		} else {
			writeError(w, 500, "database_error", "Could not save the cluster autoscaler.")
		}
		return
	}
	writeJSON(w, 200, map[string]string{"id": p.ID})
}
func (s *Server) deleteClusterAutoscaler(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	if r.PathValue("policy") == nodeautoscaling.DefaultPolicyID {
		writeError(w, 409, "built_in_policy", "The default policy cannot be deleted.")
		return
	}
	if err := s.store.DeleteClusterAutoscaler(r.Context(), r.PathValue("policy")); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, 404, "not_found", "Cluster autoscaler not found.")
		} else if errors.Is(err, storage.ErrConflict) {
			writeError(w, 409, "policy_in_use", "Remove this policy from its pools first.")
		} else {
			writeError(w, 500, "database_error", "Could not delete the cluster autoscaler.")
		}
		return
	}
	writeJSON(w, 200, map[string]bool{"deleted": true})
}
func (s *Server) poolAutoscaling(w http.ResponseWriter, r *http.Request) {
	if !alertAdmin(w, r) {
		return
	}
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || resource.Kind != "kubernetes-cluster" {
		writeError(w, 404, "not_found", "Kubernetes cluster not found.")
		return
	}
	if r.Method == "PUT" {
		if resource.Status != "ready" {
			writeError(w, 409, "cluster_not_ready", "The cluster must be ready to change autoscaling.")
			return
		}
		var a storage.PoolAutoscaler
		if decodeJSON(r, &a) != nil {
			writeError(w, 400, "invalid_request", "Pool autoscaling settings are invalid.")
			return
		}
		a.ClusterID = resource.ID
		if len(a.Parameters) == 0 {
			a.Parameters = json.RawMessage(`{}`)
		}
		if err = s.store.SavePoolAutoscaler(r.Context(), a, requestUser(r).ID); err != nil {
			if errors.Is(err, storage.ErrConflict) {
				writeError(w, 409, "settings_changed", "Refresh the cluster and check the selected pool and policy.")
			} else {
				var invalid *nodeautoscaling.InvalidSettings
				if errors.As(err, &invalid) {
					writeError(w, 422, "invalid_settings", invalid.Message)
				} else {
					writeError(w, 500, "database_error", "Could not save pool autoscaling.")
				}
			}
			return
		}
	}
	settings, err := s.store.ListPoolAutoscalers(r.Context(), resource.ID)
	if err != nil {
		writeError(w, 500, "database_error", "Could not load pool autoscaling.")
		return
	}
	if settings == nil {
		settings = []storage.PoolAutoscaler{}
	}
	history, err := s.store.PoolScalingHistory(r.Context(), resource.ID)
	if err != nil {
		writeError(w, 500, "database_error", "Could not load scaling activity.")
		return
	}
	if history == nil {
		history = []storage.PoolScalingEvent{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"items": settings, "events": history, "pools": poolAutoscalingOptions(resource.Spec, settings)})
}

type poolAutoscalingOption struct {
	Member  string `json:"member"`
	Pool    string `json:"pool"`
	Count   int    `json:"count"`
	Maximum int    `json:"maximum"`
}

func poolAutoscalingOptions(raw json.RawMessage, settings []storage.PoolAutoscaler) []poolAutoscalingOption {
	var spec managedKubernetesClusterInput
	result := []poolAutoscalingOption{}
	if json.Unmarshal(raw, &spec) != nil {
		return result
	}
	members := []managedKubernetesClusterInput{spec}
	if spec.Mode == "multi" {
		members = spec.Members
	}
	for _, member := range members {
		name := ""
		if spec.Mode == "multi" {
			name = member.Name
		}
		for _, pool := range member.ApplicationPools {
			available := 12 - member.ControlPlanes - member.ManagementPool.Count
			for _, other := range member.ApplicationPools {
				if other.Name == pool.Name {
					continue
				}
				maximum := other.Count
				for _, a := range settings {
					if a.Member == name && a.Pool == other.Name && a.Enabled {
						maximum = a.MaxNodes
					}
				}
				available -= maximum
			}
			result = append(result, poolAutoscalingOption{Member: name, Pool: pool.Name, Count: pool.Count, Maximum: max(1, available)})
		}
	}
	return result
}
