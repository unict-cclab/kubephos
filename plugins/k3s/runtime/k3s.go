package k3s

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/domain"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"kubephos.dev/kubephos/internal/managedcomponents"
	"kubephos.dev/kubephos/internal/managedregistry"
	"kubephos.dev/kubephos/internal/placement"
	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/internal/pluginssh"
)

const (
	pluginID          = "io.kubephos.cluster.k3s.bootstrap"
	k3sVersion        = "v1.36.5+k3s1"
	clusterAPIVersion = "artifacts.kubephos.dev/v1alpha1"
)

type Plugin struct {
	Runner commandRunner
}

type Invocation struct {
	Input json.RawMessage `json:"input"`
}

type Spec struct {
	Autoscaling          bool                              `json:"autoscaling,omitempty"`
	PreviousNodeSettings map[string]placement.PoolSettings `json:"previousNodeSettings,omitempty"`
	Networking           string                            `json:"networking,omitempty"`
	// Components lists the selected cluster components; nil means the full set.
	Components            []string   `json:"components,omitempty"`
	ClusterID             int        `json:"clusterId,omitempty"`
	PodCIDR               string     `json:"podCIDR,omitempty"`
	ServiceCIDR           string     `json:"serviceCIDR,omitempty"`
	Reconcile             bool       `json:"reconcile,omitempty"`
	PreviousMachineSetRef string     `json:"previousMachineSetRef,omitempty"`
	MachineSetRef         string     `json:"machineSetRef"`
	MachineAccessRef      string     `json:"machineAccessRef"`
	ClusterName           string     `json:"clusterName"`
	ControlPlanes         int        `json:"controlPlanes"`
	ControlPlaneZones     []string   `json:"controlPlaneZones,omitempty"`
	NodePools             []NodePool `json:"nodePools,omitempty"`
	RegistryEndpointRef   string     `json:"registryEndpointRef,omitempty"`
	RegistryCredentialRef string     `json:"registryCredentialRef,omitempty"`
}

type NodePool struct {
	Taints []placement.Taint `json:"taints,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
	Name   string            `json:"name"`
	Role   string            `json:"role"`
	Count  int               `json:"count"`
	Zones  []string          `json:"zones"`
}

type machineSet struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Provider string    `json:"provider"`
		Machines []machine `json:"machines"`
	} `json:"spec"`
}

type machine struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address"`
	SSHPort int    `json:"sshPort"`
	SSHUser string `json:"sshUser"`
	State   string `json:"state"`
}

type machineAccess struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Algorithm  string `json:"algorithm"`
		PublicKey  string `json:"publicKey"`
		PrivateKey string `json:"privateKey"`
	} `json:"spec"`
}

type registryEndpoint struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Protocol string           `json:"protocol"`
		Host     string           `json:"host"`
		URL      string           `json:"url"`
		CABundle string           `json:"caBundle"`
		Insecure bool             `json:"insecure"`
		Mirrors  []registryMirror `json:"mirrors"`
	} `json:"spec"`
}

type registryMirror struct {
	Source        string `json:"source"`
	Endpoint      string `json:"endpoint"`
	RewritePrefix string `json:"rewritePrefix"`
	Probe         string `json:"probe"`
}

type registryCredential struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Server   string `json:"server"`
		Username string `json:"username"`
		Password string `json:"password"`
		Project  string `json:"project"`
	} `json:"spec"`
}

type registryProfile struct {
	Endpoint   registryEndpoint
	Credential registryCredential
	Enabled    bool
}

type clusterResult struct {
	ClusterConnection clusterConnection `json:"clusterConnection"`
	ClusterInventory  clusterInventory  `json:"clusterInventory"`
}

type clusterConnection struct {
	APIVersion string                    `json:"apiVersion"`
	Kind       string                    `json:"kind"`
	Metadata   clusterConnectionMetadata `json:"metadata"`
	Spec       clusterConnectionSpec     `json:"spec"`
}

type clusterConnectionMetadata struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type clusterConnectionSpec struct {
	PodCIDR         string `json:"podCIDR,omitempty"`
	ServiceCIDR     string `json:"serviceCIDR,omitempty"`
	Networking      string `json:"networking,omitempty"`
	ClusterID       int    `json:"clusterId,omitempty"`
	Distribution    string `json:"distribution"`
	Server          string `json:"server"`
	Kubeconfig      string `json:"kubeconfig"`
	RegistryHost    string `json:"registryHost,omitempty"`
	RegistryProject string `json:"registryProject,omitempty"`
}

type clusterInventory struct {
	APIVersion string                   `json:"apiVersion"`
	Kind       string                   `json:"kind"`
	Metadata   clusterInventoryMetadata `json:"metadata"`
	Spec       clusterInventorySpec     `json:"spec"`
}

type clusterInventoryMetadata struct {
	Name string `json:"name"`
}

type clusterInventorySpec struct {
	Distribution string        `json:"distribution"`
	Version      string        `json:"version"`
	Nodes        []clusterNode `json:"nodes"`
}

type clusterNode struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Pool    string `json:"pool,omitempty"`
	Zone    string `json:"zone,omitempty"`
	Ready   bool   `json:"ready"`
	Version string `json:"version"`
}

type kubernetesNodeList struct {
	Items []struct {
		Metadata struct {
			Name   string            `json:"name"`
			Labels map[string]string `json:"labels"`
		} `json:"metadata"`
		Status struct {
			Conditions []struct {
				Type   string `json:"type"`
				Status string `json:"status"`
			} `json:"conditions"`
			NodeInfo struct {
				KubeletVersion string `json:"kubeletVersion"`
			} `json:"nodeInfo"`
		} `json:"status"`
	} `json:"items"`
}

type commandRunner interface {
	Run(context.Context, machine, machineAccess, string) (string, error)
}

func (Plugin) Manifest() plugins.Manifest {
	return plugins.Manifest{
		ID: pluginID, Name: "Kubernetes cluster bootstrap", Version: "0.4.2",
		Description:     "Builds a managed K3s cluster from a verified machine topology.",
		Schema:          json.RawMessage(`{"type":"object","additionalProperties":false,"required":["machineSetRef","machineAccessRef","clusterName","controlPlanes"],"properties":{"machineSetRef":{"type":"string","title":"Machine topology","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"MachineSet","x-kubephos-artifact-version":"v1alpha1"},"machineAccessRef":{"type":"string","title":"Machine access","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"MachineAccess","x-kubephos-artifact-version":"v1alpha1"},"clusterName":{"type":"string","title":"Cluster name","pattern":"^[a-z0-9][a-z0-9-]{0,31}$","default":"development"},"controlPlanes":{"type":"integer","title":"Control plane nodes","enum":[1,3],"default":1},"controlPlaneZones":{"type":"array","title":"Control plane zones","minItems":1,"maxItems":12,"items":{"type":"string","pattern":"^[a-z0-9][a-z0-9-]{0,31}$"}},"nodePools":{"type":"array","title":"Node pools","maxItems":12,"items":{"type":"object","additionalProperties":false,"required":["name","role","count","zones"],"properties":{"name":{"type":"string","pattern":"^[a-z0-9][a-z0-9-]{0,31}$"},"role":{"type":"string","enum":["management","application"]},"count":{"type":"integer","minimum":1,"maximum":12},"zones":{"type":"array","minItems":1,"maxItems":12,"items":{"type":"string","pattern":"^[a-z0-9][a-z0-9-]{0,31}$"}},"labels":{"type":"object","additionalProperties":true},"taints":{"type":"array","items":{"type":"object"}}}}},"registryEndpointRef":{"type":"string","title":"Managed registry","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"RegistryEndpoint","x-kubephos-artifact-version":"v1alpha1"},"registryCredentialRef":{"type":"string","title":"Registry pull credential","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"RegistryCredential","x-kubephos-artifact-version":"v1alpha1"},"reconcile":{"type":"boolean"},"previousMachineSetRef":{"type":"string","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"MachineSet","x-kubephos-artifact-version":"v1alpha1"},"networking":{"type":"string","enum":["flannel","cilium"]},"components":{"type":"array","maxItems":32,"items":{"type":"string","pattern":"^[a-z0-9][a-z0-9-]{0,63}$"}},"clusterId":{"type":"integer","minimum":1,"maximum":255},"podCIDR":{"type":"string"},"serviceCIDR":{"type":"string"},"autoscaling":{"type":"boolean","x-kubephos-hidden":true},"previousNodeSettings":{"type":"object","x-kubephos-hidden":true}}}`),
		ArtifactInputs:  []domain.ArtifactContract{{Type: "MachineSet", Version: "v1alpha1"}, {Type: "MachineAccess", Version: "v1alpha1"}, {Type: "RegistryEndpoint", Version: "v1alpha1"}, {Type: "RegistryCredential", Version: "v1alpha1"}},
		ArtifactOutputs: []domain.ArtifactContract{{Type: "ClusterConnection", Version: "v1alpha1"}, {Type: "ClusterInventory", Version: "v1alpha1"}},
		Capabilities:    []string{"cluster.bootstrap", "cluster.preflight", "cluster.cleanup", "lifecycle.cleanup", "lifecycle.cleanup.compatible"},
		Permissions:     []string{"network.ssh", "cluster.admin"},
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
	if !strings.HasPrefix(spec.MachineSetRef, "art_") {
		return invalid(report, "machineSetRef", "Select a verified machine topology.")
	}
	if !strings.HasPrefix(spec.MachineAccessRef, "art_") || spec.MachineAccessRef == spec.MachineSetRef {
		return invalid(report, "machineAccessRef", "Select the matching encrypted machine access artifact.")
	}
	if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`).MatchString(spec.ClusterName) {
		return invalid(report, "clusterName", "Cluster name must be a lowercase label with at most 32 characters.")
	}
	if spec.ControlPlanes != 1 && spec.ControlPlanes != 3 {
		return invalid(report, "controlPlanes", "Use one or three control plane nodes.")
	}
	if err := validateNetworking(spec); err != nil {
		return invalid(report, "networking", err.Error())
	}
	if err := validatePoolConfiguration(spec); err != nil {
		return invalid(report, "nodePools", err.Error())
	}
	if (spec.RegistryEndpointRef == "") != (spec.RegistryCredentialRef == "") || spec.RegistryEndpointRef != "" && (!strings.HasPrefix(spec.RegistryEndpointRef, "art_") || !strings.HasPrefix(spec.RegistryCredentialRef, "art_") || spec.RegistryEndpointRef == spec.RegistryCredentialRef) {
		return invalid(report, "registryEndpointRef", "Select a managed registry endpoint and its matching pull credential together.")
	}
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "info", Message: fmt.Sprintf("KubePhos will install managed K3s %s after validating every machine.", k3sVersion)})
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
	inputs := []domain.ArtifactInput{
		{Name: "machines", Type: "MachineSet", Version: "v1alpha1", ArtifactID: spec.MachineSetRef},
		{Name: "machine-access", Type: "MachineAccess", Version: "v1alpha1", ArtifactID: spec.MachineAccessRef},
	}
	if spec.Reconcile {
		inputs = append(inputs, domain.ArtifactInput{Name: "previous-machines", Type: "MachineSet", Version: "v1alpha1", ArtifactID: spec.PreviousMachineSetRef})
	}
	if spec.RegistryEndpointRef != "" {
		inputs = append(inputs,
			domain.ArtifactInput{Name: "registry-endpoint", Type: "RegistryEndpoint", Version: "v1alpha1", ArtifactID: spec.RegistryEndpointRef},
			domain.ArtifactInput{Name: "registry-credential", Type: "RegistryCredential", Version: "v1alpha1", ArtifactID: spec.RegistryCredentialRef},
		)
	}
	return domain.Plan{PluginID: pluginID, Steps: []domain.PlanStep{{
		ID: "bootstrap-cluster", Name: "Bootstrap and verify Kubernetes", Input: raw, Mutating: true,
		ArtifactInputs: inputs,
		Outputs: []domain.ArtifactOutput{
			{Name: "cluster-connection", Type: "ClusterConnection", Version: "v1alpha1", MediaType: "application/json", Source: "/clusterConnection", Sensitive: true},
			{Name: "cluster-inventory", Type: "ClusterInventory", Version: "v1alpha1", MediaType: "application/json", Source: "/clusterInventory"},
		},
	}}}, nil
}

func (p Plugin) Precheck(ctx context.Context, step domain.PlanStep, log plugins.Logger) (domain.HealthReport, error) {
	spec, machines, access, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	if (spec.ControlPlanes != 1 && spec.ControlPlanes != 3) || len(machines.Spec.Machines) < spec.ControlPlanes {
		return unhealthy("The topology does not contain enough machines for the requested control plane", "capacity", "insufficient"), nil
	}
	if err := validatePoolCapacity(spec, len(machines.Spec.Machines)); err != nil {
		return unhealthy(err.Error(), "nodePools", "invalid"), nil
	}
	if err := validateMachineArtifacts(machines, access); err != nil {
		return unhealthy(err.Error(), "artifacts", "invalid"), nil
	}
	_, err = resolveRegistry(step, spec)
	if err != nil {
		return unhealthy(err.Error(), "registry", "invalid"), nil
	}
	if err := log("info", fmt.Sprintf("Validating SSH and sudo access on %d machines", len(machines.Spec.Machines))); err != nil {
		return domain.HealthReport{}, err
	}
	command := "sudo -n true && command -v curl >/dev/null && test ! -x /usr/local/bin/k3s"
	if step.Cleanup || spec.Reconcile {
		command = "sudo -n true"
	}
	if err := runAll(ctx, p.runner(), machines.Spec.Machines, access, func(machine, int) string { return command }); err != nil {
		if step.Cleanup {
			return unhealthy("At least one machine failed cleanup access or installation validation: "+err.Error(), "cleanup", "blocked"), nil
		}
		return unhealthy("At least one machine failed SSH, sudo or clean-host validation: "+err.Error(), "ssh", "unhealthy"), nil
	}
	if step.Cleanup {
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Every cleanup target is reachable with non-interactive sudo", Checks: map[string]string{"machines": strconv.Itoa(len(machines.Spec.Machines)), "ssh": "verified", "sudo": "verified"}}, nil
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Every machine is reachable and ready for a clean K3s installation", Checks: map[string]string{"machines": strconv.Itoa(len(machines.Spec.Machines)), "ssh": "verified", "sudo": "verified", "existingInstallation": "absent"}}, nil
}

func (p Plugin) Execute(ctx context.Context, step domain.PlanStep, log plugins.Logger) (output json.RawMessage, executeErr error) {
	spec, machines, access, err := resolve(step)
	if err != nil {
		return nil, err
	}
	if spec.Reconcile {
		return p.reconcile(ctx, step, spec, machines, access, log)
	}
	// Leave time for diagnostics before the runtime terminates the plugin at 30m.
	ctx, cancel := context.WithTimeout(ctx, 28*time.Minute)
	defer cancel()
	defer func() {
		if executeErr != nil && !errors.Is(executeErr, context.Canceled) {
			if detail := collectBootstrapDiagnostics(ctx, p.runner(), machines, access, log); detail != "" {
				executeErr = fmt.Errorf("%w; %s", executeErr, detail)
			}
		}
	}()
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(tokenBytes)
	primary := machines.Spec.Machines[0]
	server := "https://" + net.JoinHostPort(primary.Address, "6443")
	runner := p.runner()
	registry, err := resolveRegistry(step, spec)
	if err != nil {
		return nil, err
	}
	if registry.Enabled {
		if err := log("info", "Installing the managed registry trust and pull identity on every machine"); err != nil {
			return nil, err
		}
		command, err := registryConfigurationCommand(registry)
		if err != nil {
			return nil, err
		}
		if err := runAll(ctx, runner, machines.Spec.Machines, access, func(machine, int) string { return command }); err != nil {
			return nil, fmt.Errorf("configure managed registry: %w", err)
		}
	}
	if err := log("info", fmt.Sprintf("Installing K3s %s on the first control plane", k3sVersion)); err != nil {
		return nil, err
	}
	if _, err := runner.Run(ctx, primary, access, installCommandForSpec(spec, "server", managedNodeName(spec, 0), server, token, true, machineLabels(spec, 0))); err != nil {
		return nil, fmt.Errorf("install first control plane: %w", err)
	}
	if err := waitForAPI(ctx, runner, primary, access, 5*time.Minute); err != nil {
		return nil, err
	}
	remaining := machines.Spec.Machines[1:]
	if len(remaining) > 0 {
		if err := log("info", fmt.Sprintf("Joining %d additional Kubernetes nodes", len(remaining))); err != nil {
			return nil, err
		}
		if err := runAll(ctx, runner, remaining, access, func(machine machine, index int) string {
			role := "agent"
			if index+1 < spec.ControlPlanes {
				role = "server"
			}
			return installCommandForSpec(spec, role, managedNodeName(spec, index+1), server, token, false, machineLabels(spec, index+1))
		}); err != nil {
			return nil, fmt.Errorf("join Kubernetes nodes: %w", err)
		}
	}
	if spec.Networking == "cilium" {
		if err := log("info", "Installing Cilium, Hubble and the ClusterMesh API server"); err != nil {
			return nil, err
		}
		if err := installCilium(ctx, runner, primary, access, spec); err != nil {
			return nil, err
		}
		if err := log("info", "Cilium, Hubble and the ClusterMesh API server are ready"); err != nil {
			return nil, err
		}
	}
	inventory, err := waitForInventory(ctx, runner, primary, access, spec.ClusterName, len(machines.Spec.Machines), 5*time.Minute)
	if err != nil {
		return nil, err
	}
	if err := validateInventoryTopology(inventory, machines.Spec.Machines, spec); err != nil {
		return nil, err
	}
	if err := validateInventoryPools(inventory, spec); err != nil {
		return nil, err
	}
	if registry.Enabled {
		if err := warmRegistryProfile(ctx, runner, machines, access, registry, spec, log); err != nil {
			return nil, err
		}
	}
	kubeconfig, err := runner.Run(ctx, primary, access, "sudo cat /etc/rancher/k3s/k3s.yaml")
	if err != nil {
		return nil, fmt.Errorf("read kubeconfig: %w", err)
	}
	kubeconfig = strings.ReplaceAll(kubeconfig, "https://127.0.0.1:6443", server)
	kubeconfig = strings.ReplaceAll(kubeconfig, "https://localhost:6443", server)
	kubeconfig, err = kubeconfigutil.WithIdentity(kubeconfig, spec.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("name kubeconfig identity: %w", err)
	}
	if err := validateKubeconfig(kubeconfig, server); err != nil {
		return nil, err
	}
	registryHost := ""
	if registry.Enabled {
		registryHost = registry.Endpoint.Spec.Host
	}
	result := clusterResult{
		ClusterConnection: clusterConnection{APIVersion: clusterAPIVersion, Kind: "ClusterConnection", Metadata: clusterConnectionMetadata{Name: spec.ClusterName, Version: k3sVersion}, Spec: clusterConnectionSpec{PodCIDR: spec.PodCIDR, ServiceCIDR: spec.ServiceCIDR, Networking: spec.Networking, ClusterID: spec.ClusterID, Distribution: "k3s", Server: server, Kubeconfig: kubeconfig, RegistryHost: registryHost, RegistryProject: managedcomponents.ExistingProject(registry.Credential.Spec.Project)}},
		ClusterInventory:  inventory,
	}
	return json.Marshal(result)
}

func (p Plugin) Verify(ctx context.Context, step domain.PlanStep, raw json.RawMessage, log plugins.Logger) (domain.HealthReport, error) {
	spec, machines, access, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	if step.Cleanup {
		command := absentCommand(installedFiles)
		if err := runAll(ctx, p.runner(), machines.Spec.Machines, access, func(machine, int) string { return command }); err != nil {
			return unhealthy("K3s cleanup verification failed: "+err.Error(), "installation", "present"), nil
		}
		if err := log("info", "K3s binaries and services are absent from every machine"); err != nil {
			return domain.HealthReport{}, err
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "K3s was removed from every machine", Checks: map[string]string{"machines": strconv.Itoa(len(machines.Spec.Machines)), "installation": "absent"}}, nil
	}
	var result clusterResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return domain.HealthReport{}, err
	}
	primary := machines.Spec.Machines[0]
	server := "https://" + net.JoinHostPort(primary.Address, "6443")
	if result.ClusterConnection.APIVersion != clusterAPIVersion || result.ClusterConnection.Kind != "ClusterConnection" || result.ClusterConnection.Metadata.Name != spec.ClusterName || !validResultVersion(spec, result.ClusterConnection.Metadata.Version) || result.ClusterConnection.Spec.Distribution != "k3s" || result.ClusterConnection.Spec.Server != server {
		return unhealthy("Cluster connection identity does not match the validated plan", "connection", "invalid"), nil
	}
	if err := validateKubeconfig(result.ClusterConnection.Spec.Kubeconfig, server); err != nil {
		return unhealthy(err.Error(), "kubeconfig", "invalid"), nil
	}
	inventory, err := readInventory(ctx, p.runner(), primary, access, spec.ClusterName)
	if err != nil {
		return unhealthy("Kubernetes API health check failed: "+err.Error(), "api", "unhealthy"), nil
	}
	if err := validateInventory(inventory, len(machines.Spec.Machines), result.ClusterConnection.Metadata.Version); err != nil {
		return unhealthy(err.Error(), "nodes", "unhealthy"), nil
	}
	if err := validateInventoryTopology(inventory, machines.Spec.Machines, spec); err != nil {
		return unhealthy(err.Error(), "nodes", "mismatch"), nil
	}
	if err := validateInventoryPools(inventory, spec); err != nil {
		return unhealthy(err.Error(), "nodePools", "mismatch"), nil
	}
	registry, err := resolveRegistry(step, spec)
	if err != nil {
		return unhealthy(err.Error(), "registry", "invalid"), nil
	}
	if registry.Enabled {
		if err := verifyRegistryProfile(ctx, p.runner(), machines, access, registry); err != nil {
			return unhealthy(err.Error(), "registry", "unhealthy"), nil
		}
	}
	if len(result.ClusterInventory.Spec.Nodes) != len(inventory.Spec.Nodes) {
		return unhealthy("Persisted cluster inventory is incomplete", "inventory", "invalid"), nil
	}
	if err := log("info", "Kubernetes API, node readiness, version and kubeconfig are verified"); err != nil {
		return domain.HealthReport{}, err
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "Kubernetes cluster is ready for managed components", Checks: map[string]string{"api": "ready", "nodes": strconv.Itoa(len(inventory.Spec.Nodes)), "version": inventory.Spec.Version, "kubeconfig": "verified"}}, nil
}

func (p Plugin) Cleanup(ctx context.Context, step domain.PlanStep, _ json.RawMessage, log plugins.Logger) error {
	_, machines, access, err := resolve(step)
	if err != nil {
		return err
	}
	if err := log("warning", "Removing the incomplete K3s installation from the reserved machines"); err != nil {
		return err
	}
	// A failed uninstall script stops the cleanup with its output. A binary without its
	// script, from an installation stopped early, is removed with its services.
	command := "if [ -x /usr/local/bin/k3s-agent-uninstall.sh ]; then sudo /usr/local/bin/k3s-agent-uninstall.sh || { echo 'the K3s agent uninstall script failed'; exit 1; }; " +
		"elif [ -x /usr/local/bin/k3s-uninstall.sh ]; then sudo /usr/local/bin/k3s-uninstall.sh || { echo 'the K3s uninstall script failed'; exit 1; }; " +
		"elif [ -e /usr/local/bin/k3s ]; then sudo systemctl disable --now k3s k3s-agent 2>/dev/null; sudo rm -f /usr/local/bin/k3s /etc/systemd/system/k3s.service /etc/systemd/system/k3s-agent.service; sudo systemctl daemon-reload; fi; sudo rm -f /etc/rancher/k3s/registries.yaml /etc/rancher/k3s/kubephos-registry-ca.crt /usr/local/share/ca-certificates/kubephos-registry-ca.crt; sudo update-ca-certificates >/dev/null; if [ -e " + imageBuildProfilePath + " ]; then sudo apparmor_parser -R " + imageBuildProfilePath + " 2>/dev/null || true; sudo rm -f " + imageBuildProfilePath + "; fi; sudo rm -rf " + gvisorFiles
	return runAll(ctx, p.runner(), machines.Spec.Machines, access, func(machine, int) string { return command })
}

func (p Plugin) runner() commandRunner {
	if p.Runner != nil {
		return p.Runner
	}
	return newSSHRunner()
}

func resolve(step domain.PlanStep) (Spec, machineSet, machineAccess, error) {
	var spec Spec
	if err := json.Unmarshal(step.Input, &spec); err != nil {
		return Spec{}, machineSet{}, machineAccess{}, err
	}
	machineValue, ok := step.ResolvedInputs["machines"]
	if !ok {
		return Spec{}, machineSet{}, machineAccess{}, errors.New("verified MachineSet input is unavailable")
	}
	accessValue, ok := step.ResolvedInputs["machine-access"]
	if !ok {
		return Spec{}, machineSet{}, machineAccess{}, errors.New("verified MachineAccess input is unavailable")
	}
	var machines machineSet
	if err := json.Unmarshal(machineValue.Value, &machines); err != nil {
		return Spec{}, machineSet{}, machineAccess{}, err
	}
	var access machineAccess
	if err := json.Unmarshal(accessValue.Value, &access); err != nil {
		return Spec{}, machineSet{}, machineAccess{}, err
	}
	return spec, machines, access, nil
}

func resolveRegistry(step domain.PlanStep, spec Spec) (registryProfile, error) {
	if spec.RegistryEndpointRef == "" && spec.RegistryCredentialRef == "" {
		return registryProfile{}, nil
	}
	endpointValue, endpointOK := step.ResolvedInputs["registry-endpoint"]
	credentialValue, credentialOK := step.ResolvedInputs["registry-credential"]
	if !endpointOK || !credentialOK || endpointValue.ID != spec.RegistryEndpointRef || credentialValue.ID != spec.RegistryCredentialRef || endpointValue.Type != "RegistryEndpoint" || endpointValue.Version != "v1alpha1" || credentialValue.Type != "RegistryCredential" || credentialValue.Version != "v1alpha1" || !credentialValue.Sensitive {
		return registryProfile{}, errors.New("verified managed registry artifacts are unavailable or incompatible")
	}
	var endpoint registryEndpoint
	var credential registryCredential
	if err := json.Unmarshal(endpointValue.Value, &endpoint); err != nil {
		return registryProfile{}, errors.New("managed registry endpoint is invalid")
	}
	if err := json.Unmarshal(credentialValue.Value, &credential); err != nil {
		return registryProfile{}, errors.New("managed registry credential is invalid")
	}
	if endpoint.APIVersion != clusterAPIVersion || endpoint.Kind != "RegistryEndpoint" || endpoint.Spec.Protocol != "oci" || endpoint.Spec.Insecure || endpoint.Spec.Host == "" || endpoint.Spec.URL != "https://"+endpoint.Spec.Host || !strings.Contains(endpoint.Spec.CABundle, "BEGIN CERTIFICATE") || credential.APIVersion != clusterAPIVersion || credential.Kind != "RegistryCredential" || credential.Spec.Server != endpoint.Spec.Host || credential.Spec.Username == "" || credential.Spec.Password == "" {
		return registryProfile{}, errors.New("managed registry identity, TLS or credential does not satisfy the cluster contract")
	}
	endpoint.Spec.Mirrors = mergeManagedMirrors(endpoint.Spec.URL, endpoint.Spec.Mirrors)
	for _, mirror := range endpoint.Spec.Mirrors {
		if !validRegistrySource(mirror.Source) || mirror.Endpoint != endpoint.Spec.URL || !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}/$`).MatchString(mirror.RewritePrefix) || !validRegistryProbe(mirror.Probe) {
			return registryProfile{}, errors.New("managed registry mirror profile is invalid")
		}
	}
	return registryProfile{Endpoint: endpoint, Credential: credential, Enabled: true}, nil
}

func mergeManagedMirrors(endpoint string, declared []registryMirror) []registryMirror {
	values := append([]registryMirror(nil), declared...)
	present := make(map[string]bool, len(values))
	for _, mirror := range values {
		present[mirror.Source] = true
	}
	for _, mirror := range legacyManagedMirrors(endpoint) {
		if !present[mirror.Source] {
			values = append(values, mirror)
		}
	}
	return values
}

func registryConfiguration(profile registryProfile) ([]byte, error) {
	mirrors := map[string]any{}
	for _, mirror := range profile.Endpoint.Spec.Mirrors {
		mirrors[mirror.Source] = map[string]any{"endpoint": []string{mirror.Endpoint}, "rewrite": map[string]string{"^(.*)": mirror.RewritePrefix + "$1"}}
	}
	configuration := map[string]any{
		"mirrors": mirrors,
		"configs": map[string]any{profile.Endpoint.Spec.Host: map[string]any{
			"auth": map[string]string{"username": profile.Credential.Spec.Username, "password": profile.Credential.Spec.Password},
			"tls":  map[string]string{"ca_file": "/etc/rancher/k3s/kubephos-registry-ca.crt"},
		}},
	}
	return yaml.Marshal(configuration)
}

func registryConfigurationCommand(profile registryProfile) (string, error) {
	raw, err := registryConfiguration(profile)
	if err != nil {
		return "", err
	}
	ca := base64.StdEncoding.EncodeToString([]byte(profile.Endpoint.Spec.CABundle))
	config := base64.StdEncoding.EncodeToString(raw)
	return "sudo install -d -m 0755 /etc/rancher/k3s; printf %s " + shellQuote(ca) + " | base64 -d | sudo tee /etc/rancher/k3s/kubephos-registry-ca.crt /usr/local/share/ca-certificates/kubephos-registry-ca.crt >/dev/null; printf %s " + shellQuote(config) + " | base64 -d | sudo tee /etc/rancher/k3s/registries.yaml >/dev/null; sudo chmod 0600 /etc/rancher/k3s/registries.yaml; sudo update-ca-certificates >/dev/null", nil
}

func legacyManagedMirrors(endpoint string) []registryMirror {
	values := managedregistry.Catalog()
	mirrors := make([]registryMirror, 0, len(values))
	for _, value := range values {
		mirrors = append(mirrors, registryMirror{Source: value.Source, Endpoint: endpoint, RewritePrefix: value.Project + "/", Probe: value.Repository + ":" + value.Reference})
	}
	return mirrors
}

func validRegistrySource(value string) bool {
	return regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::[0-9]{1,5})?$`).MatchString(value)
}

func validRegistryProbe(value string) bool {
	return regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,254}:[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`).MatchString(value)
}

func verifyRegistryProfile(ctx context.Context, runner commandRunner, machines machineSet, access machineAccess, profile registryProfile) error {
	commands := registryVerificationCommands(profile)
	command := strings.Join(commands, " && ")
	if err := runAll(ctx, runner, machines.Spec.Machines, access, func(machine, int) string { return command }); err != nil {
		return fmt.Errorf("managed registry verification failed: %w", err)
	}
	return nil
}

func registryVerificationCommands(profile registryProfile) []string {
	commands := []string{
		"sudo test -s /etc/rancher/k3s/registries.yaml",
		"sudo test -s /etc/rancher/k3s/kubephos-registry-ca.crt",
		"sudo systemctl cat k3s k3s-agent 2>/dev/null | grep -q -- '--disable-default-registry-endpoint'",
		"curl --connect-timeout 5 --max-time 15 --cacert /etc/rancher/k3s/kubephos-registry-ca.crt -fsS -u " + shellQuote(profile.Credential.Spec.Username+":"+profile.Credential.Spec.Password) + " " + shellQuote(profile.Endpoint.Spec.URL+"/v2/") + " >/dev/null",
	}

	return commands
}

// Each pull runs in a subshell so retry state cannot affect the other probes.
// Retry transport failures while preserving permanent registry errors and exit codes.
// A Harbor proxy-cache project answers NotFound when its upstream fetch fails, so a
// resolve miss through the mirror is retried too; "manifest unknown" stays permanent.
func registryPullCommand(image string) string {
	return `(attempt=1; while :; do
  if pull_output=$(sudo k3s crictl pull ` + shellQuote(image) + ` 2>&1); then
    exit 0
  else
    pull_status=$?
  fi
  printf '%s\n' "$pull_output" >&2
  case "$pull_output" in
    *"code = Unavailable"*|*"EOF"*|*"connection refused"*|*"connection reset"*|*"context deadline exceeded"*|*"i/o timeout"*|*"code = NotFound"*"failed to resolve reference"*) ;;
    *) exit "$pull_status" ;;
  esac
  if [ "$attempt" -ge 5 ]; then exit "$pull_status"; fi
  printf 'Transient image pull failure; retrying attempt %s/5\n' "$((attempt + 1))" >&2
  sleep "$((attempt * 5))"
  attempt=$((attempt + 1))
done)`
}

func validateMachineArtifacts(machines machineSet, access machineAccess) error {
	if machines.APIVersion != clusterAPIVersion || machines.Kind != "MachineSet" || len(machines.Spec.Machines) == 0 {
		return errors.New("machine topology identity is invalid")
	}
	if access.APIVersion != clusterAPIVersion || access.Kind != "MachineAccess" || access.Spec.Algorithm != "ssh-ed25519" {
		return errors.New("machine access identity is invalid")
	}
	signer, err := ssh.ParsePrivateKey([]byte(access.Spec.PrivateKey))
	if err != nil {
		return errors.New("machine access private key is invalid")
	}
	if strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) != strings.TrimSpace(access.Spec.PublicKey) {
		return errors.New("machine access key pair does not match")
	}
	seenNames := map[string]bool{}
	seenAddresses := map[string]bool{}
	for _, value := range machines.Spec.Machines {
		address := net.ParseIP(value.Address)
		if value.Name == "" || seenNames[value.Name] || seenAddresses[value.Address] || address == nil || address.To4() == nil || address.IsLoopback() || address.IsLinkLocalUnicast() || value.SSHPort != 22 || value.SSHUser == "" || value.State != "running" {
			return fmt.Errorf("machine %q is invalid or duplicated", value.Name)
		}
		seenNames[value.Name] = true
		seenAddresses[value.Address] = true
	}
	return nil
}

func validatePoolConfiguration(spec Spec) error {
	if spec.Autoscaling && !spec.Reconcile {
		return errors.New("Node autoscaling requires topology reconciliation.")
	}
	if len(spec.NodePools) == 0 && len(spec.ControlPlaneZones) == 0 {
		return nil
	}
	if len(spec.ControlPlaneZones) == 0 {
		return errors.New("at least one control plane zone is required")
	}
	label := regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	seenPools := map[string]bool{}
	management := 0
	for _, pool := range spec.NodePools {
		if err := placement.ValidatePool(placement.PoolSettings{Labels: pool.Labels, Taints: pool.Taints}); err != nil {
			return fmt.Errorf("node pool %s: %w", pool.Name, err)
		}
		if pool.Role != "application" && len(pool.Taints) > 0 {
			return fmt.Errorf("Taints are supported only for application pools.")
		}
		if !validPoolLabels(pool.Labels) {
			return fmt.Errorf("node pool %q has invalid or reserved labels", pool.Name)
		}
		if !label.MatchString(pool.Name) || pool.Name == "control-plane" || seenPools[pool.Name] {
			return fmt.Errorf("node pool name %q is invalid or duplicated", pool.Name)
		}
		if len(fmt.Sprintf("%s-%s-%d", spec.ClusterName, pool.Name, pool.Count)) > 63 {
			return fmt.Errorf("cluster and node pool names produce Kubernetes node names longer than 63 characters")
		}
		seenPools[pool.Name] = true
		if pool.Role != "management" && pool.Role != "application" {
			return fmt.Errorf("node pool %q has an unsupported role", pool.Name)
		}
		if pool.Count < 1 || pool.Count > 12 || len(pool.Zones) == 0 {
			return fmt.Errorf("node pool %q requires capacity and at least one zone", pool.Name)
		}
		if pool.Role == "management" {
			management++
		}
		seenZones := map[string]bool{}
		for _, zone := range pool.Zones {
			if !label.MatchString(zone) || seenZones[zone] {
				return fmt.Errorf("node pool %q has an invalid or duplicated zone", pool.Name)
			}
			seenZones[zone] = true
		}
	}
	if management != 1 {
		return errors.New("exactly one management node pool is required")
	}
	return nil
}

func validatePoolCapacity(spec Spec, machineCount int) error {
	if len(spec.NodePools) == 0 && len(spec.ControlPlaneZones) == 0 {
		return nil
	}
	workers := 0
	for _, pool := range spec.NodePools {
		workers += pool.Count
	}
	if spec.ControlPlanes+workers != machineCount {
		return fmt.Errorf("the topology has %d machines but control plane and node pools require %d", machineCount, spec.ControlPlanes+workers)
	}
	return nil
}

func machineLabels(spec Spec, position int) map[string]string {
	if len(spec.NodePools) == 0 && len(spec.ControlPlaneZones) == 0 {
		return nil
	}
	if position < spec.ControlPlanes {
		return ciliumPoolLabels(spec, map[string]string{"kubephos.dev/pool": "control-plane", "kubephos.dev/role": "control-plane", "topology.kubernetes.io/zone": spec.ControlPlaneZones[position%len(spec.ControlPlaneZones)]}, nil)
	}
	worker := position - spec.ControlPlanes
	for _, pool := range spec.NodePools {
		if worker < pool.Count {
			return ciliumPoolLabels(spec, map[string]string{"kubephos.dev/pool": pool.Name, "kubephos.dev/role": pool.Role, "topology.kubernetes.io/zone": pool.Zones[worker%len(pool.Zones)]}, pool.Labels)
		}
		worker -= pool.Count
	}
	return nil
}

func managedNodeName(spec Spec, position int) string {
	pool := "control-plane"
	index := position + 1
	if position >= spec.ControlPlanes {
		pool = "worker"
		index = position - spec.ControlPlanes + 1
		worker := position - spec.ControlPlanes
		for _, candidate := range spec.NodePools {
			if worker < candidate.Count {
				pool = candidate.Name
				index = worker + 1
				break
			}
			worker -= candidate.Count
		}
	}
	return fmt.Sprintf("%s-%s-%d", spec.ClusterName, pool, index)
}

func validateInventoryPools(inventory clusterInventory, spec Spec) error {
	if len(spec.NodePools) == 0 && len(spec.ControlPlaneZones) == 0 {
		return nil
	}
	expected := map[string]int{"control-plane": spec.ControlPlanes}
	expectedZones := map[string]map[string]int{"control-plane": {}}
	for index := 0; index < spec.ControlPlanes; index++ {
		expectedZones["control-plane"][spec.ControlPlaneZones[index%len(spec.ControlPlaneZones)]]++
	}
	for _, pool := range spec.NodePools {
		expected[pool.Name] = pool.Count
		expectedZones[pool.Name] = map[string]int{}
		for index := 0; index < pool.Count; index++ {
			expectedZones[pool.Name][pool.Zones[index%len(pool.Zones)]]++
		}
	}
	actual := map[string]int{}
	actualZones := map[string]map[string]int{}
	for _, node := range inventory.Spec.Nodes {
		if node.Pool == "" || node.Zone == "" {
			return fmt.Errorf("node %q is missing its managed pool or zone label", node.Name)
		}
		if node.Role == "control-plane" && node.Pool != "control-plane" || node.Role != "control-plane" && node.Pool == "control-plane" {
			return fmt.Errorf("node %q role and managed pool do not match", node.Name)
		}
		actual[node.Pool]++
		if actualZones[node.Pool] == nil {
			actualZones[node.Pool] = map[string]int{}
		}
		actualZones[node.Pool][node.Zone]++
	}
	if len(actual) != len(expected) {
		return errors.New("the Kubernetes node pool set does not match the validated configuration")
	}
	for pool, count := range expected {
		if actual[pool] != count {
			return fmt.Errorf("node pool %q has %d nodes instead of %d", pool, actual[pool], count)
		}
		if len(actualZones[pool]) != len(expectedZones[pool]) {
			return fmt.Errorf("node pool %q zones do not match the validated layout", pool)
		}
		for zone, zoneCount := range expectedZones[pool] {
			if actualZones[pool][zone] != zoneCount {
				return fmt.Errorf("node pool %q zone %q has %d nodes instead of %d", pool, zone, actualZones[pool][zone], zoneCount)
			}
		}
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

func installCommand(role, nodeName, server, token string, first bool) string {
	return installCommandWithLabels(role, nodeName, server, token, first, nil)
}

func installCommandWithLabels(role, nodeName, server, token string, first bool, labels map[string]string) string {
	arguments := role + " --node-name " + shellQuote(nodeName) + " --disable-default-registry-endpoint"
	if role == "server" {
		arguments += " --node-taint " + shellQuote("node-role.kubernetes.io/control-plane:NoSchedule")
	}
	if first {
		host, _, _ := net.SplitHostPort(strings.TrimPrefix(server, "https://"))
		arguments += " --cluster-init --tls-san " + shellQuote(host)
	} else {
		arguments += " --server " + shellQuote(server)
	}
	prepare := automaticUpdatesOffCommand(600) + " &&\n" + NodeWatchLimitsCommand()
	if labels["kubephos.dev/role"] == "management" {
		labels = maps.Clone(labels)
		labels[imageBuildLabel] = "gvisor"
		prepare += " &&\n" + imageBuildProfileCommand() + " &&\n" + gvisorCommand()
		arguments += " --kubelet-arg " + shellQuote("pod-max-pids="+strconv.Itoa(managementPodProcesses))
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		arguments += " --node-label " + shellQuote(key+"="+labels[key])
	}
	return prepare + " &&\n" + "curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=" + shellQuote(k3sVersion) + " K3S_TOKEN=" + shellQuote(token) + " sh -s - " + arguments
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

// installedFiles are the files a K3s installation of KubePhos leaves on a machine.
var installedFiles = []string{"/usr/local/bin/k3s", "/etc/systemd/system/k3s.service", "/etc/systemd/system/k3s-agent.service", "/etc/rancher/k3s/registries.yaml", "/etc/rancher/k3s/kubephos-registry-ca.crt", "/usr/local/share/ca-certificates/kubephos-registry-ca.crt", imageBuildProfilePath, "/usr/local/bin/runsc", containerdTemplate}

// absentCommand succeeds when none of paths exists, and otherwise fails naming those left.
func absentCommand(paths []string) string {
	return "left=''; for path in " + strings.Join(paths, " ") + "; do if [ -e \"$path\" ]; then left=\"$left $path\"; fi; done; " +
		"if [ -n \"$left\" ]; then echo \"still present:$left\"; exit 1; fi"
}

func runAll(ctx context.Context, runner commandRunner, machines []machine, access machineAccess, command func(machine, int) string) error {
	var group sync.WaitGroup
	failures := make(chan error, len(machines))
	for index, value := range machines {
		group.Add(1)
		go func(index int, value machine) {
			defer group.Done()
			if _, err := runner.Run(ctx, value, access, command(value, index)); err != nil {
				failures <- fmt.Errorf("%s: %w", value.Name, err)
			}
		}(index, value)
	}
	group.Wait()
	close(failures)
	var values []error
	for err := range failures {
		values = append(values, err)
	}
	return errors.Join(values...)
}

func waitForAPI(ctx context.Context, runner commandRunner, primary machine, access machineAccess, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := runner.Run(ctx, primary, access, "sudo k3s kubectl get --raw=/readyz"); err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("Kubernetes API did not become ready")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func waitForInventory(ctx context.Context, runner commandRunner, primary machine, access machineAccess, name string, count int, timeout time.Duration, versions ...string) (clusterInventory, error) {
	deadline := time.Now().Add(timeout)
	for {
		inventory, err := readInventory(ctx, runner, primary, access, name)
		if err == nil && validateInventory(inventory, count, versions...) == nil {
			return inventory, nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return clusterInventory{}, err
			}
			return clusterInventory{}, errors.New("Kubernetes nodes did not become ready")
		}
		select {
		case <-ctx.Done():
			return clusterInventory{}, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func readInventory(ctx context.Context, runner commandRunner, primary machine, access machineAccess, name string) (clusterInventory, error) {
	raw, err := runner.Run(ctx, primary, access, "sudo k3s kubectl get nodes -o json")
	if err != nil {
		return clusterInventory{}, err
	}
	var list kubernetesNodeList
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return clusterInventory{}, err
	}
	nodes := make([]clusterNode, 0, len(list.Items))
	for _, item := range list.Items {
		role := "worker"
		if _, ok := item.Metadata.Labels["node-role.kubernetes.io/control-plane"]; ok {
			role = "control-plane"
		}
		ready := false
		for _, condition := range item.Status.Conditions {
			if condition.Type == "Ready" && condition.Status == "True" {
				ready = true
			}
		}
		nodes = append(nodes, clusterNode{Name: item.Metadata.Name, Role: role, Pool: item.Metadata.Labels["kubephos.dev/pool"], Zone: nodePlacementLabel(item.Metadata.Labels), Ready: ready, Version: item.Status.NodeInfo.KubeletVersion})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })
	return clusterInventory{APIVersion: clusterAPIVersion, Kind: "ClusterInventory", Metadata: clusterInventoryMetadata{Name: name}, Spec: clusterInventorySpec{Distribution: "k3s", Version: inventoryVersion(nodes), Nodes: nodes}}, nil
}

func inventoryVersion(nodes []clusterNode) string {
	if len(nodes) == 0 {
		return ""
	}
	return nodes[0].Version
}

// Maintenance keeps the exact release already installed on managed clusters.
func validResultVersion(spec Spec, version string) bool {
	return version == k3sVersion || (spec.Reconcile && version == "v1.36.0+k3s1")
}

func validateInventory(inventory clusterInventory, count int, versions ...string) error {
	version := k3sVersion
	if len(versions) > 0 {
		version = versions[0]
	}

	if inventory.APIVersion != clusterAPIVersion || inventory.Kind != "ClusterInventory" || inventory.Spec.Distribution != "k3s" || inventory.Spec.Version != version || len(inventory.Spec.Nodes) != count {
		return errors.New("cluster inventory does not match the managed topology")
	}
	for _, node := range inventory.Spec.Nodes {
		if !node.Ready || node.Version != version {
			return fmt.Errorf("node %s is not ready on managed version %s", node.Name, version)
		}
	}
	return nil
}

func validateInventoryTopology(inventory clusterInventory, machines []machine, spec Spec) error {
	expected := make(map[string]string, len(machines))
	for index := range machines {
		role := "worker"
		if index < spec.ControlPlanes {
			role = "control-plane"
		}
		expected[managedNodeName(spec, index)] = role
	}
	for _, node := range inventory.Spec.Nodes {
		role, ok := expected[node.Name]
		if !ok || role != node.Role {
			return fmt.Errorf("node %s has an unexpected identity or role", node.Name)
		}
		delete(expected, node.Name)
	}
	if len(expected) != 0 {
		return errors.New("cluster inventory is missing machines from the validated topology")
	}
	return nil
}

func validateKubeconfig(value, server string) error {
	var config struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
		Clusters   []struct {
			Cluster struct {
				Server string `yaml:"server"`
			} `yaml:"cluster"`
		} `yaml:"clusters"`
		Users          []map[string]any `yaml:"users"`
		Contexts       []map[string]any `yaml:"contexts"`
		CurrentContext string           `yaml:"current-context"`
	}
	if err := yaml.Unmarshal([]byte(value), &config); err != nil || config.APIVersion != "v1" || config.Kind != "Config" || len(config.Clusters) == 0 || len(config.Users) == 0 || len(config.Contexts) == 0 || config.CurrentContext == "" {
		return errors.New("generated kubeconfig is invalid")
	}
	if config.Clusters[0].Cluster.Server != server {
		return errors.New("generated kubeconfig does not target the verified control plane")
	}
	return nil
}

type sshRunner struct {
	client *pluginssh.Client
}

func newSSHRunner() *sshRunner {
	return &sshRunner{client: pluginssh.New()}
}

func (r *sshRunner) Run(ctx context.Context, target machine, access machineAccess, command string) (string, error) {
	return r.client.Run(ctx, pluginssh.Target{Address: target.Address, Port: target.SSHPort, User: target.SSHUser}, access.Spec.PrivateKey, command)
}
