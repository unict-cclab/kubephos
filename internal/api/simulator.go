package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/catalog"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/gitsource"
	"kubephos.dev/kubephos/internal/placement"
	"kubephos.dev/kubephos/internal/workloadresources"
	controller "kubephos.dev/kubephos/plugins/autoscalers/controller/runtime"
	"kubephos.dev/kubephos/simulator"
)

const (
	simulatorPath = "/api/v1/administration/simulator/"
	hpaPluginID   = "io.kubephos.autoscaler.kubernetes.hpa"
	// The plugins of a calibration run, with the HPA.
	loadPluginID    = "io.kubephos.load.kubernetes.session"
	metricsPluginID = "io.kubephos.metrics.prometheus.collect"
	nodePoolLabel   = "kubephos.dev/pool"
	// workerRPS is what a load worker sends without slowing the requests down: the pages of the
	// site advise the same (LoadGeneratorAdvice.tsx).
	workerRPS = 150
	// calibrationCPURequest is for the services of a calibration that declare none, since the
	// HPA needs one: applications are deployed without by default.
	calibrationCPURequest = "100m"
)

// simulatorHandler serves the simulator, a beta, to administrators only.
func simulatorHandler(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if administrator(w, r) {
			http.StripPrefix(strings.TrimSuffix(simulatorPath, "/"), handler).ServeHTTP(w, r)
		}
	})
}

// simulatorHost is what KubePhos lends to the simulator.
type simulatorHost struct{ *Server }

var _ simulator.Host = simulatorHost{}

func (s simulatorHost) User(r *http.Request) string { return requestUser(r).ID }

func (s simulatorHost) Autoscalers(ctx context.Context) ([]simulator.Option, error) {
	strategies, err := s.store.ListCatalogStrategies(ctx)
	options := []simulator.Option{}
	for _, strategy := range strategies {
		if strategy.Kind != "autoscaler" || strategy.Status != domain.OperationSucceeded {
			continue
		}
		option := simulator.Option{ID: strategy.ID, Name: strategy.Name}
		switch {
		case strategy.PluginID == hpaPluginID:
			option.Type = "Horizontal Pod Autoscaler"
		case strategy.Source != nil:
			option.Type = "Git repository"
		default:
			option.Type = "Container image"
			option.Unavailable = "It runs from an image, which needs a real cluster."
		}
		options = append(options, option)
	}
	return options, err
}

// Prepare takes the default settings of the entry and, for a repository, the pinned commit
// or the latest one of the branch.
func (s simulatorHost) Prepare(ctx context.Context, id string) (autoscaler simulator.Autoscaler, commit string, err error) {
	strategy, err := s.store.GetCatalogStrategy(ctx, id)
	if err != nil {
		return autoscaler, "", errors.New("it is no longer in the Catalog")
	}
	if strategy.Source == nil {
		settings := simulator.HPA{CPUUtilization: 70, MinReplicas: 1, MaxReplicas: 10}
		if json.Unmarshal(strategy.DefaultConfiguration, &settings) != nil || !settings.Valid() {
			return autoscaler, "", errors.New("its default settings are invalid")
		}
		return simulator.Autoscaler{Name: strategy.Name, HPA: &settings}, "", nil
	}
	repository := gitsource.Repository{URL: strategy.Source.RepositoryURL}
	if strategy.SourceTokenID != "" {
		token, err := s.strategySourceToken(ctx, strategy)
		if err != nil {
			return autoscaler, "", errors.New("its access token could not be read")
		}
		repository.Token = token.Token
	}
	if commit = strategy.Source.Commit; commit == "" {
		if commit, err = repository.Resolve(ctx, strategy.Source.Branch); err != nil {
			return autoscaler, "", err
		}
	}
	directory, err := os.MkdirTemp("", "kubephos-simulation-")
	if err != nil {
		return autoscaler, "", err
	}
	defer os.RemoveAll(directory)
	if err := repository.Checkout(ctx, commit, directory); err != nil {
		return autoscaler, "", err
	}
	descriptor, err := autoscalersource.Read(directory)
	if err != nil {
		return autoscaler, "", err
	}
	files, err := simulator.ReadCode(directory, descriptor.Spec.Build.Context)
	if err != nil {
		return autoscaler, "", err
	}
	settings := struct {
		IntervalSeconds int    `json:"intervalSeconds"`
		MinReplicas     int    `json:"minReplicas"`
		MaxReplicas     int    `json:"maxReplicas"`
		Parameters      string `json:"parameters"`
	}{IntervalSeconds: descriptor.Spec.Defaults.IntervalSeconds}
	if json.Unmarshal(strategy.DefaultConfiguration, &settings) != nil || settings.IntervalSeconds < 5 {
		return autoscaler, "", errors.New("its default settings are invalid")
	}
	environment, err := controller.Environment(descriptor.ParameterDefaults(), settings.Parameters)
	if err != nil {
		return autoscaler, "", err
	}
	for name, value := range map[string]int{"KUBEPHOS_MIN_REPLICAS": settings.MinReplicas, "KUBEPHOS_MAX_REPLICAS": settings.MaxReplicas} {
		if value != 0 {
			environment[name] = fmt.Sprint(value)
		}
	}
	return simulator.Autoscaler{Name: strategy.Name, Files: files, Environment: environment, Interval: settings.IntervalSeconds}, commit, nil
}

func (s simulatorHost) Applications(ctx context.Context) ([]simulator.Entry, error) {
	catalogued, err := s.store.ListCatalogApplications(ctx)
	applications := []simulator.Entry{}
	for _, application := range catalogued {
		if application.Enabled {
			var descriptor catalog.Descriptor
			if err := json.Unmarshal(application.Descriptor, &descriptor); err != nil {
				return nil, err
			}
			applications = append(applications, simulator.Entry{ID: application.ID, Name: application.Name, NeedsIstio: needsIstio(application.ID), Recommended: recommendedResources(descriptor), Stateful: componentsWith(descriptor, "stateful")})
		}
	}
	return applications, err
}

// recommendedResources are those of the Catalog, by the name of the workload as in the runs.
func recommendedResources(descriptor catalog.Descriptor) map[string]simulator.Resources {
	millicores := func(text string) int { return int(math.Round(workloadresources.Amount(text) * 1000)) }
	mebibytes := func(text string) int { return int(math.Round(workloadresources.Amount(text) / (1 << 20))) }
	recommended := map[string]simulator.Resources{}
	for _, component := range descriptor.Spec.Interface.Components {
		if resources, ok := descriptor.Spec.RecommendedResources[component.ID]; ok {
			recommended[component.Workload.Name] = simulator.Resources{CPURequest: millicores(resources.CPURequest), CPULimit: millicores(resources.CPULimit), MemoryRequest: mebibytes(resources.MemoryRequest), MemoryLimit: mebibytes(resources.MemoryLimit)}
		}
	}
	return recommended
}

// componentsWith are the IDs of the components of an application that have a trait.
func componentsWith(descriptor catalog.Descriptor, trait string) []string {
	ids := []string{}
	for _, component := range descriptor.Spec.Interface.Components {
		if slices.Contains(component.Traits, trait) {
			ids = append(ids, component.ID)
		}
	}
	return ids
}

func (s simulatorHost) Clusters(ctx context.Context) ([]simulator.Cluster, error) {
	resources, err := s.store.ListManagedResources(ctx, "kubernetes-cluster")
	clusters := []simulator.Cluster{}
	for _, resource := range resources {
		if hardware, ok := simulatorHardware(resource); ok && resource.Status != "deleted" {
			clusters = append(clusters, simulator.Cluster{ID: resource.ID, Name: resource.Name, Ready: resource.Status == "ready", Hardware: hardware, NodePools: nodePoolNames(resource)})
		}
	}
	return clusters, err
}

// simulatorHardware is the size of the application nodes of a cluster. Multi-cluster
// environments cannot be simulated.
func simulatorHardware(resource domain.ManagedResource) (simulator.Hardware, bool) {
	var spec managedKubernetesClusterInput
	if json.Unmarshal(resource.Spec, &spec) != nil || len(spec.Members) > 0 {
		return simulator.Hardware{}, false
	}
	hardware := simulator.Hardware{}
	for _, pool := range spec.ApplicationPools {
		hardware.Nodes += pool.Count
		hardware.Cores += float64(pool.Count * pool.Capacity.Cores)
		hardware.MemoryGiB += float64(pool.Count*pool.Capacity.MemoryMiB) / 1024
	}
	return hardware, hardware.Cores > 0 && hardware.MemoryGiB > 0
}

// applicationPools are the node pools of a cluster that applications can run on.
func applicationPools(cluster domain.ManagedResource) []managedNodePoolInput {
	var spec managedKubernetesClusterInput
	if json.Unmarshal(cluster.Spec, &spec) != nil {
		return nil
	}
	return spec.ApplicationPools
}

func nodePoolNames(cluster domain.ManagedResource) []string {
	names := []string{}
	for _, pool := range applicationPools(cluster) {
		names = append(names, pool.Name)
	}
	return names
}

// RunData reads what the metrics collector kept for the simulator in a result.
func (s simulatorHost) RunData(ctx context.Context, artifactID string) (string, json.RawMessage, error) {
	artifact, err := s.store.GetArtifact(ctx, artifactID)
	if err != nil {
		return "", nil, err
	}
	raw, err := s.readArtifactPayload(ctx, artifact)
	if err != nil {
		return "", nil, err
	}
	var dataset struct {
		Spec struct {
			ApplicationRef string          `json:"applicationRef"`
			Calibration    json.RawMessage `json:"calibration"`
			Problem        string          `json:"calibrationProblem"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(raw, &dataset); err != nil {
		return "", nil, err
	}
	applicationID, err := catalog.ParseReference(dataset.Spec.ApplicationRef)
	if err == nil && dataset.Spec.Problem != "" {
		return applicationID, nil, simulator.Problem{Status: http.StatusUnprocessableEntity, Code: "no_calibration_data", Message: "The metrics collector could not measure it: " + dataset.Spec.Problem + "."}
	}
	if err != nil || len(dataset.Spec.Calibration) == 0 || string(dataset.Spec.Calibration) == "null" {
		return applicationID, nil, nil
	}
	if needsIstio(applicationID) {
		if err := s.checkIstio(ctx, artifactID, applicationID); err != nil {
			return applicationID, nil, err
		}
	}
	return applicationID, dataset.Spec.Calibration, nil
}

func (s simulatorHost) LatestConfiguration(ctx context.Context, clusterID, applicationID string) (simulator.LatestConfiguration, error) {
	cluster, err := s.store.GetManagedResource(ctx, clusterID)
	if err != nil {
		return simulator.LatestConfiguration{}, err
	}
	application, err := s.store.GetCatalogApplication(ctx, applicationID)
	if err != nil {
		return simulator.LatestConfiguration{}, err
	}
	configurations, err := s.store.ListExperimentConfigurationsVisibleToUser(ctx, "")
	if err != nil {
		return simulator.LatestConfiguration{}, err
	}
	name, definition := latestDefinition(configurations, cluster, application.Reference)
	return simulator.LatestConfiguration{Name: name, Placed: definition.ApplicationPlacement != nil}, nil
}

// StartCalibration runs experiments made only for the simulator, one after the other. Their
// configurations are not saved, so that they do not mix with those of the users.
func (s simulatorHost) StartCalibration(r *http.Request, runs simulator.CalibrationRuns) ([]string, error) {
	started := []string{}
	configurations, failure := s.calibrationConfigurations(r.Context(), runs)
	for _, configuration := range configurations {
		var experiment domain.Experiment
		if experiment, failure = s.queueExperiment(r.Context(), requestUser(r), configuration, experimentExecutionInput{Name: configuration.Name, Runs: 1}); failure != nil {
			break
		}
		started = append(started, experiment.ID)
	}
	if failure != nil {
		return started, simulator.Problem{Status: failure.status, Code: failure.code, Message: failure.message}
	}
	return started, nil
}

// calibrationConfigurations deploy the application as its latest configuration does, on the
// same cluster when there is one, or else with its defaults: its settings change how it
// performs. The resources and the nodes of the pods can be chosen instead. The load, the metrics and the autoscaler are those of the calibration, and only
// the CPU requests differ from a run to another.
func (s simulatorHost) calibrationConfigurations(ctx context.Context, runs simulator.CalibrationRuns) ([]domain.ExperimentConfiguration, *managedOperationFailure) {
	cluster, err := s.store.GetManagedResource(ctx, runs.Cluster.ID)
	if err != nil {
		return nil, &managedOperationFailure{status: http.StatusConflict, code: "cluster_not_ready", message: "The cluster must be ready."}
	}
	application, err := s.store.GetCatalogApplication(ctx, runs.ApplicationID)
	if err != nil {
		return nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_application", message: "Select an enabled application from the catalog."}
	}
	configurations, err := s.store.ListExperimentConfigurationsVisibleToUser(ctx, "")
	if err != nil {
		return nil, &managedOperationFailure{status: http.StatusInternalServerError, code: "database_error", message: "Could not read the experiment configurations."}
	}
	_, definition := latestDefinition(configurations, cluster, application.Reference)
	var descriptor catalog.Descriptor
	if err := json.Unmarshal(application.Descriptor, &descriptor); err != nil {
		return nil, &managedOperationFailure{status: http.StatusConflict, code: "invalid_application", message: "The description of " + application.Name + " is invalid."}
	}
	if runs.NodePool != nil {
		definition.ApplicationPlacement = poolPlacement(applicationPools(cluster), descriptor, *runs.NodePool, runs.StatefulNodePool)
	}
	if needsIstio(application.ID) {
		if failure := requireIstio(&definition, cluster, descriptor); failure != nil {
			return nil, failure
		}
	}
	if definition.Components, err = calibrationComponents(definition.Components, descriptor, runs); err != nil {
		return nil, &managedOperationFailure{status: http.StatusConflict, code: "invalid_application", message: application.Name + " cannot calibrate the simulator: " + err.Error() + "."}
	}
	if properties, _ := descriptor.Spec.ValuesSchema["properties"].(map[string]any); len(definition.ApplicationValues) == 0 && properties["packageResources"] != nil {
		definition.ApplicationValues = json.RawMessage(`{"packageResources":true}`) // The HPA needs CPU requests.
	}
	values := map[string]any{}
	if len(definition.ApplicationValues) > 0 && json.Unmarshal(definition.ApplicationValues, &values) != nil {
		return nil, &managedOperationFailure{status: http.StatusConflict, code: "invalid_application", message: "The latest settings of " + application.Name + " are invalid."}
	}
	if len(runs.Resources) > 0 {
		if err := setResources(values, descriptor, runs.Resources); err != nil {
			return nil, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_resources", message: err.Error()}
		}
	}
	usual, failure := s.buildApplicationPreviewWithValues(ctx, application, values)
	if failure != nil {
		return nil, failure
	}
	calibration := []domain.ExperimentConfiguration{}
	for _, share := range runs.CPURequests {
		name, suffix := []rune("Simulator calibration · "+cluster.Name+" · "+application.Name), ""
		if share != 1 {
			suffix = fmt.Sprintf(" · CPU requests at %.0f%%", 100*share)
		}
		changed, err := withCPURequests(values, usual, share)
		if err != nil {
			return nil, &managedOperationFailure{status: http.StatusConflict, code: "invalid_application", message: application.Name + " cannot calibrate the simulator: " + err.Error() + "."}
		}
		definition.ApplicationValues = marshalRaw(changed)
		configuration, failure := s.validatedExperimentConfiguration(ctx, experimentConfigurationInput{
			WorkspaceID: cluster.WorkspaceID, ClusterResourceID: cluster.ID, ApplicationRef: application.Reference, Definition: definition,
			Name:        string(name[:min(120-len([]rune(suffix)), len(name))]) + suffix,
			Description: "Started from the Simulator page, only to calibrate the simulator for this cluster.",
		})
		if failure != nil {
			return nil, failure
		}
		// The configuration is never saved, so its experiment must not refer to it.
		configuration.ID = ""
		calibration = append(calibration, configuration)
	}
	return calibration, nil
}

// setResources gives the pods only these resources, by workload, in the settings of an
// application.
func setResources(values map[string]any, descriptor catalog.Descriptor, services map[string]simulator.Resources) error {
	overrides, known := map[string]any{}, 0
	for _, component := range descriptor.Spec.Interface.Components {
		resources, ok := services[component.Workload.Name]
		if !ok {
			continue
		}
		known++
		override := map[string]any{"cpuRequest": fmt.Sprintf("%dm", resources.CPURequest), "memoryRequest": fmt.Sprintf("%dMi", resources.MemoryRequest)}
		if resources.CPULimit > 0 {
			override["cpuLimit"] = fmt.Sprintf("%dm", resources.CPULimit)
		}
		if resources.MemoryLimit > 0 {
			override["memoryLimit"] = fmt.Sprintf("%dMi", resources.MemoryLimit)
		}
		overrides[component.ID] = override
	}
	if known != len(services) {
		return errors.New("The resources name a service the application does not have.")
	}
	for _, field := range workloadresources.Fields {
		delete(values, field)
	}
	if _, ok := values["packageResources"]; ok {
		values["packageResources"] = false // Its limits would come back where there is none.
	}
	values["resourceOverrides"] = overrides
	return nil
}

// poolPlacement puts the pods on the nodes of a pool, or of any without a name, and the
// stateful services on those of another one, if any. The traffic entry points keep running on
// every application node.
func poolPlacement(pools []managedNodePoolInput, descriptor catalog.Descriptor, name, stateful string) *placement.ApplicationSettings {
	settings := placement.ApplicationSettings{Tolerations: poolTolerations(pools, name)}
	if name == "" {
		if len(settings.Tolerations) == 0 {
			return nil
		}
		return &settings
	}
	settings.NodeSelector = map[string]string{nodePoolLabel: name}
	settings.ServiceOverrides = map[string]placement.ServiceOverride{}
	if stateful != "" {
		for _, service := range componentsWith(descriptor, "stateful") {
			settings.ServiceOverrides[service] = placement.ServiceOverride{NodeSelectorMode: "custom", NodeSelector: map[string]string{nodePoolLabel: stateful}, TolerationsMode: "custom", Tolerations: poolTolerations(pools, stateful)}
		}
	}
	for _, service := range componentsWith(descriptor, "traffic-entrypoint") {
		settings.ServiceOverrides[service] = placement.ServiceOverride{NodeSelectorMode: "none", TolerationsMode: "custom", Tolerations: poolTolerations(pools, "")}
	}
	return &settings
}

// poolTolerations accept the taints of a pool, or of every pool without a name.
func poolTolerations(pools []managedNodePoolInput, name string) []placement.Toleration {
	var tolerations []placement.Toleration
	for _, pool := range pools {
		if name != "" && pool.Name != name {
			continue
		}
		for _, taint := range pool.Taints {
			toleration := placement.Toleration{Key: taint.Key, Operator: "Equal", Value: taint.Value, Effect: taint.Effect}
			if !slices.Contains(tolerations, toleration) {
				tolerations = append(tolerations, toleration)
			}
		}
	}
	return tolerations
}

// withCPURequests returns the settings of an application with the CPU requests of the services
// that scale multiplied by share, from calibrationCPURequest for those without any. Limits
// grow with the requests but never shrink, since a pod needs them to start.
func withCPURequests(values map[string]any, usual applicationPreview, share float64) (map[string]any, error) {
	services := map[string]string{}
	for _, workload := range usual.WorkloadTargets {
		if slices.Contains(workload.Traits, "scalable") {
			services[workload.Kind+"/"+workload.Name] = workload.ID
		}
	}
	saved, _ := values["resourceOverrides"].(map[string]any)
	overrides, scaled := map[string]any{}, 0
	maps.Copy(overrides, saved)
	for decoder := yaml.NewDecoder(strings.NewReader(usual.Content)); ; {
		var workload struct {
			Kind     string
			Metadata struct{ Name string }
			Spec     struct {
				Template struct {
					Spec struct {
						Containers []struct {
							Resources struct{ Requests, Limits struct{ CPU string } }
						}
					}
				}
			}
		}
		if err := decoder.Decode(&workload); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, errors.New("its manifest cannot be read")
		}
		service, scales := services[workload.Kind+"/"+workload.Metadata.Name]
		containers := workload.Spec.Template.Spec.Containers
		if !scales || len(containers) != 1 {
			continue // The settings of a service are those of all its containers.
		}
		scaled++
		limit := containers[0].Resources.Limits.CPU
		request := cmp.Or(containers[0].Resources.Requests.CPU, limit) // As Kubernetes does.
		if request != "" && share == 1 {
			continue
		}
		before, _ := saved[service].(map[string]any)
		override := maps.Clone(before)
		if override == nil {
			override = map[string]any{}
		}
		override["cpuRequest"] = workloadresources.ScaleCPU(cmp.Or(request, calibrationCPURequest), share)
		if limit != "" {
			override["cpuLimit"] = workloadresources.ScaleCPU(limit, max(1, share))
		}
		overrides[service] = override
	}
	if scaled == 0 {
		return nil, errors.New("it has no service that the HPA can scale")
	}
	changed := maps.Clone(values)
	if len(overrides) > 0 {
		changed["resourceOverrides"] = overrides
	}
	return changed, nil
}

// latestDefinition is how the application was last configured, on the cluster if it was ever
// used there, and the name of that configuration. They are empty when it never was.
func latestDefinition(configurations []domain.ExperimentConfiguration, cluster domain.ManagedResource, applicationRef string) (string, experimentConfigurationDefinitionInput) {
	var latest *domain.ExperimentConfiguration
	var definition experimentConfigurationDefinitionInput
	for index := range configurations {
		candidate := &configurations[index]
		if candidate.Kind == "suite" || candidate.ApplicationRef != applicationRef || candidate.WorkspaceID != cluster.WorkspaceID {
			continue
		}
		here, before := candidate.ClusterResourceID == cluster.ID, latest != nil && latest.ClusterResourceID == cluster.ID
		if latest != nil && (before && !here || before == here && !candidate.UpdatedAt.After(latest.UpdatedAt)) {
			continue
		}
		var found experimentConfigurationDefinitionInput
		if json.Unmarshal(candidate.Definition, &found) != nil || found.DestinationMode == "external" {
			continue
		}
		latest, definition = candidate, found
	}
	name := ""
	if latest != nil {
		name = latest.Name
		if latest.ClusterResourceID != cluster.ID {
			definition.ApplicationPlacement = nil // Its nodes are of another cluster.
		}
	}
	definition.TwoPhaseStart, definition.ManualStartScope, definition.FirstTrialPilot, definition.RestSecondsBetweenTrials = false, "", false, 0
	return name, definition
}

// calibrationComponents makes the autoscaler, the load and the metrics of a calibration. Of
// the components of a configuration it keeps the mix of the requests and which services scale.
func calibrationComponents(components []experimentConfigurationComponentInput, application catalog.Descriptor, runs simulator.CalibrationRuns) ([]experimentConfigurationComponentInput, error) {
	if len(application.Spec.Interface.LoadScenarios) == 0 {
		return nil, errors.New("it has no load scenario")
	}
	scaler := experimentConfigurationComponentInput{ID: "calibration-hpa", PluginID: hpaPluginID, Capability: "autoscaler.kubernetes.install",
		Configuration: marshalRaw(map[string]any{"cpuUtilization": runs.HPA.CPUUtilization, "minReplicas": runs.HPA.MinReplicas, "maxReplicas": runs.HPA.MaxReplicas, "targetOverrides": "{}"})}
	scenario, weights := application.Spec.Interface.LoadScenarios[0].ID, json.RawMessage(nil)
	for _, component := range components {
		switch {
		case component.Capability == "load.session.control":
			var used struct {
				ScenarioID  string          `json:"scenarioId"`
				TaskWeights json.RawMessage `json:"taskWeights"`
			}
			if json.Unmarshal(component.Configuration, &used) == nil && used.ScenarioID != "" {
				scenario, weights = used.ScenarioID, used.TaskWeights
			}
		case strings.HasPrefix(component.Capability, "autoscaler."):
			scaler.Targets = component.Targets
		}
	}
	high, steps := 0.0, []map[string]any{}
	for _, phase := range runs.Phases {
		high = max(high, phase.From, phase.To)
		if phase.From == phase.To {
			steps = append(steps, map[string]any{"type": "constant", "durationSeconds": 60 * phase.Minutes, "rps": phase.From})
		} else {
			steps = append(steps, map[string]any{"type": "exponential", "durationSeconds": 60 * phase.Minutes, "startRps": phase.From, "endRps": phase.To, "curve": 0})
		}
	}
	load := map[string]any{"scenarioId": scenario, "action": "start", "steps": steps, "warmupSeconds": 60, "drainSeconds": 30,
		"replicas": min(100, int(math.Ceil(high/workerRPS))), "maxUsers": 1000, "spawnRate": 50}
	if len(weights) > 0 && string(weights) != "null" {
		load["taskWeights"] = weights
	}
	return []experimentConfigurationComponentInput{
		scaler,
		{ID: "calibration-load", PluginID: loadPluginID, Capability: "load.session.control", Configuration: marshalRaw(load)},
		{ID: "calibration-metrics", PluginID: metricsPluginID, Capability: "metrics.timeseries.collect", Configuration: marshalRaw(map[string]any{"window": "1h", "resolution": "30s"})},
	}, nil
}
