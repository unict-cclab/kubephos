package managedobservability

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/managedcomponents"
	"kubephos.dev/kubephos/internal/plugins"
)

const (
	pluginID        = "io.kubephos.observability.managed"
	artifactAPI     = "artifacts.kubephos.dev/v1alpha1"
	chartVersion    = "86.0.0"
	chartURL        = "https://github.com/prometheus-community/helm-charts/releases/download/kube-prometheus-stack-86.0.0/kube-prometheus-stack-86.0.0.tgz"
	chartDigest     = "aee1f7e4d82c484d9d9742c2f629a9e523bb9f23e6f5c4ac5f78128487fab41a"
	releaseName     = "kubephos-observability"
	namespace       = "kubephos-observability"
	ownershipKey    = "kubephos.dev/ownership-marker"
	grafanaUser     = "admin"
	grafanaPort     = managedcomponents.GrafanaPort
	prometheusPort  = managedcomponents.PrometheusPort
	monAgentVersion = managedcomponents.MonAgentVersion
	monAgentName    = "kubephos-mon-agent"
)

var managedCRDs = []string{
	"alertmanagerconfigs.monitoring.coreos.com",
	"alertmanagers.monitoring.coreos.com",
	"podmonitors.monitoring.coreos.com",
	"probes.monitoring.coreos.com",
	"prometheusagents.monitoring.coreos.com",
	"prometheuses.monitoring.coreos.com",
	"prometheusrules.monitoring.coreos.com",
	"scrapeconfigs.monitoring.coreos.com",
	"servicemonitors.monitoring.coreos.com",
	"thanosrulers.monitoring.coreos.com",
}

type Plugin struct {
	Runner  clusterRunner
	Fetcher chartFetcher
}

type Invocation struct {
	Input json.RawMessage `json:"input"`
}

type Spec struct {
	ClusterConnectionRef      string `json:"clusterConnectionRef"`
	StorageClassCapabilityRef string `json:"storageClassCapabilityRef"`
	ScrapeInterval            string `json:"scrapeInterval"`
	Retention                 string `json:"retention"`
	// HostMetricsTargets are exporters outside the cluster, such as the ones on the Proxmox hosts.
	HostMetricsTargets []string `json:"hostMetricsTargets,omitempty"`
}

type stepInput struct {
	Spec
	Marker string `json:"marker"`
}

type clusterConnection struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"metadata"`
	Spec struct {
		Distribution    string `json:"distribution"`
		Server          string `json:"server"`
		Kubeconfig      string `json:"kubeconfig"`
		RegistryHost    string `json:"registryHost"`
		RegistryProject string `json:"registryProject,omitempty"`
	} `json:"spec"`
}

type storageClassCapability struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"metadata"`
	Spec struct {
		ClusterServer        string `json:"clusterServer"`
		Provisioner          string `json:"provisioner"`
		DirectoryPermissions string `json:"directoryPermissions"`
		Expansion            bool   `json:"expansion"`
	} `json:"spec"`
}

type observabilityCapability struct {
	APIVersion string                          `json:"apiVersion"`
	Kind       string                          `json:"kind"`
	Metadata   observabilityCapabilityMetadata `json:"metadata"`
	Spec       observabilityCapabilitySpec     `json:"spec"`
}

type observabilityCapabilityMetadata struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type observabilityCapabilitySpec struct {
	ClusterServer  string            `json:"clusterServer"`
	Namespace      string            `json:"namespace"`
	ScrapeInterval string            `json:"scrapeInterval"`
	Retention      string            `json:"retention"`
	Endpoints      []serviceEndpoint `json:"endpoints"`
	MetricsAPI     string            `json:"metricsAPI"`
	MonAgent       managedAgent      `json:"monAgent"`
}

type managedAgent struct {
	Name                string `json:"name"`
	Version             string `json:"version"`
	Namespace           string `json:"namespace"`
	ScrapePeriodSeconds int    `json:"scrapePeriodSeconds"`
	PromQLRange         string `json:"promQLRange"`
	Status              string `json:"status"`
}

type serviceEndpoint struct {
	Name        string `json:"name"`
	ServiceName string `json:"serviceName"`
	Port        int    `json:"port"`
	NodePort    int    `json:"nodePort"`
	Scheme      string `json:"scheme"`
}

type serviceCredential struct {
	APIVersion string                    `json:"apiVersion"`
	Kind       string                    `json:"kind"`
	Metadata   serviceCredentialMetadata `json:"metadata"`
	Spec       serviceCredentialSpec     `json:"spec"`
}

type serviceCredentialMetadata struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

type serviceCredentialSpec struct {
	Namespace string `json:"namespace"`
	Service   string `json:"service"`
	Username  string `json:"username"`
	Password  string `json:"password"`
}

type result struct {
	ObservabilityCapability observabilityCapability `json:"observabilityCapability"`
	GrafanaCredential       serviceCredential       `json:"grafanaCredential"`
}

type serviceList struct {
	Items []struct {
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Spec struct {
			Type  string `json:"type"`
			Ports []struct {
				Name     string `json:"name"`
				Port     int    `json:"port"`
				NodePort int    `json:"nodePort"`
			} `json:"ports"`
		} `json:"spec"`
	} `json:"items"`
}

type podList struct {
	Items []struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		Status struct {
			Phase                 string            `json:"phase"`
			ContainerStatuses     []containerStatus `json:"containerStatuses"`
			InitContainerStatuses []containerStatus `json:"initContainerStatuses"`
			Conditions            []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"conditions"`
		} `json:"status"`
	} `json:"items"`
}

type nodeList struct {
	Items []struct {
		Metadata struct {
			Name        string            `json:"name"`
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	} `json:"items"`
}

type clusterRunner interface {
	Kubectl(context.Context, string, []byte, ...string) (string, error)
	Helm(context.Context, string, []byte, []byte, ...string) (string, error)
}

type chartFetcher interface {
	Fetch(context.Context) ([]byte, error)
}

func (Plugin) Manifest() plugins.Manifest {
	return plugins.Manifest{
		ID: pluginID, Name: "Managed observability", Version: "0.2.8",
		Description:     "Installs the release-managed metrics and dashboard profile on a Kubernetes cluster.",
		Schema:          json.RawMessage(`{"type":"object","additionalProperties":false,"required":["clusterConnectionRef","storageClassCapabilityRef","scrapeInterval","retention"],"properties":{"clusterConnectionRef":{"type":"string","title":"Kubernetes cluster","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"ClusterConnection","x-kubephos-artifact-version":"v1alpha1"},"storageClassCapabilityRef":{"type":"string","title":"Persistent storage","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"StorageClassCapability","x-kubephos-artifact-version":"v1alpha1"},"scrapeInterval":{"type":"string","title":"Metrics interval","enum":["5s","10s","15s","30s"],"default":"15s"},"retention":{"type":"string","title":"Metrics retention","enum":["1d","7d","15d"],"default":"7d"},"hostMetricsTargets":{"type":"array","title":"Host metrics targets","maxItems":64,"items":{"type":"string"}}}}`),
		ArtifactInputs:  []domain.ArtifactContract{{Type: "ClusterConnection", Version: "v1alpha1"}, {Type: "StorageClassCapability", Version: "v1alpha1"}},
		ArtifactOutputs: []domain.ArtifactContract{{Type: "ObservabilityCapability", Version: "v1alpha1"}, {Type: "ServiceCredential", Version: "v1alpha1"}},
		Capabilities:    []string{"observability.metrics.install", "observability.dashboards.install", "observability.preflight", "observability.cleanup", "lifecycle.cleanup", "lifecycle.cleanup.compatible"},
		Permissions:     []string{"cluster.admin", "network.http"},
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
	if !strings.HasPrefix(spec.ClusterConnectionRef, "art_") {
		return invalid(report, "clusterConnectionRef", "Select a verified Kubernetes connection.")
	}
	if !strings.HasPrefix(spec.StorageClassCapabilityRef, "art_") || spec.StorageClassCapabilityRef == spec.ClusterConnectionRef {
		return invalid(report, "storageClassCapabilityRef", "Select verified persistent storage for the same cluster.")
	}
	if !oneOf(spec.ScrapeInterval, "5s", "10s", "15s", "30s") {
		return invalid(report, "scrapeInterval", "Select a supported metrics interval.")
	}
	if !oneOf(spec.Retention, "1d", "7d", "15d") {
		return invalid(report, "retention", "Select a supported metrics retention.")
	}
	if _, err := managedcomponents.HostMetricsTargets(spec.HostMetricsTargets); err != nil {
		return invalid(report, "hostMetricsTargets", "Enter each host metrics target as host or host:port.")
	}
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "info", Message: fmt.Sprintf("KubePhos will install managed observability chart %s with persistent storage.", chartVersion)})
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
	marker, err := randomHex(16)
	if err != nil {
		return domain.Plan{}, err
	}
	input, err := json.Marshal(stepInput{Spec: spec, Marker: marker})
	if err != nil {
		return domain.Plan{}, err
	}
	return domain.Plan{PluginID: pluginID, Steps: []domain.PlanStep{{
		ID: "install-managed-observability", Name: "Install and verify managed observability", Input: input, Mutating: true,
		ArtifactInputs: []domain.ArtifactInput{
			{Name: "cluster-connection", Type: "ClusterConnection", Version: "v1alpha1", ArtifactID: spec.ClusterConnectionRef},
			{Name: "storage-class-capability", Type: "StorageClassCapability", Version: "v1alpha1", ArtifactID: spec.StorageClassCapabilityRef},
		},
		Outputs: []domain.ArtifactOutput{
			{Name: "observability-capability", Type: "ObservabilityCapability", Version: "v1alpha1", MediaType: "application/json", Source: "/observabilityCapability"},
			{Name: "grafana-credential", Type: "ServiceCredential", Version: "v1alpha1", MediaType: "application/json", Source: "/grafanaCredential", Sensitive: true},
		},
	}}}, nil
}

func (plugin Plugin) Precheck(ctx context.Context, step domain.PlanStep, log plugins.Logger) (domain.HealthReport, error) {
	input, cluster, storage, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	if err := validateArtifacts(cluster, storage, !step.Cleanup); err != nil {
		return unhealthy(err.Error(), "artifacts", "invalid"), nil
	}
	if err := log("info", "Validating Kubernetes API, permissions, persistent storage and managed resource ownership"); err != nil {
		return domain.HealthReport{}, err
	}
	runner := plugin.runner()
	if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "get", "--raw=/readyz"); err != nil {
		return unhealthy("Kubernetes API readiness check failed: "+err.Error(), "api", "unhealthy"), nil
	}
	authorized, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "auth", "can-i", "*", "*", "--all-namespaces")
	if err != nil || strings.TrimSpace(authorized) != "yes" {
		return unhealthy("The cluster connection does not have the required administrative permissions", "authorization", "denied"), nil
	}
	provisioner, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "get", "storageclass", storage.Metadata.Name, "-o", "jsonpath={.provisioner}")
	if err != nil || strings.TrimSpace(provisioner) != storage.Spec.Provisioner {
		return unhealthy("The persistent storage capability is not installed on the target cluster", "storage", "unavailable"), nil
	}
	if step.Cleanup {
		found, err := cleanupOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.Marker)
		if err != nil {
			return unhealthy(err.Error(), "ownership", "blocked"), nil
		}
		state := "absent"
		if found {
			state = "verified"
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Every present managed observability resource has verified ownership", Checks: map[string]string{"api": "ready", "authorization": "cluster-admin", "ownership": state}}, nil
	}
	if err := installConflicts(ctx, runner, cluster.Spec.Kubeconfig); err != nil {
		return unhealthy(err.Error(), "resources", "conflict"), nil
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The cluster is ready for managed observability", Checks: map[string]string{"api": "ready", "authorization": "cluster-admin", "storageClass": storage.Metadata.Name, "resources": "available"}}, nil
}

func (plugin Plugin) Execute(ctx context.Context, step domain.PlanStep, log plugins.Logger) (json.RawMessage, error) {
	input, cluster, storage, err := resolve(step)
	if err != nil {
		return nil, err
	}
	password, err := randomHex(24)
	if err != nil {
		return nil, err
	}
	if err := log("info", "Downloading and verifying the release-managed observability chart"); err != nil {
		return nil, err
	}
	chart, err := plugin.fetcher().Fetch(ctx)
	if err != nil {
		return nil, err
	}
	values, err := managedValues(input, storage.Metadata.Name, password)
	if err != nil {
		return nil, err
	}
	runner := plugin.runner()
	namespaceManifest, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": namespace, "annotations": map[string]string{ownershipKey: input.Marker}}})
	if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, namespaceManifest, "apply", "-f", "-"); err != nil {
		return nil, fmt.Errorf("create managed namespace: %w", err)
	}
	if err := log("info", "Installing Prometheus, Grafana, exporters and managed dashboards"); err != nil {
		return nil, err
	}
	if err := installWithDiagnostics(ctx, runner, cluster.Spec.Kubeconfig, chart, values, log); err != nil {
		return nil, fmt.Errorf("install managed observability: %w", err)
	}
	for _, crd := range managedCRDs {
		if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "annotate", "--overwrite", "crd/"+crd, ownershipKey+"="+input.Marker); err != nil {
			return nil, fmt.Errorf("mark managed CRD %s: %w", crd, err)
		}
	}
	endpoints, err := discoverEndpoints(ctx, runner, cluster.Spec.Kubeconfig)
	if err != nil {
		return nil, err
	}
	prometheus := endpointByName(endpoints, "prometheus")
	manifest, err := monAgentManifest(input.Marker, prometheus, cluster.Spec.RegistryHost, cluster.Spec.RegistryProject)
	if err != nil {
		return nil, err
	}
	if err := log("info", "Installing the managed mon-agent with release defaults"); err != nil {
		return nil, err
	}
	if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, manifest, "apply", "-f", "-"); err != nil {
		return nil, fmt.Errorf("install managed mon-agent: %w", err)
	}
	if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "rollout", "status", "deployment/"+monAgentName, "-n", namespace, "--timeout=5m"); err != nil {
		return nil, fmt.Errorf("managed mon-agent is not ready: %w", err)
	}
	grafana := endpointByName(endpoints, "grafana")
	value := result{
		ObservabilityCapability: observabilityCapability{APIVersion: artifactAPI, Kind: "ObservabilityCapability", Metadata: observabilityCapabilityMetadata{Name: "managed-observability", Version: chartVersion + "+mon-agent." + monAgentVersion}, Spec: observabilityCapabilitySpec{ClusterServer: cluster.Spec.Server, Namespace: namespace, ScrapeInterval: input.ScrapeInterval, Retention: input.Retention, Endpoints: endpoints, MetricsAPI: "prometheus-v1", MonAgent: managedAgent{Name: monAgentName, Version: monAgentVersion, Namespace: namespace, ScrapePeriodSeconds: 30, PromQLRange: "5m", Status: "ready"}}},
		GrafanaCredential:       serviceCredential{APIVersion: artifactAPI, Kind: "ServiceCredential", Metadata: serviceCredentialMetadata{Name: "grafana-admin", Role: "management"}, Spec: serviceCredentialSpec{Namespace: namespace, Service: grafana.ServiceName, Username: grafanaUser, Password: password}},
	}
	return json.Marshal(value)
}

func (plugin Plugin) Verify(ctx context.Context, step domain.PlanStep, raw json.RawMessage, log plugins.Logger) (domain.HealthReport, error) {
	input, cluster, _, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	runner := plugin.runner()
	if step.Cleanup {
		if err := verifyCleanup(ctx, runner, cluster.Spec.Kubeconfig); err != nil {
			return unhealthy(err.Error(), "resources", "present"), nil
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Managed observability resources were removed", Checks: map[string]string{"release": "absent", "namespace": "absent", "crds": "absent"}}, nil
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil {
		return domain.HealthReport{}, err
	}
	if err := validateResult(value, input, cluster); err != nil {
		return unhealthy(err.Error(), "artifact", "invalid"), nil
	}
	if _, err := runner.Helm(ctx, cluster.Spec.Kubeconfig, nil, nil, "status", releaseName, "--namespace", namespace); err != nil {
		return unhealthy("Managed Helm release is unhealthy: "+err.Error(), "release", "unhealthy"), nil
	}
	if err := log("info", "Waiting up to 5 minutes for observability pods, persistent volumes and health endpoints to become ready"); err != nil {
		return domain.HealthReport{}, err
	}
	if err := waitForManagedReadiness(ctx, runner, cluster.Spec.Kubeconfig, value.ObservabilityCapability.Spec.Endpoints, 5*time.Minute, 5*time.Second); err != nil {
		if ctx.Err() == nil {
			_ = log("warning", "Managed observability readiness failed: "+err.Error())
			logRolloutDiagnostics(ctx, runner, cluster.Spec.Kubeconfig, log)
			logFailedContainers(ctx, runner, cluster.Spec.Kubeconfig, log)
		}
		return unhealthy(err.Error(), "readiness", "unhealthy"), nil
	}
	if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "rollout", "status", "deployment/"+monAgentName, "-n", namespace, "--timeout=5m"); err != nil {
		return unhealthy("Managed mon-agent is not ready: "+err.Error(), "monAgent", "unhealthy"), nil
	}
	if err := waitForNodeResourceAnnotations(ctx, runner, cluster.Spec.Kubeconfig, 2*time.Minute); err != nil {
		return unhealthy(err.Error(), "nodeResourceAnnotations", "unhealthy"), nil
	}
	if err := verifyCRDOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.Marker); err != nil {
		return unhealthy(err.Error(), "ownership", "invalid"), nil
	}
	if err := log("info", "Prometheus API, Grafana API, mon-agent, exporters, dashboards and persistent volumes are verified"); err != nil {
		return domain.HealthReport{}, err
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Managed observability is ready", Checks: map[string]string{"chart": chartVersion, "prometheus": "ready", "grafana": "ready", "monAgent": monAgentVersion, "nodeResourceAnnotations": "ready", "pods": "ready", "persistence": "bound", "scrapeInterval": input.ScrapeInterval, "retention": input.Retention}}, nil
}

func (plugin Plugin) Cleanup(ctx context.Context, step domain.PlanStep, _ json.RawMessage, log plugins.Logger) error {
	input, cluster, _, err := resolve(step)
	if err != nil {
		return err
	}
	runner := plugin.runner()
	found, err := cleanupOwnership(ctx, runner, cluster.Spec.Kubeconfig, input.Marker)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if err := log("warning", "Removing only the managed observability release, CRDs and namespace"); err != nil {
		return err
	}
	if _, err := runner.Helm(ctx, cluster.Spec.Kubeconfig, nil, nil, "uninstall", releaseName, "--namespace", namespace, "--wait", "--timeout", "10m", "--ignore-not-found"); err != nil {
		return err
	}
	if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "delete", "clusterrole/"+monAgentName, "clusterrolebinding/"+monAgentName, "--ignore-not-found", "--wait=true", "--timeout=2m"); err != nil {
		return err
	}
	for _, crd := range managedCRDs {
		if _, err := runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "delete", "crd", crd, "--ignore-not-found", "--wait=true", "--timeout=2m"); err != nil {
			return err
		}
	}
	_, err = runner.Kubectl(ctx, cluster.Spec.Kubeconfig, nil, "delete", "namespace", namespace, "--ignore-not-found", "--wait=true", "--timeout=5m")
	return err
}

func resolve(step domain.PlanStep) (stepInput, clusterConnection, storageClassCapability, error) {
	var input stepInput
	if err := json.Unmarshal(step.Input, &input); err != nil {
		return stepInput{}, clusterConnection{}, storageClassCapability{}, err
	}
	clusterValue, ok := step.ResolvedInputs["cluster-connection"]
	if !ok {
		return stepInput{}, clusterConnection{}, storageClassCapability{}, errors.New("verified ClusterConnection input is unavailable")
	}
	storageValue, ok := step.ResolvedInputs["storage-class-capability"]
	if !ok {
		return stepInput{}, clusterConnection{}, storageClassCapability{}, errors.New("verified StorageClassCapability input is unavailable")
	}
	var cluster clusterConnection
	if err := json.Unmarshal(clusterValue.Value, &cluster); err != nil {
		return stepInput{}, clusterConnection{}, storageClassCapability{}, err
	}
	var storage storageClassCapability
	if err := json.Unmarshal(storageValue.Value, &storage); err != nil {
		return stepInput{}, clusterConnection{}, storageClassCapability{}, err
	}
	return input, cluster, storage, nil
}

func validateArtifacts(cluster clusterConnection, storage storageClassCapability, requireWritableDirectories bool) error {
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
	if requireWritableDirectories && !validManagedRegistryHost(cluster.Spec.RegistryHost) {
		return errors.New("managed Harbor address is missing from the verified cluster connection")
	}
	if storage.APIVersion != artifactAPI || storage.Kind != "StorageClassCapability" || storage.Metadata.Name == "" || storage.Metadata.Version == "" || storage.Spec.ClusterServer != cluster.Spec.Server || storage.Spec.Provisioner == "" || !storage.Spec.Expansion {
		return errors.New("persistent storage capability does not match the target cluster")
	}
	if requireWritableDirectories && storage.Spec.DirectoryPermissions != "0777" {
		return errors.New("persistent storage does not guarantee writable workload directories")
	}
	return nil
}

func validManagedRegistryHost(host string) bool {
	parsed, err := url.Parse("https://" + host)
	return err == nil && parsed.Hostname() != "" && parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == "" && parsed.User == nil
}

func validateKubeconfig(value, server string) error {
	return kubeconfigutil.ValidateClientIdentity(value, server)
}

func managedValues(input stepInput, storageClass, password string) ([]byte, error) {
	extraScrapes, err := extraScrapeConfigs(input)
	if err != nil {
		return nil, err
	}
	values := map[string]any{
		"alertmanager":          map[string]any{"enabled": false, "alertmanagerSpec": map[string]any{"nodeSelector": map[string]string{"kubephos.dev/role": "management"}}},
		"prometheusOperator":    map[string]any{"nodeSelector": map[string]string{"kubephos.dev/role": "management"}, "admissionWebhooks": map[string]any{"patch": map[string]any{"nodeSelector": map[string]string{"kubephos.dev/role": "management"}}, "deployment": map[string]any{"nodeSelector": map[string]string{"kubephos.dev/role": "management"}}}},
		"kube-state-metrics":    map[string]any{"nodeSelector": map[string]string{"kubephos.dev/role": "management"}},
		"kubeControllerManager": map[string]any{"enabled": false},
		"kubeScheduler":         map[string]any{"enabled": false},
		"kubeProxy":             map[string]any{"enabled": false},
		"grafana": map[string]any{
			"adminUser": grafanaUser, "adminPassword": password,
			"deploymentStrategy": map[string]any{"type": "Recreate"},
			"initChownData":      map[string]any{"enabled": false},
			"nodeSelector":       map[string]string{"kubephos.dev/role": "management"},
			"persistence":        map[string]any{"enabled": true, "storageClassName": storageClass, "accessModes": []string{"ReadWriteOnce"}, "size": "2Gi"},
			"podSecurityContext": map[string]any{"fsGroup": 472, "fsGroupChangePolicy": "OnRootMismatch"},
			"service":            map[string]any{"type": "NodePort", "nodePort": grafanaPort},
			"additionalDataSources": []any{
				map[string]any{"name": "Loki", "type": "loki", "uid": "loki", "access": "proxy", "url": "http://kubephos-loki-gateway.kubephos-observability.svc.cluster.local:80", "isDefault": false, "jsonData": map[string]any{"maxLines": 2000}},
				map[string]any{"name": "Jaeger", "type": "jaeger", "uid": "jaeger", "access": "proxy", "url": "http://jaeger.kubephos-observability.svc.cluster.local:16686", "isDefault": false},
			},
		},
		"prometheus": map[string]any{
			"service": map[string]any{"type": "NodePort", "nodePort": prometheusPort},
			"prometheusSpec": map[string]any{
				"nodeSelector":   map[string]string{"kubephos.dev/role": "management"},
				"scrapeInterval": input.ScrapeInterval, "scrapeTimeout": prometheusScrapeTimeout(input.ScrapeInterval), "evaluationInterval": input.ScrapeInterval, "retention": input.Retention,
				"additionalScrapeConfigs": append([]any{map[string]any{
					"job_name":              "istio-mesh",
					"kubernetes_sd_configs": []any{map[string]any{"role": "pod"}},
					"relabel_configs": []any{
						map[string]any{"action": "keep", "source_labels": []string{"__meta_kubernetes_pod_annotation_prometheus_io_scrape"}, "regex": "true"},
						map[string]any{"action": "keep", "source_labels": []string{"__meta_kubernetes_pod_annotation_prometheus_io_path"}, "regex": "/stats/prometheus"},
						map[string]any{"action": "replace", "source_labels": []string{"__meta_kubernetes_pod_annotation_prometheus_io_path"}, "target_label": "__metrics_path__", "regex": "(.+)"},
						map[string]any{"action": "replace", "source_labels": []string{"__address__", "__meta_kubernetes_pod_annotation_prometheus_io_port"}, "target_label": "__address__", "regex": "([^:]+)(?::\\d+)?;(\\d+)", "replacement": "$1:$2"},
						map[string]any{"action": "replace", "source_labels": []string{"__meta_kubernetes_namespace"}, "target_label": "namespace"},
						map[string]any{"action": "replace", "source_labels": []string{"__meta_kubernetes_pod_name"}, "target_label": "pod"},
					},
				}}, extraScrapes...),
				"storageSpec": map[string]any{"volumeClaimTemplate": map[string]any{"spec": map[string]any{"storageClassName": storageClass, "accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]string{"storage": "10Gi"}}}}},
			},
		},
	}
	return yaml.Marshal(values)
}

// extraScrapeConfigs reads the flows Hubble counts on every node (no target without
// Cilium) and the exporters outside the cluster the user listed.
func extraScrapeConfigs(input stepInput) ([]any, error) {
	configs := []any{map[string]any{
		"job_name":              "hubble-metrics",
		"honor_labels":          true,
		"kubernetes_sd_configs": []any{map[string]any{"role": "pod", "namespaces": map[string]any{"names": []string{"kube-system"}}}},
		"relabel_configs": []any{
			map[string]any{"action": "keep", "source_labels": []string{"__meta_kubernetes_pod_container_port_name"}, "regex": "hubble-metrics"},
			map[string]any{"action": "replace", "source_labels": []string{"__meta_kubernetes_namespace"}, "target_label": "namespace"},
			map[string]any{"action": "replace", "source_labels": []string{"__meta_kubernetes_pod_name"}, "target_label": "pod"},
			map[string]any{"action": "replace", "source_labels": []string{"__meta_kubernetes_pod_node_name"}, "target_label": "node"},
		},
	}}
	targets, err := managedcomponents.HostMetricsTargets(input.HostMetricsTargets)
	if err != nil || len(targets) == 0 {
		return configs, err
	}
	return append(configs, map[string]any{
		"job_name":       "host-metrics",
		"static_configs": []any{map[string]any{"targets": targets}},
		// The hosts are not nodes of the cluster: their node exporter series would mix with the nodes' in the dashboards.
		"metric_relabel_configs": []any{map[string]any{"action": "drop", "source_labels": []string{"__name__"}, "regex": "(node|go|process|promhttp)_.*"}},
	}), nil
}

func monAgentManifest(marker string, prometheus serviceEndpoint, registryHost string, projects ...string) ([]byte, error) {
	if !validManagedRegistryHost(registryHost) {
		return nil, errors.New("managed Harbor address is missing from the verified cluster connection")
	}
	annotations := map[string]string{ownershipKey: marker}
	labels := map[string]string{"app.kubernetes.io/name": monAgentName, "app.kubernetes.io/managed-by": "kubephos"}
	resources := []any{
		map[string]any{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": map[string]any{"name": monAgentName, "namespace": namespace, "annotations": annotations, "labels": labels}},
		map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRole", "metadata": map[string]any{"name": monAgentName, "annotations": annotations, "labels": labels}, "rules": []any{
			map[string]any{"apiGroups": []string{""}, "resources": []string{"namespaces", "nodes"}, "verbs": []string{"get", "list", "watch"}},
			map[string]any{"apiGroups": []string{""}, "resources": []string{"nodes"}, "verbs": []string{"patch"}},
			map[string]any{"apiGroups": []string{"apps"}, "resources": []string{"deployments"}, "verbs": []string{"get", "list", "watch", "patch"}},
		}},
		map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRoleBinding", "metadata": map[string]any{"name": monAgentName, "annotations": annotations, "labels": labels}, "roleRef": map[string]string{"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole", "name": monAgentName}, "subjects": []any{map[string]string{"kind": "ServiceAccount", "name": monAgentName, "namespace": namespace}}},
		map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": monAgentName, "namespace": namespace, "annotations": annotations, "labels": labels}, "spec": map[string]any{
			"replicas": 1, "selector": map[string]any{"matchLabels": labels}, "template": map[string]any{"metadata": map[string]any{"labels": labels}, "spec": map[string]any{
				"serviceAccountName": monAgentName, "nodeSelector": map[string]string{"kubephos.dev/role": "management"}, "containers": []any{map[string]any{
					"name": monAgentName, "image": managedcomponents.Image(registryHost, managedcomponents.MonAgentName, monAgentVersion, projects...), "imagePullPolicy": "IfNotPresent",
					"env": []any{
						map[string]any{"name": "PROMETHEUS_URL", "value": fmt.Sprintf("http://%s.%s.svc:%d", prometheus.ServiceName, namespace, prometheus.Port)},
						map[string]any{"name": "SCRAPE_PERIOD_SECONDS", "value": "30"},
						map[string]any{"name": "PROMQL_RANGE", "value": "5m"},
						map[string]any{"name": "NAMESPACE_LABEL_SELECTOR", "value": "kubephos.dev/monitored=true"},
					},
					"resources": map[string]any{"requests": map[string]string{"cpu": "100m", "memory": "128Mi"}, "limits": map[string]string{"cpu": "500m", "memory": "512Mi"}},
				}},
			}},
		}},
	}
	return json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": resources})
}

type helmResult struct {
	value string
	err   error
}

func installWithDiagnostics(ctx context.Context, runner clusterRunner, kubeconfig string, chart, values []byte, log plugins.Logger) error {
	result := make(chan helmResult, 1)
	go func() {
		var value string
		err := plugins.RetryTransientAPI(ctx, log, "Managed observability install", func() (err error) {
			value, err = runner.Helm(ctx, kubeconfig, chart, values, "upgrade", "--install", releaseName, "@chart", "--namespace", namespace, "--values", "@values", "--wait", "--wait-for-jobs", "--timeout", "15m", "--atomic")
			return err
		})
		result <- helmResult{value: value, err: err}
	}()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case outcome := <-result:
			return outcome.err
		case <-ticker.C:
			logRolloutDiagnostics(ctx, runner, kubeconfig, log)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func logRolloutDiagnostics(ctx context.Context, runner clusterRunner, kubeconfig string, log plugins.Logger) {
	diagnosticContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	status, err := runner.Kubectl(diagnosticContext, kubeconfig, nil, "get", "pods,pvc", "-n", namespace, "-o", "wide")
	if err == nil && strings.TrimSpace(status) != "" {
		_ = log("info", "Managed observability rollout diagnostic:\n"+strings.TrimSpace(status))
	} else if err != nil {
		_ = log("warning", "Managed observability rollout diagnostic failed: "+err.Error())
	}
}

func discoverEndpoints(ctx context.Context, runner clusterRunner, kubeconfig string) ([]serviceEndpoint, error) {
	raw, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "services", "-n", namespace, "-o", "json")
	if err != nil {
		return nil, err
	}
	var list serviceList
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	values := make([]serviceEndpoint, 0, 2)
	for _, item := range list.Items {
		name := ""
		component := item.Metadata.Labels["app.kubernetes.io/name"]
		if component == "grafana" || strings.Contains(item.Metadata.Name, "grafana") {
			name = "grafana"
		}
		if component == "prometheus" || strings.HasSuffix(item.Metadata.Name, "-prometheus") {
			name = "prometheus"
		}
		if name == "" || endpointByName(values, name).Name != "" {
			continue
		}
		port := 0
		nodePort := 0
		for _, candidate := range item.Spec.Ports {
			if candidate.Name == "http-web" || candidate.Name == "service" || candidate.Name == "http" || len(item.Spec.Ports) == 1 {
				port = candidate.Port
				nodePort = candidate.NodePort
				break
			}
		}
		expectedNodePort := prometheusPort
		if name == "grafana" {
			expectedNodePort = grafanaPort
		}
		if item.Spec.Type != "NodePort" || nodePort != expectedNodePort {
			return nil, fmt.Errorf("managed %s service must expose NodePort %d", name, expectedNodePort)
		}
		if port > 0 {
			values = append(values, serviceEndpoint{Name: name, ServiceName: item.Metadata.Name, Port: port, NodePort: nodePort, Scheme: "http"})
		}
	}
	if endpointByName(values, "prometheus").Name == "" || endpointByName(values, "grafana").Name == "" {
		return nil, errors.New("managed Prometheus or Grafana service endpoint is unavailable")
	}
	return values, nil
}

func endpointByName(values []serviceEndpoint, name string) serviceEndpoint {
	for _, value := range values {
		if value.Name == name {
			return value
		}
	}
	return serviceEndpoint{}
}

func healthProxyPath(endpoint serviceEndpoint) string {
	path := "/-/ready"
	if endpoint.Name == "grafana" {
		path = "/api/health"
	}
	return fmt.Sprintf("/api/v1/namespaces/%s/services/%s:%s:%d/proxy%s", namespace, endpoint.Scheme, endpoint.ServiceName, endpoint.Port, path)
}

func validateResult(value result, input stepInput, cluster clusterConnection) error {
	capability := value.ObservabilityCapability
	credential := value.GrafanaCredential
	if capability.APIVersion != artifactAPI || capability.Kind != "ObservabilityCapability" || capability.Metadata.Name != "managed-observability" || capability.Metadata.Version != chartVersion+"+mon-agent."+monAgentVersion || capability.Spec.ClusterServer != cluster.Spec.Server || capability.Spec.Namespace != namespace || capability.Spec.ScrapeInterval != input.ScrapeInterval || capability.Spec.Retention != input.Retention || capability.Spec.MetricsAPI != "prometheus-v1" || len(capability.Spec.Endpoints) != 2 || capability.Spec.MonAgent.Name != monAgentName || capability.Spec.MonAgent.Version != monAgentVersion || capability.Spec.MonAgent.Status != "ready" {
		return errors.New("observability capability does not match the validated plan")
	}
	if endpointByName(capability.Spec.Endpoints, "grafana").NodePort != grafanaPort || endpointByName(capability.Spec.Endpoints, "prometheus").NodePort != prometheusPort {
		return errors.New("observability NodePort contract does not match the managed release")
	}
	if credential.APIVersion != artifactAPI || credential.Kind != "ServiceCredential" || credential.Metadata.Name != "grafana-admin" || credential.Metadata.Role != "management" || credential.Spec.Namespace != namespace || credential.Spec.Service != endpointByName(capability.Spec.Endpoints, "grafana").ServiceName || credential.Spec.Username != grafanaUser || credential.Spec.Password == "" {
		return errors.New("Grafana credential does not match the managed endpoint")
	}
	return nil
}

func verifyPods(ctx context.Context, runner clusterRunner, kubeconfig string) error {
	raw, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "pods", "-n", namespace, "-o", "json")
	if err != nil {
		return err
	}
	var list podList
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return err
	}
	running := 0
	for _, item := range list.Items {
		if item.Status.Phase == "Succeeded" {
			continue
		}
		ready := false
		for _, condition := range item.Status.Conditions {
			if condition.Type == "Ready" && condition.Status == "True" {
				ready = true
			}
		}
		if item.Status.Phase != "Running" || !ready {
			return fmt.Errorf("managed pod %s is not ready (%s)", item.Metadata.Name, podFailureSummary(item.Status.Phase, append(item.Status.InitContainerStatuses, item.Status.ContainerStatuses...)))
		}
		running++
	}
	if running < 5 {
		return errors.New("managed observability pod inventory is incomplete")
	}
	return nil
}

func verifyPVCs(ctx context.Context, runner clusterRunner, kubeconfig string) error {
	raw, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "pvc", "-n", namespace, "-o", "jsonpath={range .items[*]}{.status.phase}{\"\\n\"}{end}")
	if err != nil {
		return err
	}
	values := strings.Fields(raw)
	if len(values) < 2 {
		return errors.New("managed observability persistent volumes are incomplete")
	}
	for _, value := range values {
		if value != "Bound" {
			return errors.New("at least one managed observability volume is not bound")
		}
	}
	return nil
}

func waitForNodeResourceAnnotations(ctx context.Context, runner clusterRunner, kubeconfig string, timeout time.Duration) error {
	return waitForReadiness(ctx, timeout, 3*time.Second, func(ctx context.Context) error {
		return verifyNodeResourceAnnotations(ctx, runner, kubeconfig)
	})
}

func waitForManagedReadiness(ctx context.Context, runner clusterRunner, kubeconfig string, endpoints []serviceEndpoint, timeout, interval time.Duration) error {
	return waitForReadiness(ctx, timeout, interval, func(ctx context.Context) error {
		if err := verifyPods(ctx, runner, kubeconfig); err != nil {
			return err
		}
		if err := verifyPVCs(ctx, runner, kubeconfig); err != nil {
			return err
		}
		for _, endpoint := range endpoints {
			if _, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "--raw="+healthProxyPath(endpoint)); err != nil {
				return fmt.Errorf("%s health endpoint failed: %w", endpoint.Name, err)
			}
		}
		return nil
	})
}

func waitForReadiness(ctx context.Context, timeout, interval time.Duration, check func(context.Context) error) error {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	deadline, _ := waitCtx.Deadline()
	var last error = context.DeadlineExceeded
	for {
		if !time.Now().Before(deadline) || waitCtx.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("readiness timed out after %s: %w", timeout, last)
		}
		last = check(waitCtx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if last == nil {
			if !time.Now().Before(deadline) || waitCtx.Err() != nil {
				return fmt.Errorf("readiness timed out after %s: %w", timeout, context.DeadlineExceeded)
			}
			return nil
		}
		timer := time.NewTimer(interval)
		select {
		case <-waitCtx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func verifyNodeResourceAnnotations(ctx context.Context, runner clusterRunner, kubeconfig string) error {
	raw, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "nodes", "-o", "json")
	if err != nil {
		return fmt.Errorf("read node resource annotations: %w", err)
	}
	var list nodeList
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return fmt.Errorf("decode node resource annotations: %w", err)
	}
	if len(list.Items) == 0 {
		return errors.New("node resource annotation inventory is empty")
	}
	required := []string{"cpu-usage", "memory-usage", "disk-throughput", "network-throughput"}
	for _, node := range list.Items {
		for _, key := range required {
			if strings.TrimSpace(node.Metadata.Annotations[key]) == "" {
				return fmt.Errorf("node %s is missing resource annotation %s", node.Metadata.Name, key)
			}
		}
	}
	return nil
}

func installConflicts(ctx context.Context, runner clusterRunner, kubeconfig string) error {
	if _, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "namespace", namespace); err == nil {
		return errors.New("managed observability namespace already exists")
	}
	for _, crd := range managedCRDs {
		if _, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "crd", crd); err == nil {
			return fmt.Errorf("required CRD %s already exists", crd)
		}
	}
	for _, resource := range []string{"clusterrole/" + monAgentName, "clusterrolebinding/" + monAgentName} {
		if _, err := runner.Kubectl(ctx, kubeconfig, nil, "get", resource); err == nil {
			return fmt.Errorf("managed resource %s already exists", resource)
		}
	}
	return nil
}

func cleanupOwnership(ctx context.Context, runner clusterRunner, kubeconfig, marker string) (bool, error) {
	found := false
	namespaceOwned := false
	value, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "namespace", namespace, "-o", "jsonpath={.metadata.annotations.kubephos\\.dev/ownership-marker}")
	if err == nil {
		found = true
		if strings.TrimSpace(value) != marker {
			return false, errors.New("managed observability namespace is not owned by this operation")
		}
		namespaceOwned = true
	}
	for _, crd := range managedCRDs {
		value, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "crd", crd, "-o", "jsonpath={.metadata.annotations.kubephos\\.dev/ownership-marker}")
		if err != nil {
			continue
		}
		found = true
		actual := strings.TrimSpace(value)
		if actual != marker && !(namespaceOwned && actual == "") {
			return false, fmt.Errorf("CRD %s is not owned by this operation", crd)
		}
	}
	if found && !namespaceOwned {
		return false, errors.New("managed observability CRDs exist without the owned namespace")
	}
	for _, resource := range []string{"clusterrole/" + monAgentName, "clusterrolebinding/" + monAgentName} {
		value, err := runner.Kubectl(ctx, kubeconfig, nil, "get", resource, "-o", "jsonpath={.metadata.annotations.kubephos\\.dev/ownership-marker}")
		if err != nil {
			continue
		}
		found = true
		if strings.TrimSpace(value) != marker {
			return false, fmt.Errorf("managed resource %s is not owned by this operation", resource)
		}
	}
	return found, nil
}

func verifyCRDOwnership(ctx context.Context, runner clusterRunner, kubeconfig, marker string) error {
	for _, crd := range managedCRDs {
		value, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "crd", crd, "-o", "jsonpath={.metadata.annotations.kubephos\\.dev/ownership-marker}")
		if err != nil || strings.TrimSpace(value) != marker {
			return fmt.Errorf("managed CRD %s failed ownership verification", crd)
		}
	}
	for _, resource := range []string{"clusterrole/" + monAgentName, "clusterrolebinding/" + monAgentName} {
		value, err := runner.Kubectl(ctx, kubeconfig, nil, "get", resource, "-o", "jsonpath={.metadata.annotations.kubephos\\.dev/ownership-marker}")
		if err != nil || strings.TrimSpace(value) != marker {
			return fmt.Errorf("managed resource %s failed ownership verification", resource)
		}
	}
	return nil
}

func verifyCleanup(ctx context.Context, runner clusterRunner, kubeconfig string) error {
	if _, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "namespace", namespace); err == nil {
		return errors.New("managed observability namespace remains after cleanup")
	}
	for _, crd := range managedCRDs {
		if _, err := runner.Kubectl(ctx, kubeconfig, nil, "get", "crd", crd); err == nil {
			return fmt.Errorf("managed CRD %s remains after cleanup", crd)
		}
	}
	for _, resource := range []string{"clusterrole/" + monAgentName, "clusterrolebinding/" + monAgentName} {
		if _, err := runner.Kubectl(ctx, kubeconfig, nil, "get", resource); err == nil {
			return fmt.Errorf("managed resource %s remains after cleanup", resource)
		}
	}
	return nil
}

func (plugin Plugin) runner() clusterRunner {
	if plugin.Runner != nil {
		return plugin.Runner
	}
	return localRunner{}
}

func (plugin Plugin) fetcher() chartFetcher {
	if plugin.Fetcher != nil {
		return plugin.Fetcher
	}
	return httpChartFetcher{client: &http.Client{Timeout: 2 * time.Minute}}
}

type localRunner struct{}

func (localRunner) Kubectl(ctx context.Context, kubeconfig string, stdin []byte, args ...string) (string, error) {
	directory, err := os.MkdirTemp("", "kubephos-cluster-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(directory)
	path := directory + "/kubeconfig"
	if err := os.WriteFile(path, []byte(kubeconfig), 0600); err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", path}, args...)...)
	if stdin != nil {
		command.Stdin = strings.NewReader(string(stdin))
	}
	return commandOutput(command, "kubectl "+strings.Join(args, " "))
}

func (localRunner) Helm(ctx context.Context, kubeconfig string, chart, values []byte, args ...string) (string, error) {
	directory, err := os.MkdirTemp("", "kubephos-helm-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(directory)
	kubeconfigPath := directory + "/kubeconfig"
	if err := os.WriteFile(kubeconfigPath, []byte(kubeconfig), 0600); err != nil {
		return "", err
	}
	chartPath := directory + "/chart.tgz"
	valuesPath := directory + "/values.yaml"
	if chart != nil {
		if err := os.WriteFile(chartPath, chart, 0600); err != nil {
			return "", err
		}
	}
	if values != nil {
		if err := os.WriteFile(valuesPath, values, 0600); err != nil {
			return "", err
		}
	}
	resolved := make([]string, len(args))
	for index, arg := range args {
		resolved[index] = arg
		if arg == "@chart" {
			resolved[index] = chartPath
		}
		if arg == "@values" {
			resolved[index] = valuesPath
		}
	}
	resolved = append(resolved, "--kubeconfig", kubeconfigPath)
	return commandOutput(exec.CommandContext(ctx, "helm", resolved...), "helm "+strings.Join(args, " "))
}

func commandOutput(command *exec.Cmd, display string) (string, error) {
	output, err := command.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w: %s", display, err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}

type httpChartFetcher struct {
	client *http.Client
}

func (fetcher httpChartFetcher) Fetch(ctx context.Context) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, chartURL, nil)
	if err != nil {
		return nil, err
	}
	response, err := fetcher.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("observability chart returned HTTP status %d", response.StatusCode)
	}
	value, err := io.ReadAll(io.LimitReader(response.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(value)
	if hex.EncodeToString(digest[:]) != chartDigest {
		return nil, errors.New("observability chart digest does not match the managed release")
	}
	return value, nil
}

func randomHex(size int) (string, error) {
	value := make([]byte, size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func invalid(report domain.ValidationReport, path, message string) domain.ValidationReport {
	report.Valid = false
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "error", Path: path, Message: message})
	return report
}

func unhealthy(summary, key, value string) domain.HealthReport {
	return domain.HealthReport{Status: domain.HealthUnhealthy, Summary: summary, Checks: map[string]string{key: value}}
}

func prometheusScrapeTimeout(interval string) string {
	if interval == "5s" {
		return "5s"
	}
	return "10s"
}
