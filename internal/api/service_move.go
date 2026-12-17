package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/storage"
)

// movableServiceKinds are the services whose VM can move to another Proxmox server.
var movableServiceKinds = map[string]string{"harbor": "Harbor", "nfs": "NFS"}

var proxmoxNodeName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// moveInfrastructureService live-migrates the VM of a Harbor or NFS server to another
// Proxmox server. The service keeps running while it moves and is not reinstalled: its
// address, credentials and the clusters that use it stay the same.
func (s *Server) moveInfrastructureService(w http.ResponseWriter, r *http.Request) {
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || !infrastructureServiceKind(resource.Kind) {
		writeError(w, http.StatusNotFound, "not_found", "Infrastructure service not found.")
		return
	}
	label, movable := movableServiceKinds[resource.Kind]
	if !movable {
		writeError(w, http.StatusUnprocessableEntity, "move_unavailable", "Only Harbor and NFS servers can move to another Proxmox server.")
		return
	}
	label += " server"
	var input struct {
		Node string `json:"node"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	input.Node = strings.TrimSpace(input.Node)
	if !proxmoxNodeName.MatchString(input.Node) {
		writeError(w, http.StatusUnprocessableEntity, "invalid_node", "Select a valid Proxmox server.")
		return
	}
	s.changeServiceMachine(w, r, resource, label, "Move the VM to "+input.Node, func(machine *maintenanceMachine, saved *infrastructureServiceInput) *managedOperationFailure {
		if machine.Node == input.Node {
			return &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "already_there", message: fmt.Sprintf("The %s already runs on %s.", label, input.Node)}
		}
		machine.Node, saved.Node = input.Node, input.Node
		return nil
	})
}

// changeServiceMachine queues the lifecycle that brings the one VM of a ready service to
// what change plans for it. The installed service is reused as it is, so its address,
// credentials and the clusters that use it stay the same. A failed change leaves the
// service where it was, so it can be tried again.
func (s *Server) changeServiceMachine(w http.ResponseWriter, r *http.Request, resource domain.ManagedResource, label, title string, change func(*maintenanceMachine, *infrastructureServiceInput) *managedOperationFailure) {
	if resource.Status != "ready" && resource.Status != "maintenance-failed" {
		writeError(w, http.StatusConflict, "service_not_ready", "Only a ready "+label+" can change.")
		return
	}
	var saved infrastructureServiceInput
	if json.Unmarshal(resource.Spec, &saved) != nil {
		writeError(w, http.StatusConflict, "configuration_invalid", "The saved "+label+" configuration is invalid.")
		return
	}
	source, err := s.store.GetPipeline(r.Context(), resource.PipelineID)
	if err != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The "+label+" workflow is unavailable.")
		return
	}
	definition := source.Definition
	definition.Stages = append([]domain.PipelineStage(nil), source.Definition.Stages...)
	machine := -1
	for index, stage := range definition.Stages {
		if stage.ID == "machine" {
			machine = index
		}
	}
	var topology map[string]any
	if machine < 0 || json.Unmarshal(definition.Stages[machine].Spec, &topology) != nil {
		writeError(w, http.StatusConflict, "workflow_unavailable", "The machine configuration is invalid.")
		return
	}
	verified, failure := s.verifiedTopology(r.Context(), resource, "machine")
	if failure != nil {
		failure.write(w)
		return
	}
	if len(verified.machines) != 1 {
		writeError(w, http.StatusConflict, "topology_unavailable", "The "+label+" must have exactly one VM.")
		return
	}
	planned := append([]maintenanceMachine(nil), verified.machines...)
	if failure := change(&planned[0], &saved); failure != nil {
		failure.write(w)
		return
	}
	verified.reconcile(topology, planned)
	definition.Stages[machine].Spec, _ = json.Marshal(topology)
	definition.Stages[machine].Title = title
	validated, failure := s.validatedManagedPipeline(r.Context(), resource.WorkspaceID, definition)
	if failure != nil {
		failure.write(w)
		return
	}
	pipeline := domain.Pipeline{ID: id.New("pipe"), WorkspaceID: resource.WorkspaceID, Name: fmt.Sprintf("maintain-%s-%s", resource.ID, id.New("change")), Definition: validated.Definition, Resolution: validated.Resolution, Validation: validated.Validation, Hash: validated.Hash}
	desired, _ := json.Marshal(saved)
	// After a failed change the lifecycle continues from that change, whose service stage
	// is still the installed one.
	current := resource.PipelineRunID
	if resource.Status == "maintenance-failed" {
		current = resource.RecreationPipelineRunID
	}
	if err := s.store.CreateManagedServiceChange(r.Context(), resource.ID, current, desired, pipeline, pipelineRunForManagedPipeline(pipeline, "Maintain "+resource.Name)); err != nil {
		if errors.Is(err, storage.ErrConflict) {
			writeError(w, http.StatusConflict, "service_busy", "The "+label+" is already changing.")
		} else {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not queue the change.")
		}
		return
	}
	updated, err := s.store.GetManagedResource(r.Context(), resource.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the changing "+label+".")
		return
	}
	writeJSON(w, http.StatusAccepted, updated)
}
