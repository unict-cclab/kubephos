package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/workflows"
)

// meshLatencyPipelineName changes the latency emulated between the clusters.
const meshLatencyPipelineName = "mesh-latency-"

// environmentLatency is the round trip time pods of different clusters should see. Pairs
// without a link keep the real network.
type environmentLatency struct {
	Links []clusterLatencyLink `json:"links"`
	// CrossConnectionRTTMilliseconds is the real round trip time between clusters on
	// different Proxmox connections: it is already there, so it is not added again.
	CrossConnectionRTTMilliseconds float64 `json:"crossConnectionRttMilliseconds,omitempty"`
}

type clusterLatencyLink struct {
	Clusters        []string `json:"clusters"`
	RTTMilliseconds float64  `json:"rttMilliseconds"`
}

// meshLatency returns what the mesh adds on each side of every link, half of the missing
// round trip time.
func meshLatency(latency *environmentLatency, members []managedKubernetesClusterInput) ([]map[string]any, error) {
	if latency == nil {
		return nil, nil
	}
	if latency.CrossConnectionRTTMilliseconds < 0 || latency.CrossConnectionRTTMilliseconds > 1000 {
		return nil, errors.New("The real latency between Proxmox connections must be between 0 and 1000 ms.")
	}
	connections := map[string]string{}
	for _, member := range members {
		connections[member.Name] = member.ConnectionID
	}
	seen := map[[2]string]bool{}
	result := []map[string]any{}
	for _, link := range latency.Links {
		if len(link.Clusters) != 2 || link.Clusters[0] == link.Clusters[1] {
			return nil, errors.New("Each latency needs two different clusters.")
		}
		pair := [2]string{link.Clusters[0], link.Clusters[1]}
		slices.Sort(pair[:])
		for _, name := range pair {
			if _, member := connections[name]; !member {
				return nil, fmt.Errorf("The environment has no cluster %s.", name)
			}
		}
		if seen[pair] {
			return nil, fmt.Errorf("The latency between %s and %s is given twice.", pair[0], pair[1])
		}
		seen[pair] = true
		if link.RTTMilliseconds < 0 || link.RTTMilliseconds > 10000 {
			return nil, fmt.Errorf("The latency between %s and %s must be between 0 and 10000 ms.", pair[0], pair[1])
		}
		missing := link.RTTMilliseconds
		if connections[pair[0]] != connections[pair[1]] {
			missing -= latency.CrossConnectionRTTMilliseconds
		}
		if delay := math.Round(missing/2*1000) / 1000; delay > 0 {
			result = append(result, map[string]any{"clusters": pair[:], "delayMilliseconds": delay})
		}
	}
	return result, nil
}

// withoutCluster drops the links of a cluster that leaves the environment.
func (latency *environmentLatency) withoutCluster(name string) *environmentLatency {
	if latency == nil {
		return nil
	}
	kept := *latency
	kept.Links = slices.DeleteFunc(slices.Clone(latency.Links), func(link clusterLatencyLink) bool { return slices.Contains(link.Clusters, name) })
	return &kept
}

// updateMultiClusterLatency changes the latency emulated between the clusters of a ready
// environment. The clusters are reused as they are; only the mesh stage runs again.
func (s *Server) updateMultiClusterLatency(w http.ResponseWriter, r *http.Request) {
	resource, saved, ok := s.readyMultiCluster(w, r)
	if !ok {
		return
	}
	var input environmentLatency
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	delays, err := meshLatency(&input, saved.Members)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_latency", err.Error())
		return
	}
	source, err := s.store.GetPipeline(r.Context(), resource.PipelineID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The cluster workflow is unavailable.")
		return
	}
	run, err := s.store.GetPipelineRun(r.Context(), resource.PipelineRunID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The cluster lifecycle is unavailable.")
		return
	}
	definition, err := withMeshLatency(source.Definition, delays)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", err.Error())
		return
	}
	pipeline, reused, failure := s.membershipPipeline(r, resource, run, definition, meshLatencyPipelineName)
	if failure != nil {
		failure.write(w)
		return
	}
	if pipeline.Hash, err = workflows.Fingerprint(pipeline.Definition, pipeline.Resolution); err != nil {
		writeError(w, http.StatusInternalServerError, "planning_failed", "Could not fingerprint the latency change.")
		return
	}
	desired := saved
	desired.Latency = &input
	desiredSpec, _ := json.Marshal(desired)
	lifecycle := pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name+": change latency")
	s.queueMembershipChange(w, r, resource, resource.PipelineRunID, desiredSpec, pipeline, lifecycle, reused, nil)
}

// withMeshLatency returns the environment workflow whose mesh adds the given delays.
func withMeshLatency(source domain.PipelineDefinition, delays []map[string]any) (domain.PipelineDefinition, error) {
	stages, mesh, spec, err := splitMeshStage(source)
	if err != nil {
		return domain.PipelineDefinition{}, err
	}
	delete(spec, "latency")
	if len(delays) > 0 {
		spec["latency"] = delays
	}
	mesh.Spec = marshalRaw(spec)
	return domain.PipelineDefinition{Stages: append(stages, mesh), Result: source.Result, MaxParallelStages: source.MaxParallelStages}, nil
}
