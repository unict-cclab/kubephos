package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"kubephos.dev/kubephos/internal/catalog"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/managedcomponents"
	"kubephos.dev/kubephos/internal/workloadresources"
	"kubephos.dev/kubephos/simulator"
)

// The services of Online Boutique call each other over gRPC, which keeps its connections open:
// without Istio every caller stays on the pod it found first, new pods get no requests, and
// what a run measures would mislead the simulator. Only runs in which Istio spreads all those
// calls teach it something.

func needsIstio(applicationID string) bool { return applicationID == simulator.ReferenceApplication }

// istioSettings are those of the stage that deploys an application.
type istioSettings struct {
	DataPlane string          `json:"istioDataPlane"`
	Waypoint  map[string]any  `json:"istioWaypoint"`
	Injection *bool           `json:"istioInjection"`
	Overrides map[string]bool `json:"istioInjectionOverrides"`
}

// spreadsCalls tells whether Istio chooses a pod for every call between the services. The
// sidecar of the caller does it, or, in ambient mode, the waypoint in front of the called one.
func (settings istioSettings) spreadsCalls(application catalog.Descriptor) bool {
	waypoint, err := workloadresources.ParseWaypoint(settings.Waypoint)
	if err != nil {
		return false
	}
	has := func(all bool, overrides map[string]bool, id string) bool {
		if value, ok := overrides[id]; ok {
			return value
		}
		return all
	}
	components := application.Spec.Interface.Components
	for _, caller := range components {
		if slices.Contains(caller.Traits, "traffic-entrypoint") {
			continue // It calls over HTTP.
		}
		for _, called := range caller.Dependencies {
			if slices.ContainsFunc(components, func(component catalog.Component) bool {
				return component.ID == called && slices.Contains(component.Traits, "stateful")
			}) {
				continue // A database, with one pod.
			}
			if settings.DataPlane == "ambient" && !has(waypoint.AllServices, waypoint.ServiceOverrides, called) ||
				settings.DataPlane != "ambient" && !has(settings.Injection == nil || *settings.Injection, settings.Overrides, caller.ID) {
				return false
			}
		}
	}
	return true
}

// checkIstio returns a Problem when Istio did not spread the calls of the run of a result.
func (s simulatorHost) checkIstio(ctx context.Context, artifactID, applicationID string) error {
	pipeline, clusterID, err := s.store.GetResultPipeline(ctx, artifactID)
	if err != nil {
		return err
	}
	cluster, err := s.store.GetManagedResource(ctx, clusterID)
	if err != nil {
		return err
	}
	raw, err := s.store.GetCatalogApplicationDescriptor(ctx, applicationID)
	if err != nil {
		return err
	}
	var application catalog.Descriptor
	if err := json.Unmarshal(raw, &application); err != nil {
		return err
	}
	at := slices.IndexFunc(pipeline.Stages, func(stage domain.PipelineStage) bool { return stage.ID == "deploy" })
	var settings istioSettings
	if at >= 0 {
		if err := json.Unmarshal(pipeline.Stages[at].Spec, &settings); err != nil {
			return err
		}
	}
	if at < 0 || clusterNetworking(cluster) == "cilium" || !settings.spreadsCalls(application) {
		return simulator.Problem{Status: http.StatusUnprocessableEntity, Code: "without_istio", Message: application.Metadata.Name + " ran without Istio on all its gRPC calls, which then stay on the same pods."}
	}
	return nil
}

// requireIstio makes Istio spread the calls of a calibration. It keeps the settings that
// already do, and otherwise uses what the cluster has, sidecars first.
func requireIstio(definition *experimentConfigurationDefinitionInput, cluster domain.ManagedResource, application catalog.Descriptor) *managedOperationFailure {
	installed := clusterComponentSet(cluster)
	sidecar, ambient := installed[managedcomponents.IstioSidecar], installed[managedcomponents.IstioAmbient]
	if clusterNetworking(cluster) == "cilium" || !sidecar && !ambient {
		return &managedOperationFailure{status: http.StatusConflict, code: "component_unavailable", message: application.Metadata.Name + " calibrates the simulator only with Istio, which is not installed on cluster " + cluster.Name + "."}
	}
	settings := istioSettings{DataPlane: definition.IstioDataPlane, Waypoint: definition.IstioWaypoint, Injection: defaultIstioInjection(cluster, *definition), Overrides: definition.IstioInjectionOverrides}
	switch wasAmbient := definition.IstioDataPlane == "ambient"; {
	case settings.spreadsCalls(application):
	case wasAmbient && ambient:
		delete(definition.IstioWaypoint, "allServices")
		delete(definition.IstioWaypoint, "serviceOverrides")
	case sidecar:
		enabled := true
		definition.IstioDataPlane, definition.IstioWaypoint = "", nil
		definition.IstioInjection, definition.IstioInjectionOverrides = &enabled, nil
	default:
		definition.IstioDataPlane, definition.IstioWaypoint = "ambient", nil
		definition.IstioInjection, definition.IstioInjectionOverrides, definition.IstioProxyResources = nil, nil, nil
	}
	return nil
}
