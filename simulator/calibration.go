package simulator

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"time"
)

// Every cluster performs in its own way, so the simulator keeps a profile for each cluster
// and application. It is calibrated from every experiment that ends, and when the data is
// not enough an administrator can run an experiment made to collect it.

const (
	calibrationPoll = 20 * time.Second
	// calibrationRuns are how many of the latest runs make a profile.
	calibrationRuns = 5
)

// calibrationPhases are the load of a calibration run, from its lowest (0) to its highest
// (1) rate: a slow climb shows how much CPU every load takes, and the jumps after a pause
// long enough for the HPA to scale down show what new pods cost.
var calibrationPhases = []Phase{{0, 0, 4}, {0, 1, 8}, {1, 1, 4}, {0, 0, 6}, {1, 1, 4}, {0, 0, 6}, {1, 1, 4}, {0, 0, 4}}

// calibrationMinutes is how long the load of a calibration run lasts.
func calibrationMinutes() int {
	total := 0
	for _, phase := range calibrationPhases {
		total += phase.Minutes
	}
	return total
}

// watchRuns calibrates the simulator from the experiments that end.
func (s *Service) watchRuns(ctx context.Context) {
	ticker := time.NewTicker(calibrationPoll)
	defer ticker.Stop()
	for {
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
		switch {
		case err != nil:
			reason = "The result could not be read."
			slog.Warn("read a result for the simulator", "artifact", run.ArtifactID, "error", err)
		case data == nil:
			reason = "The run has no calibration data."
		}
		if err := s.store.recordRun(ctx, run, applicationID, reason); err != nil {
			return err
		}
		if reason == "" {
			renew[target{run.ClusterID, applicationID}] = run
		}
	}
	for target, newest := range renew {
		if err := s.renewProfile(ctx, target.cluster, target.application); err != nil {
			if err := s.store.recordRun(ctx, newest, target.application, err.Error()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) renewProfile(ctx context.Context, clusterID, applicationID string) error {
	runs, err := s.store.usableRuns(ctx, clusterID, applicationID, calibrationRuns)
	if err != nil {
		return err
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

// startCalibration runs, on the chosen cluster, an experiment made to teach it to the
// simulator. The administrator agreed to it in the page.
func (s *Service) startCalibration(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ClusterID     string  `json:"clusterId"`
		ApplicationID string  `json:"applicationId"`
		Low           float64 `json:"low"`
		High          float64 `json:"high"`
		HPA           HPA     `json:"hpa"`
	}
	if !decode(w, r, &input) {
		return
	}
	experimentID, err := s.queueCalibration(r, input.ClusterID, input.ApplicationID, input.Low, input.High, input.HPA)
	if err != nil {
		fail(w, err, "Could not start the calibration run.")
		return
	}
	if err := s.store.followCalibration(r.Context(), input.ClusterID, input.ApplicationID, experimentID); err != nil {
		fail(w, err, "The calibration run started, but this page cannot follow it. Find it under Runs.")
		return
	}
	reply(w, http.StatusAccepted, map[string]string{"experimentId": experimentID})
}

func (s *Service) queueCalibration(r *http.Request, clusterID, applicationID string, low, high float64, hpa HPA) (string, error) {
	if !(low >= 1 && high > low && high <= maxRPS) || !hpa.Valid() {
		return "", refused("Choose a load whose highest rate is above the lowest, and a valid HPA.")
	}
	cluster, err := s.cluster(r.Context(), clusterID)
	if err != nil {
		return "", err
	}
	if !cluster.Ready {
		return "", Problem{http.StatusConflict, "cluster_not_ready", "The cluster must be ready."}
	}
	profile, err := s.store.profile(r.Context(), clusterID, applicationID)
	if err != nil {
		return "", err
	}
	if profile.calibrating() {
		return "", Problem{http.StatusConflict, "calibration_running", "A calibration of this cluster is already running."}
	}
	run := CalibrationRun{Cluster: cluster, ApplicationID: applicationID, HPA: hpa}
	for _, phase := range calibrationPhases {
		run.Phases = append(run.Phases, Phase{From: math.Round(low + (high-low)*phase.From), To: math.Round(low + (high-low)*phase.To), Minutes: phase.Minutes})
	}
	return s.host.StartCalibration(r, run)
}

// calibrating tells whether the calibration run asked for from the page has not ended.
func (p Profile) calibrating() bool {
	return slices.Contains([]string{"queued", "initializing", "initialized", "running"}, p.ExperimentStatus)
}
