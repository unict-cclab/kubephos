package api

import (
	"net/http"
)

// resizeInfrastructureService gives the VM of a ready service other CPU cores and memory.
// Proxmox applies them when the VM restarts, so the VM reboots once; its disk, address
// and access stay the same.
func (s *Server) resizeInfrastructureService(w http.ResponseWriter, r *http.Request) {
	resource, err := s.store.GetManagedResource(r.Context(), r.PathValue("id"))
	if err != nil || !infrastructureServiceKind(resource.Kind) {
		writeError(w, http.StatusNotFound, "not_found", "Infrastructure service not found.")
		return
	}
	var input struct {
		Cores     int `json:"cores"`
		MemoryMiB int `json:"memoryMiB"`
	}
	if err := decodeJSON(r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.Cores < 1 || input.Cores > 64 {
		writeError(w, http.StatusUnprocessableEntity, "invalid_cores", "CPU cores must be between 1 and 64.")
		return
	}
	if input.MemoryMiB < 512 || input.MemoryMiB > 131072 {
		writeError(w, http.StatusUnprocessableEntity, "invalid_memory", "Memory must be between 512 MiB and 128 GiB.")
		return
	}
	label := serviceLabels[resource.Kind]
	s.changeServiceMachine(w, r, resource, label, "Change the VM resources", func(machine *maintenanceMachine, saved *infrastructureServiceInput) *managedOperationFailure {
		if machine.Cores == input.Cores && machine.MemoryMiB == input.MemoryMiB {
			return &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "unchanged", message: "The " + label + " already has these resources."}
		}
		machine.Cores, machine.MemoryMiB = input.Cores, input.MemoryMiB
		saved.Cores, saved.MemoryMiB = input.Cores, input.MemoryMiB
		return nil
	})
}
