package applicationdeployer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"net/url"

	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/placement"
	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/internal/podscheduling"
	"kubephos.dev/kubephos/internal/workloadresources"
)

const (
	pluginID         = "io.kubephos.applications.kubernetes.deploy"
	artifactAPI      = "artifacts.kubephos.dev/v1alpha1"
	ownershipKey     = "kubephos.dev/ownership-marker"
	maxManifestBytes = 10 * 1024 * 1024
)

type Plugin struct {
	Runner            commandRunner
	StabilityChecks   int
	StabilityInterval time.Duration
	BootstrapSettle   time.Duration
}

type Invocation struct {
	Input json.RawMessage `json:"input"`
}

type Spec struct {
	PlacementControlName            string                         `json:"placementControlName,omitempty"`
	IstioProxyResources             map[string]any                 `json:"istioProxyResources,omitempty"`
	ApplicationPlacement            *placement.ApplicationSettings `json:"applicationPlacement,omitempty"`
	NamespacePolicy                 string                         `json:"namespacePolicy,omitempty"`
	ApplicationNamespace            string                         `json:"applicationNamespace,omitempty"`
	IstioInjection                  *bool                          `json:"istioInjection,omitempty"`
	IstioInjectionOverrides         map[string]bool                `json:"istioInjectionOverrides,omitempty"`
	IstioDataPlane                  string                         `json:"istioDataPlane,omitempty"`
	IstioWaypoint                   map[string]any                 `json:"istioWaypoint,omitempty"`
	ClusterConnectionRef            string                         `json:"clusterConnectionRef"`
	ManifestSetRef                  string                         `json:"manifestSetRef"`
	WorkloadTargetsRef              string                         `json:"workloadTargetsRef"`
	ServiceEndpointsRef             string                         `json:"serviceEndpointsRef"`
	Mode                            string                         `json:"mode,omitempty"`
	SchedulerName                   string                         `json:"schedulerName,omitempty"`
	SchedulerInclude                []string                       `json:"schedulerInclude,omitempty"`
	SchedulerExclude                []string                       `json:"schedulerExclude,omitempty"`
	PodDisruptionBudgetMinAvailable int                            `json:"podDisruptionBudgetMinAvailable,omitempty"`
	ControlNamespace                bool                           `json:"controlNamespace,omitempty"`
}

type stepInput struct {
	Spec
	Marker           string `json:"marker"`
	Namespace        string `json:"namespace"`
	ControlNamespace string `json:"controlNamespaceName,omitempty"`
}

type clusterConnection struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"metadata"`
	Spec struct {
		Networking   string `json:"networking,omitempty"`
		Distribution string `json:"distribution"`
		Server       string `json:"server"`
		Kubeconfig   string `json:"kubeconfig"`
	} `json:"spec"`
}

type manifestSet struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		ApplicationRef string `json:"applicationRef"`
		Digest         string `json:"digest"`
	} `json:"metadata"`
	Spec struct {
		Renderer string `json:"renderer"`
		Content  string `json:"content"`
		Source   struct {
			Type       string `json:"type"`
			Repository string `json:"repository"`
			Revision   string `json:"revision"`
			Path       string `json:"path"`
			Entrypoint string `json:"entrypoint"`
		} `json:"source"`
	} `json:"spec"`
}

type workloadTarget struct {
	ID         string            `json:"id"`
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Name       string            `json:"name"`
	Selector   map[string]string `json:"selector"`
	Traits     []string          `json:"traits"`
	NodeName   string            `json:"nodeName,omitempty"`
	NodeZone   string            `json:"nodeZone,omitempty"`
}

type serviceEndpoint struct {
	ID        string `json:"id"`
	Component string `json:"component"`
	Service   string `json:"service"`
	Port      int    `json:"port"`
	Protocol  string `json:"protocol"`
	Path      string `json:"path,omitempty"`
}

type applicationDeployment struct {
	APIVersion string                        `json:"apiVersion"`
	Kind       string                        `json:"kind"`
	Metadata   applicationDeploymentMetadata `json:"metadata"`
	Spec       applicationDeploymentSpec     `json:"spec"`
}

type applicationDeploymentMetadata struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	OwnershipMarker string `json:"ownershipMarker"`
}

type controlMetricsScope struct {
	PodScheduling bool      `json:"podScheduling,omitempty"`
	StartedAt     time.Time `json:"startedAt"`
	SchedulerName string    `json:"schedulerName"`
	Namespace     string    `json:"namespace,omitempty"`
}

type applicationDeploymentSpec struct {
	NamespaceCreatedAt *time.Time           `json:"namespaceCreatedAt,omitempty"`
	ClusterName        string               `json:"clusterName,omitempty"`
	Networking         string               `json:"networking,omitempty"`
	ControlMetrics     *controlMetricsScope `json:"controlMetrics,omitempty"`
	ApplicationRef     string               `json:"applicationRef"`
	Prepared           bool                 `json:"prepared,omitempty"`
	ClusterServer      string               `json:"clusterServer"`
	Namespace          string               `json:"namespace"`
	ControlNamespace   string               `json:"controlNamespace,omitempty"`
	ManifestDigest     string               `json:"manifestDigest"`
	Workloads          []workloadTarget     `json:"workloads"`
	Endpoints          []serviceEndpoint    `json:"endpoints"`
}

type result struct {
	ApplicationDeployment applicationDeployment `json:"applicationDeployment"`
}

type commandRunner interface {
	Run(context.Context, string, []byte, ...string) (string, error)
}

func (Plugin) Manifest() plugins.Manifest {
	return plugins.Manifest{
		ID: pluginID, Name: "Kubernetes application deployer", Version: "0.13.0",
		Description:     "Deploys any validated application package into an isolated Kubernetes namespace and prepares shared experiment control resources when requested.",
		Schema:          json.RawMessage(`{"type":"object","additionalProperties":false,"required":["clusterConnectionRef","manifestSetRef","workloadTargetsRef","serviceEndpointsRef"],"properties":{"clusterConnectionRef":{"type":"string","title":"Kubernetes cluster","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"ClusterConnection","x-kubephos-artifact-version":"v1alpha1"},"manifestSetRef":{"type":"string","title":"Application manifests","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"ManifestSet","x-kubephos-artifact-version":"v1alpha1"},"workloadTargetsRef":{"type":"string","title":"Application workloads","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"WorkloadTargets","x-kubephos-artifact-version":"v1alpha1"},"serviceEndpointsRef":{"type":"string","title":"Application endpoints","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"ServiceEndpoints","x-kubephos-artifact-version":"v1alpha1"},"mode":{"type":"string","enum":["prepare","deploy"]},"schedulerName":{"type":"string"},"schedulerInclude":{"type":"array","items":{"type":"string"}},"schedulerExclude":{"type":"array","items":{"type":"string"}},"podDisruptionBudgetMinAvailable":{"type":"integer","title":"Minimum available replicas","description":"PDB minAvailable generated for every deschedulable workload.","minimum":1,"maximum":20},"controlNamespace":{"type":"boolean","x-kubephos-hidden":true},"istioInjection":{"type":"boolean"},"istioInjectionOverrides":{"type":"object","additionalProperties":true},"istioDataPlane":{"type":"string","enum":["sidecar","ambient"]},"istioWaypoint":{"type":"object"},"applicationPlacement":{"type":"object"},"istioProxyResources":{"type":"object"},"placementControlName":{"type":"string","maxLength":63,"x-kubephos-hidden":true},"namespacePolicy":{"type":"string","enum":["create"],"x-kubephos-hidden":true},"applicationNamespace":{"type":"string","maxLength":63}}}`),
		ArtifactInputs:  []domain.ArtifactContract{{Type: "ClusterConnection", Version: "v1alpha1"}, {Type: "ManifestSet", Version: "v1alpha1"}, {Type: "WorkloadTargets", Version: "v1alpha1"}, {Type: "ServiceEndpoints", Version: "v1alpha1"}},
		ArtifactOutputs: []domain.ArtifactContract{{Type: "ApplicationDeployment", Version: "v1alpha1"}},
		Capabilities:    []string{"applications.kubernetes.deploy", "applications.kubernetes.preflight", "applications.kubernetes.cleanup", "lifecycle.cleanup", "lifecycle.cleanup.compatible"},
		Permissions:     []string{"cluster.admin"},
	}
}

func (Plugin) Validate(ctx context.Context, invocation Invocation) domain.ValidationReport {
	report := domain.ValidationReport{Valid: true, Issues: []domain.ValidationIssue{}, CheckedAt: time.Now().UTC()}
	if err := ctx.Err(); err != nil {
		return invalid(report, "$", err.Error())
	}
	var spec Spec
	if err := json.Unmarshal(invocation.Input, &spec); err != nil {
		return invalid(report, "$", "Configuration must be valid JSON.")
	}
	if err := ValidateApplicationNamespace(spec.ApplicationNamespace); err != nil {
		return invalid(report, "applicationNamespace", err.Error())
	}
	if len(spec.IstioInjectionOverrides) > 200 {
		return invalid(report, "istioInjectionOverrides", "At most 200 service overrides are supported.")
	}
	if err := validateProxyResourceFields(spec.IstioProxyResources); err != nil {
		return invalid(report, "istioProxyResources", err.Error())
	}
	if err := validateIstioDataPlane(spec); err != nil {
		return invalid(report, "istioDataPlane", err.Error())
	}
	if spec.PlacementControlName != "" && ((spec.PlacementControlName != "execution" && !validPlacementControlName(spec.PlacementControlName)) || spec.NamespacePolicy != "create") {
		return invalid(report, "placementControlName", "Application placement control is invalid.")
	}
	if err := placement.ValidateApplication(spec.ApplicationPlacement); err != nil {
		return invalid(report, "applicationPlacement", err.Error())
	}
	if spec.NamespacePolicy != "" && spec.NamespacePolicy != "create" {
		return invalid(report, "namespacePolicy", "Namespace policy is invalid.")
	}
	if spec.Mode != "" && spec.Mode != "prepare" && spec.Mode != "deploy" {
		return invalid(report, "mode", "Deployment mode is invalid.")
	}
	if spec.PodDisruptionBudgetMinAvailable < 0 || spec.PodDisruptionBudgetMinAvailable > 20 {
		return invalid(report, "podDisruptionBudgetMinAvailable", "Minimum available replicas must be between 1 and 20.")
	}
	references := []struct {
		path  string
		value string
	}{{"clusterConnectionRef", spec.ClusterConnectionRef}, {"manifestSetRef", spec.ManifestSetRef}, {"workloadTargetsRef", spec.WorkloadTargetsRef}, {"serviceEndpointsRef", spec.ServiceEndpointsRef}}
	seen := map[string]bool{}
	for _, reference := range references {
		if !strings.HasPrefix(reference.value, "art_") {
			return invalid(report, reference.path, "Select a verified artifact.")
		}
		if seen[reference.value] {
			return invalid(report, reference.path, "Each input must reference its own typed artifact.")
		}
		seen[reference.value] = true
	}
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "info", Message: "KubePhos will validate isolation, server-side admission, workload readiness and service endpoints before completing the deployment."})
	return report
}

func (Plugin) Plan(ctx context.Context, raw json.RawMessage) (domain.Plan, error) {
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	var spec Spec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return domain.Plan{}, err
	}
	if err := ValidateApplicationNamespace(spec.ApplicationNamespace); err != nil {
		return domain.Plan{}, err
	}
	marker := domain.RuntimeExecutionIDToken
	if spec.PlacementControlName == "execution" {
		spec.PlacementControlName = "kubephos-placement-" + marker
	}
	controlNamespace := ""
	if spec.ControlNamespace && (spec.Mode == "prepare" || spec.Mode == "deploy") {
		controlNamespace = "kubephos-control-" + marker
	}
	namespace := "kubephos-app-" + marker
	if spec.ApplicationNamespace != "" {
		namespace = spec.ApplicationNamespace
	}
	input, err := json.Marshal(stepInput{Spec: spec, Marker: marker, Namespace: namespace, ControlNamespace: controlNamespace})
	if err != nil {
		return domain.Plan{}, err
	}
	return domain.Plan{PluginID: pluginID, Steps: []domain.PlanStep{{
		ID: "deploy-application", Name: applicationStepName(spec.Mode), Input: input, Mutating: true,
		ArtifactInputs: []domain.ArtifactInput{
			{Name: "cluster-connection", Type: "ClusterConnection", Version: "v1alpha1", ArtifactID: spec.ClusterConnectionRef},
			{Name: "manifest-set", Type: "ManifestSet", Version: "v1alpha1", ArtifactID: spec.ManifestSetRef},
			{Name: "workload-targets", Type: "WorkloadTargets", Version: "v1alpha1", ArtifactID: spec.WorkloadTargetsRef},
			{Name: "service-endpoints", Type: "ServiceEndpoints", Version: "v1alpha1", ArtifactID: spec.ServiceEndpointsRef},
		},
		Outputs: []domain.ArtifactOutput{{Name: "application-deployment", Type: "ApplicationDeployment", Version: "v1alpha1", MediaType: "application/json", Source: "/applicationDeployment"}},
	}}}, nil
}

func applicationStepName(mode string) string {
	switch mode {
	case "prepare":
		return "Prepare isolated application namespace"
	case "deploy":
		return "Deploy and verify prepared application"
	default:
		return "Deploy and verify isolated application"
	}
}

func (plugin Plugin) Precheck(ctx context.Context, step domain.PlanStep, log plugins.Logger) (domain.HealthReport, error) {
	input, cluster, manifests, workloads, endpoints, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	if err := validateArtifacts(cluster, manifests, workloads, endpoints); err != nil {
		return unhealthy(err.Error(), "artifacts", "invalid"), nil
	}
	runner := plugin.runner()
	if err := log("info", "Validating Kubernetes API, isolation policy, admission and deployment ownership"); err != nil {
		return domain.HealthReport{}, err
	}
	if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "get", "--raw=/readyz"); err != nil {
		return unhealthy("Kubernetes API readiness check failed: "+err.Error(), "api", "unhealthy"), nil
	}
	authorized, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "auth", "can-i", "*", "*", "--all-namespaces")
	if err != nil || strings.TrimSpace(authorized) != "yes" {
		return unhealthy("The cluster connection does not have the required administrative permissions", "authorization", "denied"), nil
	}
	owned, err := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, input.Marker)
	if step.Cleanup {
		if input.NamespacePolicy == "create" && errors.Is(err, errNamespaceNotOwned) {
			return domain.HealthReport{Status: domain.HealthHealthy, Summary: "No namespace owned by this deployment remains", Checks: map[string]string{"ownership": "not-owned"}}, nil
		}
		if err != nil {
			return unhealthy(err.Error(), "ownership", "blocked"), nil
		}
		if input.Mode == "prepare" && input.ControlNamespace != "" {
			if _, controlErr := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.ControlNamespace, input.Marker); controlErr != nil {
				return unhealthy(controlErr.Error(), "controlNamespace", "blocked"), nil
			}
		}
		state := "absent"
		if owned {
			state = "verified"
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The isolated application namespace is safe to remove", Checks: map[string]string{"api": "ready", "authorization": "cluster-admin", "ownership": state}}, nil
	}
	if input.NamespacePolicy == "create" && (owned || errors.Is(err, errNamespaceNotOwned)) {
		return unhealthy("The namespace already exists on this cluster. Choose another namespace.", "namespace", "conflict"), nil
	}
	if err != nil && !(resetApplicationNamespace(input) && errors.Is(err, errNamespaceNotOwned)) {
		return unhealthy(err.Error(), "namespace", "conflict"), nil
	}
	if input.Mode == "deploy" && !owned {
		return unhealthy("The prepared application namespace is unavailable", "namespace", "missing"), nil
	}
	if input.Mode != "deploy" && owned && !resetApplicationNamespace(input) {
		return unhealthy("The generated application namespace already exists", "namespace", "conflict"), nil
	}
	if input.ControlNamespace != "" {
		controlOwned, controlErr := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.ControlNamespace, input.Marker)
		if controlErr != nil {
			return unhealthy(controlErr.Error(), "controlNamespace", "conflict"), nil
		}
		if input.Mode == "prepare" && controlOwned {
			return unhealthy("The generated experiment control namespace already exists", "controlNamespace", "conflict"), nil
		}
		if input.Mode == "deploy" && !controlOwned {
			return unhealthy("The prepared experiment control namespace is unavailable", "controlNamespace", "missing"), nil
		}
	}
	clusterScoped, err := clusterScopedKinds(ctx, runner, cluster.Spec.Kubeconfig)
	if err != nil {
		return unhealthy("Kubernetes API resource discovery failed: "+err.Error(), "discovery", "failed"), nil
	}
	if err := validateManifestIsolation([]byte(manifests.Spec.Content), clusterScoped); err != nil {
		return unhealthy(err.Error(), "isolation", "rejected"), nil
	}
	content, err := configureApplicationManifest(manifests.Spec.Content, workloads, input)
	if err != nil {
		return domain.HealthReport{}, err
	}
	runtimeManifest, effectiveWorkloads, endpoints, proxyNodes, err := prepareNetworkPackage(ctx, runner, cluster, content, workloads, endpoints, input.PodDisruptionBudgetMinAvailable)
	if err != nil {
		return unhealthy(err.Error(), "trafficEntrypoints", "rejected"), nil
	}
	if input.SchedulerName != "" {
		runtimeManifest, err = assignScheduler(runtimeManifest, effectiveWorkloads, input.SchedulerName, input.SchedulerInclude, input.SchedulerExclude)
		if err != nil {
			return unhealthy(err.Error(), "scheduler", "rejected"), nil
		}
	}
	if err := validateManifestIsolation([]byte(runtimeManifest), clusterScoped); err != nil {
		return unhealthy(err.Error(), "runtimeIsolation", "rejected"), nil
	}
	if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, []byte(runtimeManifest), "apply", "--dry-run=server", "--namespace", "default", "-f", "-"); err != nil {
		return unhealthy("Server-side manifest admission failed: "+err.Error(), "admission", "rejected"), nil
	}
	checks := map[string]string{"api": "ready", "authorization": "cluster-admin", "namespace": "available", "isolation": "verified", "admission": "accepted", "workloads": fmt.Sprint(len(effectiveWorkloads)), "endpoints": fmt.Sprint(len(endpoints))}
	if proxyNodes > 0 {
		checks["trafficProxies"] = fmt.Sprintf("%d application nodes", proxyNodes)
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The application passed every pre-deployment gate", Checks: checks}, nil
}

func (plugin Plugin) Execute(ctx context.Context, step domain.PlanStep, log plugins.Logger) (json.RawMessage, error) {
	input, cluster, manifests, workloads, endpoints, err := resolve(step)
	if err != nil {
		return nil, err
	}
	startedAt := time.Now().UTC()
	runner := plugin.runner()
	if resetApplicationNamespace(input) {
		if err := ValidateApplicationNamespace(input.ApplicationNamespace); err != nil {
			return nil, err
		}
		if err := log("warning", "Recreating application namespace "+input.Namespace); err != nil {
			return nil, err
		}
		if err := deleteNamespace(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, log, 10*time.Minute, 5*time.Second); err != nil {
			return nil, fmt.Errorf("reset application namespace: %w", err)
		}
	}

	if input.PlacementControlName != "" {
		control, readErr := readPlacementControl(ctx, runner, cluster.Spec.Kubeconfig, input.PlacementControlName)
		if readErr != nil {
			return nil, readErr
		}
		if control != nil {
			input.ApplicationPlacement = control.Settings
		}
	}
	content, err := configureApplicationManifest(manifests.Spec.Content, workloads, input)
	if err != nil {
		return nil, err
	}
	runtimeManifest, effectiveWorkloads, endpoints, proxyNodes, err := prepareNetworkPackage(ctx, runner, cluster, content, workloads, endpoints, input.PodDisruptionBudgetMinAvailable)
	if err != nil {
		return nil, err
	}
	if input.SchedulerName != "" {
		runtimeManifest, err = assignScheduler(runtimeManifest, effectiveWorkloads, input.SchedulerName, input.SchedulerInclude, input.SchedulerExclude)
		if err != nil {
			return nil, err
		}
	}
	ambient := input.IstioDataPlane == istioAmbient
	if ambient && cluster.Spec.Networking == "cilium" {
		return nil, errors.New("Istio ambient mode is not available on Cilium clusters, which do not run Istio.")
	}
	var waypoint workloadresources.Waypoint
	if ambient {
		if waypoint, err = workloadresources.ParseWaypoint(input.IstioWaypoint); err != nil {
			return nil, err
		}
	}
	namespaceLabels := map[string]string{"app.kubernetes.io/managed-by": "kubephos", "istio-injection": namespaceIstioInjection(input, cluster, endpoints), "kubephos.dev/monitored": "true", "kubephos.dev/application": input.Namespace}
	if ambient {
		ambientNamespaceLabels(namespaceLabels, waypoint.AllServices)
	}
	namespaceManifest, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": input.Namespace, "annotations": map[string]string{ownershipKey: input.Marker}, "labels": namespaceLabels}})
	namespaceAction := "apply"
	if input.NamespacePolicy == "create" {
		namespaceAction = "create"
	}
	if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, namespaceManifest, namespaceAction, "-f", "-"); err != nil {
		return nil, fmt.Errorf("create isolated namespace: %w", err)
	}
	if ambient {
		if err := log("info", waypointLogMessage(waypoint)); err != nil {
			return nil, err
		}
		if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, waypointManifest(input.Namespace, input.Marker, waypoint), "apply", "-f", "-"); err != nil {
			return nil, fmt.Errorf("create Istio ambient waypoint: %w", err)
		}
		if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "wait", "--for=condition=Programmed", "gateway/"+ambientWaypoint, "--namespace", input.Namespace, "--timeout=180s"); err != nil {
			return nil, fmt.Errorf("Istio ambient waypoint readiness: %w", err)
		}
		// A sized or placed waypoint is ready only when every replica runs with its settings
		// (a node selector no node satisfies shows up here, as replicas that never start).
		if !waypoint.DefaultDeployment() {
			if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "rollout", "status", "deployment/"+ambientWaypoint, "--namespace", input.Namespace, "--timeout=300s"); err != nil {
				return nil, fmt.Errorf("Istio ambient waypoint replicas: %w", err)
			}
		}
	}
	if input.PlacementControlName != "" {
		stop := followPlacement(ctx, runner, cluster.Spec.Kubeconfig, input, manifests.Spec.Content, workloads, log)
		defer stop()
	}
	var namespaceCreatedAt *time.Time
	if input.ApplicationNamespace != "" {
		rawCreated, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "get", "namespace", input.Namespace, "-o", "jsonpath={.metadata.creationTimestamp}")
		if err != nil {
			return nil, fmt.Errorf("verify application namespace creation time: %w", err)
		}
		created, err := time.Parse(time.RFC3339, strings.TrimSpace(rawCreated))
		if err != nil {
			return nil, errors.New("Could not verify application namespace creation time.")
		}
		namespaceCreatedAt = &created
	}
	if input.Mode == "prepare" && input.ControlNamespace != "" {
		controlManifest, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": input.ControlNamespace, "annotations": map[string]string{ownershipKey: input.Marker}, "labels": map[string]string{"app.kubernetes.io/managed-by": "kubephos", "istio-injection": "disabled", "kubephos.dev/monitored": "true", "kubephos.dev/role": "experiment-control"}}})
		if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, controlManifest, "apply", "-f", "-"); err != nil {
			return nil, fmt.Errorf("create shared experiment control namespace: %w", err)
		}
	}
	observeScheduling := false
	if input.Mode != "prepare" {
		var targets []podscheduling.Target
		for _, target := range effectiveWorkloads {
			if len(target.Selector) > 0 && (slices.Contains(target.Traits, "schedulable") || slices.Contains(target.Traits, "scalable")) {
				targets = append(targets, podscheduling.Target{Name: target.Name, Selector: target.Selector})
			}
		}
		if len(targets) > 0 {
			observer, err := podscheduling.Manifest(input.Namespace, input.Marker, targets)
			if err != nil {
				return nil, err
			}
			if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, observer, "apply", "--namespace", input.Namespace, "-f", "-"); err != nil {
				return nil, fmt.Errorf("start pod scheduling observer: %w", err)
			}
			if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "rollout", "status", "deployment/"+podscheduling.Name, "--namespace", input.Namespace, "--timeout=90s"); err != nil {
				return nil, fmt.Errorf("pod scheduling observer readiness: %w", err)
			}
			observeScheduling = true
		}
	}

	if input.Mode != "prepare" {
		message := "Applying the immutable manifest set to the isolated namespace"
		if proxyNodes > 0 {
			message = fmt.Sprintf("Creating one isolated traffic proxy on each of %d application nodes", proxyNodes)
		}
		if err := log("info", message); err != nil {
			return nil, err
		}
		if err := applyRuntimeManifest(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, runtimeManifest, effectiveWorkloads, log); err != nil {
			return nil, err
		}
	}
	if input.Mode != "prepare" {
		if err := verifyCiliumGateways(ctx, runner, cluster, input.Namespace, endpoints); err != nil {
			return nil, err
		}
	}
	var metricsScope *controlMetricsScope
	if input.Mode != "prepare" {
		scheduler := input.SchedulerName
		if scheduler == "" {
			scheduler = "default-scheduler"
		}
		metricsScope = &controlMetricsScope{PodScheduling: observeScheduling, StartedAt: startedAt, SchedulerName: scheduler, Namespace: input.ControlNamespace}
	}
	value := result{ApplicationDeployment: applicationDeployment{
		APIVersion: artifactAPI, Kind: "ApplicationDeployment",
		Metadata: applicationDeploymentMetadata{Name: input.Namespace, Version: "v1alpha1", OwnershipMarker: input.Marker},
		Spec:     applicationDeploymentSpec{NamespaceCreatedAt: namespaceCreatedAt, ClusterName: cluster.Metadata.Name, Networking: cluster.Spec.Networking, ControlMetrics: metricsScope, ApplicationRef: manifests.Metadata.ApplicationRef, Prepared: input.Mode == "prepare", ClusterServer: cluster.Spec.Server, Namespace: input.Namespace, ControlNamespace: input.ControlNamespace, ManifestDigest: manifests.Metadata.Digest, Workloads: effectiveWorkloads, Endpoints: endpoints},
	}}
	return json.Marshal(value)
}

func (plugin Plugin) Verify(ctx context.Context, step domain.PlanStep, raw json.RawMessage, log plugins.Logger) (domain.HealthReport, error) {
	input, cluster, manifests, workloads, endpoints, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	runner := plugin.runner()
	if step.Cleanup {
		if input.NamespacePolicy == "create" {
			_, ownershipErr := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, input.Marker)
			if errors.Is(ownershipErr, errNamespaceNotOwned) {
				return domain.HealthReport{Status: domain.HealthHealthy, Summary: "No namespace owned by this deployment remains", Checks: map[string]string{"ownership": "not-owned"}}, nil
			}
			if ownershipErr != nil {
				return domain.HealthReport{}, ownershipErr
			}
		}
		value, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "get", "namespace", input.Namespace, "--ignore-not-found", "-o", "name")
		if err != nil {
			return domain.HealthReport{}, err
		}
		if strings.TrimSpace(value) != "" {
			return unhealthy("The isolated application namespace remains after cleanup", "namespace", "present"), nil
		}
		if input.Mode == "prepare" && input.ControlNamespace != "" {
			control, controlErr := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "get", "namespace", input.ControlNamespace, "--ignore-not-found", "-o", "name")
			if controlErr != nil {
				return domain.HealthReport{}, controlErr
			}
			if strings.TrimSpace(control) != "" {
				return unhealthy("The shared experiment control namespace remains after cleanup", "controlNamespace", "present"), nil
			}
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The isolated application deployment was removed", Checks: map[string]string{"namespace": "absent"}}, nil
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil {
		return domain.HealthReport{}, err
	}
	content, err := configureApplicationManifest(manifests.Spec.Content, workloads, input)
	if err != nil {
		return domain.HealthReport{}, err
	}
	runtimeManifest, effectiveWorkloads, endpoints, proxyNodes, err := prepareNetworkPackage(ctx, runner, cluster, content, workloads, endpoints, input.PodDisruptionBudgetMinAvailable)
	if err != nil {
		return unhealthy(err.Error(), "trafficEntrypoints", "unhealthy"), nil
	}
	if err := validateResult(value, input, cluster, manifests, effectiveWorkloads, endpoints); err != nil {
		return unhealthy(err.Error(), "artifact", "invalid"), nil
	}
	owned, err := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, input.Marker)
	if err != nil || !owned {
		return unhealthy("The isolated namespace failed ownership verification", "ownership", "invalid"), nil
	}
	if input.ControlNamespace != "" {
		controlOwned, controlErr := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.ControlNamespace, input.Marker)
		if controlErr != nil || !controlOwned {
			return unhealthy("The shared experiment control namespace failed ownership verification", "controlNamespace", "invalid"), nil
		}
	}
	if input.Mode == "prepare" {
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The isolated application namespace is prepared", Checks: map[string]string{"namespace": input.Namespace, "ownership": "verified", "workloads": fmt.Sprint(len(effectiveWorkloads))}}, nil
	}
	if input.PlacementControlName != "" {
		stop := followPlacement(ctx, runner, cluster.Spec.Kubeconfig, input, manifests.Spec.Content, workloads, log)
		defer stop()
	}
	if err := log("info", fmt.Sprintf("Waiting for %d declared workloads in parallel", len(effectiveWorkloads))); err != nil {
		return domain.HealthReport{}, err
	}
	if err := plugin.verifyStableWorkloads(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, effectiveWorkloads, log); err != nil {
		return unhealthy(err.Error(), "workloads", "unhealthy"), nil
	}
	bootstrapped, err := verifyBootstrapJobs(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, runtimeManifest, input.PlacementControlName != "")
	if err != nil {
		return unhealthy(err.Error(), "bootstrap", "unhealthy"), nil
	}
	if bootstrapped {
		if err := plugin.settleBootstrap(ctx, log); err != nil {
			return domain.HealthReport{}, err
		}
	}
	if input.SchedulerName != "" {
		if err := verifySchedulerAssignments(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, effectiveWorkloads, input.SchedulerName, input.SchedulerInclude, input.SchedulerExclude); err != nil {
			return unhealthy(err.Error(), "scheduler", "unhealthy"), nil
		}
	}
	if err := verifyEndpoints(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, endpoints); err != nil {
		return unhealthy(err.Error(), "endpoints", "unhealthy"), nil
	}
	checks := map[string]string{"namespace": input.Namespace, "ownership": "verified", "workloads": fmt.Sprintf("%d ready", len(effectiveWorkloads)), "endpoints": fmt.Sprintf("%d ready", len(endpoints)), "manifest": "verified"}
	if proxyNodes > 0 {
		checks["trafficProxies"] = fmt.Sprintf("%d nodes covered", proxyNodes)
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The isolated application deployment is ready", Checks: checks}, nil
}

func (plugin Plugin) verifyStableWorkloads(ctx context.Context, runner commandRunner, kubeconfig, namespace string, workloads []workloadTarget, log plugins.Logger) error {
	checks := plugin.StabilityChecks
	if checks <= 0 {
		checks = 3
	}
	interval := plugin.StabilityInterval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	for check := 1; check <= checks; check++ {
		if err := verifyWorkloads(ctx, runner, kubeconfig, namespace, workloads, log); err != nil {
			return err
		}
		if check == checks {
			break
		}
		if err := log("info", fmt.Sprintf("Workload stability sample %d/%d passed", check, checks)); err != nil {
			return err
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return log("info", fmt.Sprintf("Workload stability window passed with %d samples", checks))
}

func (plugin Plugin) Cleanup(ctx context.Context, step domain.PlanStep, _ json.RawMessage, log plugins.Logger) error {
	input, cluster, _, _, _, err := resolve(step)
	if err != nil {
		return err
	}
	if input.PlacementControlName == "" && input.NamespacePolicy == "create" && validPlacementControlName("kubephos-placement-"+input.Marker) {
		input.PlacementControlName = "kubephos-placement-" + input.Marker
	}
	runner := plugin.runner()

	owned, err := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, input.Marker)
	if input.NamespacePolicy == "create" && errors.Is(err, errNamespaceNotOwned) {
		return log("info", "Leaving the namespace unchanged because it is not owned by this deployment")
	}
	if err != nil {
		return err
	}
	if input.PlacementControlName != "" {
		if control, readErr := readPlacementControl(ctx, runner, cluster.Spec.Kubeconfig, input.PlacementControlName); readErr != nil {
			return readErr
		} else if control != nil {
			if _, err := runner.Run(ctx, cluster.Spec.Kubeconfig, nil, "delete", "configmap", input.PlacementControlName, "-n", "default", "--ignore-not-found"); err != nil {
				return err
			}
		}
	}

	if owned {
		if err := log("warning", "Removing only the owned isolated application namespace"); err != nil {
			return err
		}
		if err = deleteNamespace(ctx, runner, cluster.Spec.Kubeconfig, input.Namespace, log, 10*time.Minute, 5*time.Second); err != nil {
			return err
		}
	}
	if input.Mode != "prepare" || input.ControlNamespace == "" {
		return nil
	}
	controlOwned, err := namespaceOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.ControlNamespace, input.Marker)
	if err != nil || !controlOwned {
		return err
	}
	if err := log("warning", "Removing the owned shared experiment control namespace"); err != nil {
		return err
	}
	err = deleteNamespace(ctx, runner, cluster.Spec.Kubeconfig, input.ControlNamespace, log, 10*time.Minute, 5*time.Second)
	return err
}

func resolve(step domain.PlanStep) (stepInput, clusterConnection, manifestSet, []workloadTarget, []serviceEndpoint, error) {
	var input stepInput
	if err := json.Unmarshal(step.Input, &input); err != nil {
		return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, err
	}
	if input.ApplicationNamespace != "" {
		if err := ValidateApplicationNamespace(input.ApplicationNamespace); err != nil {
			return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, err
		}
		if input.Namespace != input.ApplicationNamespace {
			return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, errors.New("Application namespace does not match the validated configuration.")
		}
	}
	values := step.ResolvedInputs
	clusterRaw, clusterOK := values["cluster-connection"]
	manifestRaw, manifestOK := values["manifest-set"]
	workloadsRaw, workloadsOK := values["workload-targets"]
	endpointsRaw, endpointsOK := values["service-endpoints"]
	if !clusterOK || !manifestOK || !workloadsOK || !endpointsOK {
		return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, errors.New("one or more verified application deployment inputs are unavailable")
	}
	var cluster clusterConnection
	var manifests manifestSet
	var workloads []workloadTarget
	var endpoints []serviceEndpoint
	if err := json.Unmarshal(clusterRaw.Value, &cluster); err != nil {
		return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, err
	}
	if err := json.Unmarshal(manifestRaw.Value, &manifests); err != nil {
		return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, err
	}
	if err := json.Unmarshal(workloadsRaw.Value, &workloads); err != nil {
		return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, err
	}
	if err := json.Unmarshal(endpointsRaw.Value, &endpoints); err != nil {
		return stepInput{}, clusterConnection{}, manifestSet{}, nil, nil, err
	}
	return input, cluster, manifests, workloads, endpoints, nil
}

func validateArtifacts(cluster clusterConnection, manifests manifestSet, workloads []workloadTarget, endpoints []serviceEndpoint) error {
	if cluster.APIVersion != artifactAPI || cluster.Kind != "ClusterConnection" || cluster.Metadata.Name == "" || cluster.Metadata.Version == "" || cluster.Spec.Distribution == "" {
		return errors.New("cluster connection identity is invalid")
	}
	server, err := url.Parse(cluster.Spec.Server)
	if err != nil || server.Scheme != "https" || server.Host == "" || server.Path != "" {
		return errors.New("cluster server must be a valid HTTPS endpoint")
	}
	if err := validateKubeconfig(cluster.Spec.Kubeconfig, cluster.Spec.Server); err != nil {
		return err
	}
	if manifests.APIVersion != artifactAPI || manifests.Kind != "ManifestSet" || manifests.Metadata.ApplicationRef == "" || manifests.Spec.Renderer != "plain-yaml" || manifests.Spec.Content == "" || len(manifests.Spec.Content) > maxManifestBytes {
		return errors.New("manifest set identity or renderer is invalid")
	}
	digest := sha256.Sum256([]byte(manifests.Spec.Content))
	if manifests.Metadata.Digest != "sha256:"+hex.EncodeToString(digest[:]) {
		return errors.New("manifest set digest is invalid")
	}
	if len(workloads) == 0 {
		return errors.New("at least one workload target is required")
	}
	componentIDs := map[string]bool{}
	for _, workload := range workloads {
		if workload.ID == "" || workload.APIVersion == "" || workload.Kind == "" || workload.Name == "" || len(workload.Selector) == 0 || componentIDs[workload.ID] {
			return errors.New("workload target interface is invalid")
		}
		componentIDs[workload.ID] = true
		for key, value := range workload.Selector {
			if key == "" || value == "" || strings.ContainsAny(key+value, "\n\r,=") {
				return errors.New("workload selector is invalid")
			}
		}
	}
	endpointIDs := map[string]bool{}
	for _, endpoint := range endpoints {
		if endpoint.ID == "" || endpointIDs[endpoint.ID] || !componentIDs[endpoint.Component] || endpoint.Service == "" || endpoint.Port < 1 || endpoint.Port > 65535 || (endpoint.Protocol != "http" && endpoint.Protocol != "https" && endpoint.Protocol != "grpc" && endpoint.Protocol != "tcp") {
			return errors.New("service endpoint interface is invalid")
		}
		endpointIDs[endpoint.ID] = true
	}
	return nil
}

func validateKubeconfig(value, server string) error {
	return kubeconfigutil.ValidateClientIdentity(value, server)
}

func clusterScopedKinds(ctx context.Context, runner commandRunner, kubeconfig string) (map[string]bool, error) {
	value, err := runner.Run(ctx, kubeconfig, nil, "api-resources", "--namespaced=false", "-o", "wide")
	if err != nil {
		return nil, err
	}
	result := map[string]bool{}
	for _, line := range strings.Split(value, "\n") {
		fields := strings.Fields(line)
		for index, field := range fields {
			if field == "false" && index+1 < len(fields) {
				result[fields[index+1]] = true
				break
			}
		}
	}
	if len(result) == 0 {
		return nil, errors.New("cluster-scoped API resource inventory is empty")
	}
	return result, nil
}

func validateManifestIsolation(value []byte, clusterScoped map[string]bool) error {
	decoder := yaml.NewDecoder(bytes.NewReader(value))
	resources := 0
	for {
		var resource struct {
			APIVersion string `yaml:"apiVersion"`
			Kind       string `yaml:"kind"`
			Metadata   struct {
				Name      string `yaml:"name"`
				Namespace string `yaml:"namespace"`
			} `yaml:"metadata"`
		}
		err := decoder.Decode(&resource)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("decode application manifest: %w", err)
		}
		if resource.APIVersion == "" && resource.Kind == "" && resource.Metadata.Name == "" {
			continue
		}
		resources++
		if resource.APIVersion == "" || resource.Kind == "" || resource.Metadata.Name == "" {
			return errors.New("every application manifest resource must have apiVersion, kind and metadata.name")
		}
		if resource.Metadata.Namespace != "" {
			return fmt.Errorf("resource %s/%s declares a namespace and cannot be isolated automatically", resource.Kind, resource.Metadata.Name)
		}
		if resource.Kind == "List" || strings.HasSuffix(resource.Kind, "List") {
			return fmt.Errorf("list resource %s/%s is not allowed in an isolated application package", resource.Kind, resource.Metadata.Name)
		}
		if clusterScoped[resource.Kind] {
			return fmt.Errorf("cluster-scoped resource %s/%s is not allowed in an isolated application package", resource.Kind, resource.Metadata.Name)
		}
	}
	if resources == 0 {
		return errors.New("application manifest does not contain resources")
	}
	return nil
}

func namespaceOwnership(ctx context.Context, runner commandRunner, kubeconfig, namespace, marker string) (bool, error) {
	value, err := runner.Run(ctx, kubeconfig, nil, "get", "namespace", namespace, "--ignore-not-found", "-o", "jsonpath={.metadata.annotations.kubephos\\.dev/ownership-marker}")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(value) == "" {
		return false, nil
	}
	if strings.TrimSpace(value) != marker {
		return false, errNamespaceNotOwned
	}
	return true, nil
}

func verifyWorkloads(ctx context.Context, runner commandRunner, kubeconfig, namespace string, workloads []workloadTarget, log plugins.Logger) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type workloadResult struct {
		err error
	}
	results := make(chan workloadResult, len(workloads))
	var group sync.WaitGroup
	for _, workload := range workloads {
		workload := workload
		group.Add(1)
		go func() {
			defer group.Done()
			resource := strings.ToLower(workload.Kind) + "/" + workload.Name
			if _, err := runner.Run(ctx, kubeconfig, nil, "get", resource, "-n", namespace, "-o", "name"); err != nil {
				results <- workloadResult{fmt.Errorf("declared workload %s is unavailable: %w", workload.ID, err)}
				return
			}
			selector := selectorValue(workload.Selector)
			if _, err := waitSelectedPodsReady(ctx, runner, kubeconfig, namespace, selector); err != nil {
				results <- workloadResult{fmt.Errorf("declared workload %s did not become ready: %w", workload.ID, err)}
				return
			}
			if workload.NodeName != "" {
				assigned, err := runner.Run(ctx, kubeconfig, nil, "get", "pods", "-n", namespace, "-l", selector, "-o", "json")
				if err != nil {
					results <- workloadResult{fmt.Errorf("read traffic entrypoint %s pod assignments: %w", workload.Name, err)}
					return
				}
				var pods struct {
					Items []struct {
						Spec struct {
							NodeName string `json:"nodeName"`
						} `json:"spec"`
					} `json:"items"`
				}
				if err := json.Unmarshal([]byte(assigned), &pods); err != nil {
					results <- workloadResult{fmt.Errorf("decode traffic entrypoint %s pod assignments: %w", workload.Name, err)}
					return
				}
				nodes := make([]string, 0, len(pods.Items))
				for _, pod := range pods.Items {
					nodes = append(nodes, pod.Spec.NodeName)
				}
				if len(nodes) != 1 || nodes[0] != workload.NodeName {
					results <- workloadResult{fmt.Errorf("traffic entrypoint %s is not uniquely pinned to node %s: observed assignments %q", workload.Name, workload.NodeName, nodes)}
					return
				}
			}
			results <- workloadResult{}
		}()
	}
	done := make(chan struct{})
	go func() {
		group.Wait()
		close(done)
	}()
	lastSnapshot := ""
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	scheduling := newSchedulingTracker()
	schedulingTicker := time.NewTicker(schedulingCheckInterval)
	defer schedulingTicker.Stop()
	for {
		select {
		case <-done:
			close(results)
			goto completed
		case <-schedulingTicker.C:
			pods, err := runner.Run(ctx, kubeconfig, nil, "get", "pods", "-n", namespace, "-o", "json")
			if err != nil {
				continue
			}
			pending, err := unschedulablePods(pods)
			if err != nil {
				continue
			}
			if err := scheduling.observe(pending, time.Now()); err != nil {
				if logErr := log("warning", "Stopping the readiness wait early: "+err.Error()); logErr != nil {
					return logErr
				}
				return workloadReadinessFailure(ctx, runner, kubeconfig, namespace, err)
			}
		case <-ticker.C:
			pods, err := runner.Run(ctx, kubeconfig, nil, "get", "pods", "-n", namespace, "-o", "json")
			if err != nil {
				if logErr := log("warning", "Workload readiness diagnostics failed: "+err.Error()); logErr != nil {
					return logErr
				}
				continue
			}
			snapshot, _, decodeErr := workloadReadinessSummary(pods)
			if decodeErr != nil {
				continue
			}
			if snapshot != lastSnapshot {
				if logErr := log("info", snapshot); logErr != nil {
					return logErr
				}
				lastSnapshot = snapshot
			}
		case <-ctx.Done():
			return workloadReadinessFailure(ctx, runner, kubeconfig, namespace, ctx.Err())
		}
	}

completed:
	if err := ctx.Err(); err != nil {
		return workloadReadinessFailure(ctx, runner, kubeconfig, namespace, err)
	}
	issues := []string{}
	for result := range results {
		if result.err != nil {
			issues = append(issues, result.err.Error())
		}
	}
	if len(issues) > 0 {
		sort.Strings(issues)
		return workloadReadinessFailure(ctx, runner, kubeconfig, namespace, errors.New(strings.Join(issues, "; ")))
	}
	return nil
}

// kubectl wait follows the pods selected at command start. A descheduler eviction
// can delete those pods while their controller creates healthy replacements.
func waitSelectedPodsReady(ctx context.Context, runner commandRunner, kubeconfig, namespace, selector string) (string, error) {
	return waitSelectedPodsCondition(ctx, runner, kubeconfig, namespace, selector, "Ready")
}

func waitSelectedPodsCondition(ctx context.Context, runner commandRunner, kubeconfig, namespace, selector, condition string) (string, error) {
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	deadline, _ := waitCtx.Deadline()
	for {
		if err := waitCtx.Err(); err != nil {
			return "", err
		}
		remaining := time.Until(deadline).Round(time.Millisecond)
		output, err := runner.Run(waitCtx, kubeconfig, nil, "wait", "--for=condition="+condition, "pod", "-n", namespace, "-l", selector, "--timeout="+remaining.String())
		if err == nil {
			return output, nil
		}
		// Controllers may not have created any pods yet, or a selected pod may
		// disappear during eviction. Retry these transitions within one deadline.
		message := output + " " + err.Error()
		missingPod := strings.Contains(message, "Error from server (NotFound): pods ") && strings.Contains(message, "not found")
		if !missingPod && !strings.HasSuffix(strings.TrimSpace(message), "error: no matching resources found") {
			return output, err
		}
		// The next wait selects the current pods instead of the evicted names.
		// Allow the controller time to create replacements, within the same budget.
		for {
			timer := time.NewTimer(time.Second)
			select {
			case <-waitCtx.Done():
				timer.Stop()
				return "", waitCtx.Err()
			case <-timer.C:
			}
			pods, listErr := runner.Run(waitCtx, kubeconfig, nil, "get", "pods", "-n", namespace, "-l", selector, "-o", "name")
			if listErr != nil {
				return "", listErr
			}
			if strings.TrimSpace(pods) != "" {
				break
			}
		}
	}
}

func verifyEndpoints(ctx context.Context, runner commandRunner, kubeconfig, namespace string, endpoints []serviceEndpoint) error {
	for _, endpoint := range endpoints {
		addresses, err := runner.Run(ctx, kubeconfig, nil, "get", "endpoints", endpoint.Service, "-n", namespace, "-o", "jsonpath={.subsets[*].addresses[*].ip}")
		if err != nil || strings.TrimSpace(addresses) == "" {
			return fmt.Errorf("service endpoint %s has no ready backend", endpoint.ID)
		}
		if endpoint.Protocol == "http" || endpoint.Protocol == "https" {
			path := endpoint.Path
			if path == "" {
				path = "/"
			}
			proxy := fmt.Sprintf("/api/v1/namespaces/%s/services/%s:%s:%d/proxy%s", namespace, endpoint.Protocol, endpoint.Service, endpoint.Port, path)
			if _, err := runner.Run(ctx, kubeconfig, nil, "get", "--raw="+proxy); err != nil {
				return fmt.Errorf("service endpoint %s health request failed: %w", endpoint.ID, err)
			}
		}
	}
	return nil
}

func selectorValue(selector map[string]string) string {
	keys := make([]string, 0, len(selector))
	for key := range selector {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	values := make([]string, 0, len(keys))
	for _, key := range keys {
		values = append(values, key+"="+selector[key])
	}
	return strings.Join(values, ",")
}

func validateResult(value result, input stepInput, cluster clusterConnection, manifests manifestSet, workloads []workloadTarget, endpoints []serviceEndpoint) error {
	deployment := value.ApplicationDeployment
	if deployment.APIVersion != artifactAPI || deployment.Kind != "ApplicationDeployment" || deployment.Metadata.Name != input.Namespace || deployment.Metadata.Version != "v1alpha1" || deployment.Metadata.OwnershipMarker != input.Marker || deployment.Spec.ApplicationRef != manifests.Metadata.ApplicationRef || deployment.Spec.Prepared != (input.Mode == "prepare") || deployment.Spec.ClusterServer != cluster.Spec.Server || deployment.Spec.Namespace != input.Namespace || deployment.Spec.ControlNamespace != input.ControlNamespace || deployment.Spec.ManifestDigest != manifests.Metadata.Digest || !reflect.DeepEqual(deployment.Spec.Workloads, workloads) || !reflect.DeepEqual(deployment.Spec.Endpoints, endpoints) {
		return errors.New("application deployment artifact does not match the validated plan")
	}
	return nil
}

func invalid(report domain.ValidationReport, path, message string) domain.ValidationReport {
	report.Valid = false
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "error", Path: path, Message: message})
	return report
}

func unhealthy(summary, key, value string) domain.HealthReport {
	return domain.HealthReport{Status: domain.HealthUnhealthy, Summary: summary, Checks: map[string]string{key: value}}
}

func (plugin Plugin) runner() commandRunner {
	if plugin.Runner != nil {
		return plugin.Runner
	}
	return localRunner{}
}

type localRunner struct{}

func (localRunner) Run(ctx context.Context, kubeconfig string, stdin []byte, args ...string) (string, error) {
	output, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, stdin, args...)
	message := strings.TrimSpace(string(output))
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("kubectl interrupted: %w", ctx.Err())
		}
		if message == "" {
			message = err.Error()
		}
		if len(message) > 2000 {
			message = message[:2000]
		}
		return "", fmt.Errorf("kubectl %s: %s", strings.Join(args, " "), message)
	}
	return message, nil
}

func nativeTCPEndpoints(endpoints []serviceEndpoint) bool {
	if len(endpoints) == 0 {
		return false
	}
	for _, endpoint := range endpoints {
		if endpoint.Protocol != "tcp" {
			return false
		}
	}
	return true
}

// bootstrapTimeout covers the longest deadline of the bootstrap Jobs of the Catalog.
const bootstrapTimeout = 15 * time.Minute

// Explicit bootstrap Jobs gate readiness after pods are running and before any load begins.
// It reports whether the application has any.
func verifyBootstrapJobs(ctx context.Context, runner commandRunner, kubeconfig, namespace, content string, followChanges ...bool) (bool, error) {
	resources, err := decodeManifestResources(content)
	if err != nil {
		return false, err
	}
	found := false
	for _, resource := range resources {
		if resource["kind"] != "Job" {
			continue
		}
		metadata, _ := resource["metadata"].(map[string]any)
		annotations, _ := metadata["annotations"].(map[string]any)
		if annotations["kubephos.dev/bootstrap"] != "true" {
			continue
		}
		found = true
		name, _ := metadata["name"].(string)
		var waitErr error
		if len(followChanges) > 0 && followChanges[0] {
			waitErr = waitBootstrapCompletion(ctx, runner, kubeconfig, namespace, name)
		} else {
			_, waitErr = runner.Run(ctx, kubeconfig, nil, "wait", "--for=condition=Complete", "job/"+name, "-n", namespace, "--timeout="+bootstrapTimeout.String())
		}
		if waitErr != nil {
			return found, fmt.Errorf("bootstrap Job %s failed: %w", name, waitErr)
		}
	}
	return found, nil
}

// settleBootstrap waits until the CPU spent on the bootstrap leaves the metrics, which
// cover up to the last minute: an autoscaler started now would scale on it.
func (plugin Plugin) settleBootstrap(ctx context.Context, log plugins.Logger) error {
	settle := plugin.BootstrapSettle
	if settle <= 0 {
		settle = time.Minute
	}
	if err := log("info", fmt.Sprintf("Bootstrap completed; waiting %s for its CPU usage to leave the metrics", settle)); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(settle):
		return nil
	}
}
