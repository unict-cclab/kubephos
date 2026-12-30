package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"time"
)

// Every cluster performs in its own way, so the simulator keeps a profile for each cluster
// and application. The first calibration is an experiment made for it, which an administrator
// starts from the page and which covers all the loads. Then every experiment of the users on
// that cluster refines the profile.

const (
	calibrationPoll = 20 * time.Second
	// calibrationRuns are the most runs a calibration can have; the latest ones always stay in
	// the profile, beside the experimentRuns latest runs of the users.
	calibrationRuns = 3
	experimentRuns  = 5
)

// calibrationPhases are the load of a calibration run, from its lowest (0) to its highest
// (1) rate: a slow climb shows how much CPU every load takes, and the jumps after a pause
// long enough for the HPA to scale down show what new pods cost.
var calibrationPhases = []Phase{{0, 0, 4}, {0, 1, 8}, {1, 1, 4}, {0, 0, 6}, {1, 1, 4}, {0, 0, 6}, {1, 1, 4}, {0, 0, 4}}

// calibrationHPA has room to add the pods that the highest load needs.
var calibrationHPA = HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 15}

// calibrationRequests are the CPU requests of the pods in each run, as a share of those the
// application is deployed with, or of a small one when it has none. The runs after the first
// give the same load to many small pods and to a few big ones: they tell what a pod costs from
// what the load does, and what an autoscaler that changes the requests will find.
var calibrationRequests = [calibrationRuns]float64{1, 0.5, 1.5}

// calibrationMinutes is how long the load of one run of a calibration lasts.
func calibrationMinutes() int {
	total := 0
	for _, phase := range calibrationPhases {
		total += phase.Minutes
	}
	return total
}

// watchRuns calibrates the simulator as the runs of the experiments end.
func (s *Service) watchRuns(ctx context.Context) {
	ticker := time.NewTicker(calibrationPoll)
	defer ticker.Stop()
	renewed := 0
	for {
		if reference, err := s.engine.Reference(ctx); err == nil && reference.Version != renewed {
			if err := s.renewOutdated(ctx, reference); err == nil {
				renewed = reference.Version
			} else if ctx.Err() == nil {
				slog.Warn("renew the profiles of the simulator", "error", err)
			}
		}
		if err := s.calibrate(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("calibrate the simulator", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// calibrate reads the results that ended since the last time and renews the profiles of
// their clusters.
func (s *Service) calibrate(ctx context.Context) error {
	unread, err := s.store.unreadRuns(ctx, 20)
	if err != nil || len(unread) == 0 {
		return err
	}
	if _, err := s.engine.Reference(ctx); err != nil {
		return nil // The results wait until the simulator is back.
	}
	type target struct{ cluster, application string }
	renew := map[target]run{}
	for _, run := range unread {
		applicationID, data, err := s.host.RunData(ctx, run.ArtifactID)
		reason := ""
		var misleading Problem
		switch {
		case errors.As(err, &misleading):
			reason = misleading.Message
		case err != nil:
			reason = "The result could not be read."
			slog.Warn("read a result for the simulator", "artifact", run.ArtifactID, "error", err)
		case data == nil:
			reason = "The metrics collector kept nothing for the simulator. The logs of the run say why."
		}
		if err := s.store.recordRun(ctx, run, applicationID, reason); err != nil {
			return err
		}
		if reason == "" {
			renew[target{run.ClusterID, applicationID}] = run
		}
	}
	for target, newest := range renew {
		if err := s.renewProfile(ctx, target.cluster, target.application); errors.Is(err, ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) {
			// The run is fine: it is read again when the simulator is back.
			if err := s.store.forgetRun(ctx, newest); err != nil {
				return err
			}
		} else if err != nil {
			if err := s.store.recordRun(ctx, newest, target.application, err.Error()); err != nil {
				return err
			}
		}
	}
	return nil
}

// renewOutdated makes again, from the runs KubePhos keeps, the profiles that an update of the
// simulator left behind. Those whose runs are gone stay outdated, until a new calibration.
func (s *Service) renewOutdated(ctx context.Context, reference Reference) error {
	profiles, err := s.store.profiles(ctx)
	if err != nil {
		return err
	}
	for _, profile := range profiles {
		if !reference.outdates(profile.Profile) {
			continue
		}
		err := s.renewProfile(ctx, profile.ClusterID, profile.ApplicationID)
		if errors.Is(err, ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return err
		}
		if err != nil {
			slog.Warn("renew a profile of the simulator", "cluster", profile.ClusterID, "application", profile.ApplicationID, "error", err)
		}
	}
	return nil
}

// outdates tells whether another version of the simulator made the profile.
func (r Reference) outdates(profile json.RawMessage) bool {
	var made struct {
		Version int `json:"version"`
	}
	return len(profile) > 0 && (json.Unmarshal(profile, &made) != nil || made.Version != r.Version)
}

func (s *Service) renewProfile(ctx context.Context, clusterID, applicationID string) error {
	runs, err := s.store.usableRuns(ctx, clusterID, applicationID, calibrationRuns, experimentRuns)
	if err != nil || len(runs) == 0 {
		return err // Without a first calibration, the runs wait for it.
	}
	data := []json.RawMessage{}
	for _, run := range runs {
		if _, raw, err := s.host.RunData(ctx, run.ArtifactID); err == nil && raw != nil {
			data = append(data, raw)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	profile, err := s.engine.Calibrate(ctx, data)
	if err != nil {
		return err
	}
	return s.store.saveProfile(context.WithoutCancel(ctx), clusterID, applicationID, profile)
}

// summary keeps what people read of a profile: its hardware, what the runs showed and how
// well they are predicted.
func summary(profile json.RawMessage) json.RawMessage {
	var read struct {
		Hardware    json.RawMessage `json:"hardware"`
		Coverage    json.RawMessage `json:"coverage"`
		Calibration json.RawMessage `json:"calibration"`
	}
	if len(profile) == 0 || json.Unmarshal(profile, &read) != nil {
		return nil
	}
	return raw(read)
}

// servicesOf are the services of a profile, nil when it cannot be read.
func servicesOf(profile json.RawMessage) Services {
	var read struct{ Services Services }
	if len(profile) == 0 || json.Unmarshal(profile, &read) != nil {
		return nil
	}
	return read.Services
}

// latestConfiguration tells the page what a calibration can start from.
func (s *Service) latestConfiguration(w http.ResponseWriter, r *http.Request) {
	latest, err := s.host.LatestConfiguration(r.Context(), r.URL.Query().Get("clusterId"), r.URL.Query().Get("applicationId"))
	if err != nil {
		fail(w, err, "Could not read the latest configuration.")
		return
	}
	reply(w, http.StatusOK, latest)
}

// calibrationInput is what the page asks for. The last three are as in CalibrationRuns.
type calibrationInput struct {
	ClusterID        string               `json:"clusterId"`
	ApplicationID    string               `json:"applicationId"`
	Low              float64              `json:"low"`
	High             float64              `json:"high"`
	Runs             int                  `json:"runs"`
	Resources        map[string]Resources `json:"resources"`
	NodePool         *string              `json:"nodePool"`
	StatefulNodePool string               `json:"statefulNodePool"`
}

// startCalibration runs, on the chosen cluster, an experiment made only to teach it to the
// simulator. The administrator agreed to it in the page.
func (s *Service) startCalibration(w http.ResponseWriter, r *http.Request) {
	var input calibrationInput
	if !decode(w, r, &input) {
		return
	}
	experimentIDs, err := s.queueCalibration(r, input)
	// Those queued before an error run anyway.
	for _, experimentID := range experimentIDs {
		if err := s.store.recordCalibration(r.Context(), input.ClusterID, input.ApplicationID, experimentID); err != nil {
			fail(w, err, "The calibration started, but the simulator will not learn from it. Cancel its runs under Runs and try again.")
			return
		}
	}
	if err != nil {
		fail(w, err, "Could not start the calibration.")
		return
	}
	reply(w, http.StatusAccepted, map[string][]string{"experimentIds": experimentIDs})
}

func (s *Service) queueCalibration(r *http.Request, input calibrationInput) ([]string, error) {
	low, high := input.Low, input.High
	if !(low >= 1 && high > low && high <= maxRPS) || input.Runs < 1 || input.Runs > calibrationRuns {
		return nil, refused(fmt.Sprintf("Choose a load whose highest rate is above the lowest, and from 1 to %d runs.", calibrationRuns))
	}
	if message := invalidResources(input.Resources); message != "" {
		return nil, refused(message)
	}
	cluster, err := s.cluster(r.Context(), input.ClusterID)
	if err != nil {
		return nil, err
	}
	if !cluster.Ready {
		return nil, Problem{http.StatusConflict, "cluster_not_ready", "The cluster must be ready."}
	}
	if input.NodePool != nil && *input.NodePool != "" && !slices.Contains(cluster.NodePools, *input.NodePool) {
		return nil, refused("Choose a node pool of the cluster.")
	}
	if stateful := input.StatefulNodePool; stateful != "" && (input.NodePool == nil || *input.NodePool == "" || *input.NodePool == stateful || !slices.Contains(cluster.NodePools, stateful)) {
		return nil, refused("Choose two different node pools of the cluster, one for the microservices and one for the stateful services.")
	}
	profile, err := s.store.profile(r.Context(), input.ClusterID, input.ApplicationID)
	if err != nil {
		return nil, err
	}
	if profile.calibrating() {
		return nil, Problem{http.StatusConflict, "calibration_running", "A calibration of this cluster is already running."}
	}
	calibration := CalibrationRuns{Cluster: cluster, ApplicationID: input.ApplicationID, HPA: calibrationHPA, CPURequests: calibrationRequests[:input.Runs], Resources: input.Resources, NodePool: input.NodePool, StatefulNodePool: input.StatefulNodePool}
	for _, phase := range calibrationPhases {
		calibration.Phases = append(calibration.Phases, Phase{From: math.Round(low + (high-low)*phase.From), To: math.Round(low + (high-low)*phase.To), Minutes: phase.Minutes})
	}
	return s.host.StartCalibration(r, calibration)
}

// calibrating tells whether a calibration run asked for from the page has not ended.
func (p Profile) calibrating() bool {
	return slices.Contains([]string{"queued", "initializing", "initialized", "running"}, p.ExperimentStatus)
}
