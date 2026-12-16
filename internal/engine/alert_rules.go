package engine

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/alerting"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/storage"
)

func (w *Worker) runAlertMonitor(ctx context.Context) {
	for ctx.Err() == nil {
		if err := w.evaluateAlerts(ctx); err != nil && ctx.Err() == nil {
			slog.Error("evaluate alert rules", "error", err)
		}
		if !notificationWait(ctx, 30*time.Second) {
			return
		}
	}
}
func (w *Worker) evaluateAlerts(ctx context.Context) error {
	targets := []alerting.Target{}
	status := func(c *domain.Connectivity) string {
		if c == nil || c.CheckedAt.IsZero() {
			return "checking"
		}
		if time.Since(c.CheckedAt) > 3*time.Minute {
			return "unknown"
		}
		return c.Status
	}
	connections, err := w.store.ListProviderConnections(ctx)
	if err != nil {
		return err
	}
	for _, c := range connections {
		if c.Provider == "proxmox" {
			targets = append(targets, alerting.Target{ID: c.ID, Kind: "proxmox-connection", Name: c.Name, Status: status(c.Connectivity)})
		}
	}
	for _, kind := range alerting.ResourceKinds[1:] {
		resources, err := w.store.ListManagedResources(ctx, kind)
		if err != nil {
			return err
		}
		for _, r := range resources {
			if r.Status == "ready" {
				targets = append(targets, alerting.Target{ID: r.ID, Kind: kind, Name: r.Name, Status: status(r.Connectivity)})
			}
		}
	}
	return w.store.ReconcileAlertRules(ctx, func(r storage.AlertRule) (alerting.Observation, error) {
		// Dispatch is deliberately separate from incident persistence and delivery.
		switch r.Condition.Type {
		case "availability":
			if r.Condition.Availability == nil {
				return alerting.Observation{}, nil
			}
			selected := []alerting.Target{}
			for _, t := range targets {
				for _, sel := range r.Selectors {
					if sel.Kind == t.Kind && (len(sel.IDs) == 0 || slices.Contains(sel.IDs, t.ID)) {
						selected = append(selected, t)
						break
					}
				}
			}
			observation := alerting.EvaluateAvailability(*r.Condition.Availability, selected)
			affected := []string{}
			count := 0
			for _, t := range selected {
				if slices.Contains(r.Condition.Availability.States, t.Status) {
					count++
					if len(affected) < 10 {
						affected = append(affected, fmt.Sprintf("%s: %s", t.Name, t.Status))
					}
				}
			}
			observation.Summary = fmt.Sprintf("%d of %d resources match the availability condition.", count, len(selected))
			if len(affected) > 0 {
				observation.Summary += "\n" + strings.Join(affected, "\n")
			}
			if count > len(affected) {
				observation.Summary += fmt.Sprintf("\n…and %d more.", count-len(affected))
			}
			return observation, nil
		default:
			return alerting.Observation{}, nil
		}
	})
}
