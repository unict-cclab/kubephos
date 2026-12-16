// Package alerting contains condition validation and evaluation. Incident state and
// notification delivery are independent of the condition type.
package alerting

import (
	"errors"
	"slices"
)

var ResourceKinds = []string{"proxmox-connection", "kubernetes-cluster", "vm", "harbor", "nfs"}
var AvailabilityStates = []string{"unreachable", "unavailable", "access-denied", "unknown", "reachable"}

type Selector struct {
	Kind string `json:"kind"`
	// Empty IDs select every resource of this kind, including future resources.
	IDs []string `json:"ids"`
}
type Availability struct {
	States          []string `json:"states"`
	Match           string   `json:"match"`
	MinimumAffected int      `json:"minimumAffected"`
}
type Condition struct {
	Type         string        `json:"type"`
	ForSeconds   int           `json:"forSeconds"`
	Availability *Availability `json:"availability,omitempty"`
}
type Target struct{ ID, Kind, Name, Status string }

// Observation is shared by all condition evaluators, including future metric conditions.
// An unknown observation never resolves an active incident.
type Observation struct {
	Known, Matched bool
	Summary        string
}

func (c Condition) Validate() error {
	if c.ForSeconds < 0 || c.ForSeconds > 86400 {
		return errors.New("Condition duration must be between 0 and 86400 seconds.")
	}
	switch c.Type {
	case "availability":
		a := c.Availability
		if a == nil || len(a.States) == 0 || len(a.States) > len(AvailabilityStates) {
			return errors.New("Select at least one availability state.")
		}
		seen := map[string]bool{}
		for _, s := range a.States {
			if !slices.Contains(AvailabilityStates, s) || seen[s] {
				return errors.New("Availability states are invalid.")
			}
			seen[s] = true
		}
		if !slices.Contains([]string{"any", "all", "at-least"}, a.Match) {
			return errors.New("Select a resource threshold.")
		}
		if a.MinimumAffected < 1 || a.MinimumAffected > 10000 {
			return errors.New("Resource count must be between 1 and 10000.")
		}
	default:
		return errors.New("This alert condition is not supported.")
	}
	return nil
}

func EvaluateAvailability(c Availability, targets []Target) Observation {
	if len(targets) == 0 {
		return Observation{}
	}
	matched, unknown := 0, 0
	for _, t := range targets {
		if slices.Contains(c.States, t.Status) {
			matched++
		} else if t.Status == "checking" || t.Status == "unknown" {
			unknown++
		}
	}
	threshold := 1
	if c.Match == "all" {
		threshold = len(targets)
	} else if c.Match == "at-least" {
		threshold = c.MinimumAffected
	}
	return Observation{Known: matched >= threshold || matched+unknown < threshold, Matched: matched >= threshold}
}
