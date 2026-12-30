package api

import (
	"slices"
	"strings"

	"kubephos.dev/kubephos/internal/plugins"
)

// experimentCapabilities are what a component can add to an experiment, the same the page
// offers (experimentPlugins in ExperimentConfigurationsView.tsx).
var experimentCapabilities = []string{"scheduler.", "descheduler.", "autoscaler.", "chaos.", "load.", "metrics.", "monitoring."}

// experimentCapability keeps the other plugins out of the experiments, since anyone with a
// cluster can configure one: those of a provider, such as Proxmox, use the credentials of the
// administrators, and repositories are built only from the entries of the Catalog.
func experimentCapability(manifest plugins.Manifest, capability string) bool {
	return manifest.Provider == "" && capability != "autoscaler.source.build" &&
		slices.ContainsFunc(experimentCapabilities, func(prefix string) bool { return strings.HasPrefix(capability, prefix) })
}
