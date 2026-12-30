package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ReferenceApplication, Online Boutique, is the one the simulator knows without any run.
const ReferenceApplication = "dev.kubephos.online-boutique"

// Service is the simulator inside KubePhos: its API, its records and its calibration.
type Service struct {
	host   Host
	engine Engine
	store  store
	// What stops each running simulation.
	stops sync.Map
}

// Start returns the simulator, which calibrates itself until the context ends.
func Start(ctx context.Context, pool *pgxpool.Pool, engine Engine, host Host) *Service {
	service := &Service{host: host, engine: engine, store: store{pool: pool}}
	if err := service.store.failInterrupted(ctx); err != nil {
		slog.Warn("mark interrupted simulations failed", "error", err)
	}
	go service.watchRuns(ctx)
	return service
}

// Handler is the API of the simulator. The caller lets only administrators reach it.
func (s *Service) Handler() http.Handler {
	router := http.NewServeMux()
	router.HandleFunc("GET /status", s.status)
	router.HandleFunc("GET /calibrations/latest-configuration", s.latestConfiguration)
	router.HandleFunc("POST /calibrations", s.startCalibration)
	router.HandleFunc("GET /simulations", s.listSimulations)
	router.HandleFunc("POST /simulations", s.startSimulation)
	router.HandleFunc("GET /simulations/{id}", s.getSimulation)
	router.HandleFunc("POST /simulations/{id}/stop", s.stopSimulation)
	router.HandleFunc("PATCH /simulations/{id}", s.editSimulation)
	router.HandleFunc("DELETE /simulations", s.deleteSimulations)
	return router
}

// status tells whether the simulator answers, which autoscalers of the Catalog it can try,
// and which clusters and applications it knows.
func (s *Service) status(w http.ResponseWriter, r *http.Request) {
	autoscalers, err := s.host.Autoscalers(r.Context())
	if err != nil {
		fail(w, err, "Could not read the Catalog.")
		return
	}
	applications, err := s.host.Applications(r.Context())
	if err != nil {
		fail(w, err, "Could not read the Catalog.")
		return
	}
	clusters, err := s.host.Clusters(r.Context())
	if err != nil {
		fail(w, err, "Could not read the clusters.")
		return
	}
	profiles, err := s.store.profiles(r.Context())
	if err != nil {
		fail(w, err, "Could not read the calibrations.")
		return
	}
	answer := map[string]any{"available": true, "autoscalers": autoscalers, "applications": applications, "clusters": clusters,
		"profiles": profiles, "referenceApplication": ReferenceApplication, "calibrationMinutes": calibrationMinutes(), "calibrationRuns": calibrationRuns}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	reference, err := s.engine.Reference(ctx)
	if err == nil {
		answer["reference"] = reference
	} else {
		answer["available"] = false
	}
	for index, profile := range profiles {
		if err == nil && reference.outdates(profile.Profile) {
			profiles[index].Profile, profiles[index].Outdated = nil, true
		} else {
			profiles[index].Profile, profiles[index].Services = summary(profile.Profile), servicesOf(profile.Profile)
		}
	}
	reply(w, http.StatusOK, answer)
}

// decode reads the JSON object of a request, or answers that it is invalid.
func decode(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		fail(w, Problem{http.StatusBadRequest, "invalid_request", "The request is invalid. Refresh the page and try again."}, "")
		return false
	}
	return true
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Warn("write response", "error", err)
	}
}

// fail answers with a Problem, or hides any other error behind the message.
func fail(w http.ResponseWriter, err error, message string) {
	var problem Problem
	if !errors.As(err, &problem) {
		slog.Error("simulator", "message", message, "error", err)
		problem = Problem{http.StatusInternalServerError, "simulator_error", message}
	}
	reply(w, problem.Status, map[string]string{"code": problem.Code, "message": problem.Message})
}
