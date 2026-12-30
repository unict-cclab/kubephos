package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// hoursLimit is a month.
	hoursLimit       = 30 * 24
	autoscalersLimit = 3
	// simulationsSaved are the latest ones that stay, beside those kept.
	simulationsSaved = 30
	nameLimit        = 80
	servicesLimit    = 500
	// comparisonName is the HPA every simulation is compared with, always first.
	comparisonName = "Kubernetes HPA"
)

// timeout is how long a simulation may take, which grows with the time it simulates.
func timeout(conditions Conditions) time.Duration {
	return 30*time.Minute + time.Duration(conditions.Hours)*30*time.Second
}

// settings are what a simulation was asked, kept with its result.
type settings struct {
	Conditions
	Autoscalers []Entry `json:"autoscalers"`
	// Cluster is empty in the first simulations. Calibration is what the simulator knew of
	// it then, null when it only knew its size.
	Cluster     Entry           `json:"cluster"`
	Application Entry           `json:"application"`
	Calibration json.RawMessage `json:"calibration,omitempty"`
}

func (s *Service) listSimulations(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.simulations(r.Context())
	if err != nil {
		fail(w, err, "Could not read the simulations.")
		return
	}
	reply(w, http.StatusOK, map[string]any{"items": items, "saved": simulationsSaved})
}

func (s *Service) getSimulation(w http.ResponseWriter, r *http.Request) {
	simulation, err := s.store.simulation(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err, "Could not read the simulation.")
		return
	}
	reply(w, http.StatusOK, simulation)
}

func (s *Service) startSimulation(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Conditions
		ClusterID     string   `json:"clusterId"`
		ApplicationID string   `json:"applicationId"`
		AutoscalerIDs []string `json:"autoscalerIds"`
	}
	if !decode(w, r, &input) {
		return
	}
	asked, world, err := s.checkSimulation(r.Context(), input.Conditions, input.ClusterID, input.ApplicationID, input.AutoscalerIDs)
	if err != nil {
		fail(w, err, "Could not check the simulation.")
		return
	}
	simulationID := newID()
	if err := s.store.start(r.Context(), simulationID, s.host.User(r), raw(asked)); err != nil {
		fail(w, err, "Could not start the simulation.")
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), timeout(input.Conditions))
	s.stops.Store(simulationID, stop)
	go func() {
		defer s.stops.Delete(simulationID)
		defer stop()
		s.run(ctx, simulationID, asked, world)
	}()
	reply(w, http.StatusAccepted, map[string]string{"id": simulationID})
}

// checkSimulation returns the settings of a simulation and what it imitates, or a Problem.
func (s *Service) checkSimulation(ctx context.Context, conditions Conditions, clusterID, applicationID string, autoscalerIDs []string) (settings, World, error) {
	asked := settings{Conditions: conditions}
	if message := invalid(conditions); message != "" {
		return asked, World{}, refused(message)
	}
	if len(autoscalerIDs) == 0 || len(autoscalerIDs) > autoscalersLimit {
		return asked, World{}, refused(fmt.Sprintf("Choose from 1 to %d autoscalers.", autoscalersLimit))
	}
	options, err := s.host.Autoscalers(ctx)
	if err != nil {
		return asked, World{}, err
	}
	for index, id := range autoscalerIDs {
		at := slices.IndexFunc(options, func(option Option) bool { return option.ID == id })
		if at < 0 || slices.Contains(autoscalerIDs[:index], id) {
			return asked, World{}, refused("Choose different autoscalers that are ready in the Catalog.")
		}
		if options[at].Unavailable != "" {
			return asked, World{}, refused(options[at].Name + " cannot be simulated. " + options[at].Unavailable)
		}
		asked.Autoscalers = append(asked.Autoscalers, Entry{ID: id, Name: options[at].Name})
	}
	applications, err := s.host.Applications(ctx)
	if err != nil {
		return asked, World{}, err
	}
	at := slices.IndexFunc(applications, func(application Entry) bool { return application.ID == applicationID })
	if at < 0 {
		return asked, World{}, refused("Choose an application of the Catalog.")
	}
	asked.Application = Entry{ID: applicationID, Name: applications[at].Name}
	var world World
	asked.Cluster, world, err = s.world(ctx, clusterID, asked.Application)
	asked.Calibration = summary(world.Profile)
	return asked, world, err
}

// world is what the simulator imitates: the profile of a cluster and an application, or the
// size of a cluster without runs, or whose profile is outdated, for the application it already knows.
func (s *Service) world(ctx context.Context, clusterID string, application Entry) (Entry, World, error) {
	cluster, err := s.cluster(ctx, clusterID)
	if err != nil {
		return Entry{}, World{}, err
	}
	entry := Entry{ID: cluster.ID, Name: cluster.Name}
	profile, err := s.store.profile(ctx, clusterID, application.ID)
	if err != nil {
		return entry, World{}, err
	}
	if len(profile.Profile) > 0 {
		reference, err := s.engine.Reference(ctx)
		if err != nil {
			return entry, World{}, Problem{http.StatusServiceUnavailable, "simulator_unavailable", err.Error()}
		}
		if !reference.outdates(profile.Profile) {
			return entry, World{Profile: profile.Profile}, nil
		}
	}
	if application.ID != ReferenceApplication {
		return entry, World{}, Problem{http.StatusConflict, "needs_calibration", fmt.Sprintf("The simulator does not know %s on %s yet. Run a calibration first.", application.Name, cluster.Name)}
	}
	return entry, World{Hardware: &cluster.Hardware}, nil
}

func (s *Service) cluster(ctx context.Context, clusterID string) (Cluster, error) {
	clusters, err := s.host.Clusters(ctx)
	if err != nil {
		return Cluster{}, err
	}
	at := slices.IndexFunc(clusters, func(cluster Cluster) bool { return cluster.ID == clusterID })
	if at < 0 {
		return Cluster{}, refused("Choose a cluster that can be simulated.")
	}
	return clusters[at], nil
}

func refused(message string) Problem {
	return Problem{http.StatusUnprocessableEntity, "invalid_simulation", message}
}

func invalid(conditions Conditions) string {
	load := conditions.Load
	switch {
	case !slices.Contains(shapes, load.Shape):
		return "Choose a load."
	case !(load.Low >= 1 && load.High >= load.Low && load.High <= maxRPS):
		return fmt.Sprintf("The load goes from 1 to %d requests per second, and its highest rate is not below the lowest.", maxRPS)
	case !(load.Period >= 2 && load.Period <= 24*60):
		return "The load repeats every 2 minutes to 24 hours."
	case !(load.Spike >= 1 && load.Spike <= load.Period):
		return "A spike lasts from 1 minute to the whole period."
	case conditions.Hours < 1 || conditions.Hours > hoursLimit:
		return "The simulation lasts from 1 hour to 30 days."
	case conditions.Trials < 1 || conditions.Trials > 20:
		return "Repeat the simulation from 1 to 20 times."
	case !conditions.HPA.Valid():
		return "The HPA to compare with needs a CPU target from 1 to 500% and from 1 to 1000 replicas."
	}
	return invalidResources(conditions.Resources)
}

// invalidResources says what is wrong with the resources of the services, if anything.
func invalidResources(services map[string]Resources) string {
	if len(services) > servicesLimit {
		return fmt.Sprintf("Set the resources of up to %d services.", servicesLimit)
	}
	for service, resources := range services {
		if !resources.Valid() {
			return service + " needs a CPU and a memory request, and limits that are not below them."
		}
	}
	return ""
}

// run simulates the autoscalers and records how it went. A panic would stop the whole
// server: it becomes a failure of the simulation.
func (s *Service) run(ctx context.Context, simulationID string, asked settings, world World) {
	var result Result
	err := func() (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("simulation panicked", "panic", recovered, "stack", string(debug.Stack()))
				err = errors.New("The simulation stopped because of an internal error.")
			}
		}()
		request := Request{Conditions: asked.Conditions, World: world, Autoscalers: []Autoscaler{{Name: comparisonName, HPA: &asked.HPA}}}
		for index, entry := range asked.Autoscalers {
			autoscaler, commit, err := s.host.Prepare(ctx, entry.ID)
			if err != nil {
				return fmt.Errorf("%s cannot be simulated: %w", entry.Name, err)
			}
			asked.Autoscalers[index].Commit = commit
			request.Autoscalers = append(request.Autoscalers, autoscaler)
		}
		percent := -1
		result, err = s.engine.Simulate(ctx, request, func(done float64, total int) {
			if now := int(100 * done / float64(total)); now != percent {
				percent = now
				if err := s.store.progress(ctx, simulationID, percent); err != nil {
					slog.Warn("record simulation progress", "simulation", simulationID, "error", err)
				}
			}
		})
		return err
	}()
	status, failure, outcome := "succeeded", "", json.RawMessage(nil)
	switch {
	case err == nil:
		outcome = raw(result)
	case errors.Is(ctx.Err(), context.Canceled):
		status = "stopped"
	case ctx.Err() != nil:
		status, failure = "failed", fmt.Sprintf("The simulation did not finish in %d minutes.", int(timeout(asked.Conditions).Minutes()))
	default:
		status, failure = "failed", err.Error()
	}
	if err := s.store.finish(context.WithoutCancel(ctx), simulationID, status, raw(asked), outcome, failure); err != nil {
		slog.Error("record simulation", "simulation", simulationID, "error", err)
	}
	if err := s.store.tidy(context.WithoutCancel(ctx), simulationsSaved); err != nil {
		slog.Warn("delete the oldest simulations", "error", err)
	}
}

func (s *Service) stopSimulation(w http.ResponseWriter, r *http.Request) {
	stop, running := s.stops.Load(r.PathValue("id"))
	if !running {
		fail(w, Problem{http.StatusConflict, "not_running", "The simulation is not running."}, "")
		return
	}
	stop.(context.CancelFunc)()
	w.WriteHeader(http.StatusNoContent)
}

// editSimulation names a simulation, or keeps it when newer ones push out the oldest.
func (s *Service) editSimulation(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name *string `json:"name"`
		Kept *bool   `json:"kept"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.Name != nil {
		if *input.Name = strings.TrimSpace(*input.Name); utf8.RuneCountInString(*input.Name) > nameLimit {
			fail(w, refused(fmt.Sprintf("The name can have up to %d characters.", nameLimit)), "")
			return
		}
	}
	if err := s.store.edit(r.Context(), r.PathValue("id"), input.Name, input.Kept); err != nil {
		fail(w, err, "Could not change the simulation.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteSimulations removes those named by the id parameters.
func (s *Service) deleteSimulations(w http.ResponseWriter, r *http.Request) {
	if err := s.store.delete(r.Context(), r.URL.Query()["id"]); err != nil {
		fail(w, err, "Could not delete the simulations.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func raw(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err) // Only plain structs get here.
	}
	return encoded
}
