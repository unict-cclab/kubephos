// Package aiserver turns a dedicated machine into the AI server Angelo answers through:
// an open-source model server with one model from the KubePhos catalog, reachable only by KubePhos, over TLS
// with a pinned certificate, behind a generated API key. scripts.go holds the commands it
// runs on the machine and units.go the files it installs there.
package aiserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/modelai"
	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/internal/pluginssh"
)

const (
	pluginID    = "io.kubephos.assistant.model-server"
	artifactAPI = "artifacts.kubephos.dev/v1alpha1"
	port        = 8443
)

var (
	fingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	keyPattern         = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Plugin struct {
	Runner commandRunner
}

type Invocation struct {
	Input json.RawMessage `json:"input"`
}

type Spec struct {
	MachineSetRef    string `json:"machineSetRef"`
	MachineAccessRef string `json:"machineAccessRef"`
	Model            string `json:"model"`
}

// stepInput carries a random marker, so cleanup only ever removes what this step installed.
type stepInput struct {
	Spec
	Marker string `json:"marker"`
}

type machineSet struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		NetworkCIDR string    `json:"networkCIDR"`
		Machines    []machine `json:"machines"`
	} `json:"spec"`
}

type machine struct {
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

// ModelServer is the result artifact: where Angelo reaches the server and how it proves
// it is talking to it. The output is stored encrypted, as it holds the API key.
type ModelServer struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   modelServerMeta `json:"metadata"`
	Spec       ModelServerSpec `json:"spec"`
}

type modelServerMeta struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type ModelServerSpec struct {
	BaseURL           string `json:"baseUrl"`
	Model             string `json:"model"`
	APIKey            string `json:"apiKey"`
	CertificateSHA256 string `json:"certificateSha256"`
}

type result struct {
	ModelServer ModelServer `json:"modelServer"`
}

type commandRunner interface {
	Run(context.Context, machine, machineAccess, string) (string, error)
	// Stream runs a command and hands on each line it prints as soon as it is complete.
	Stream(context.Context, machine, machineAccess, string, func(string)) (string, error)
}

var schemaDefinition = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["machineSetRef","machineAccessRef","model"],"properties":{"machineSetRef":{"type":"string","title":"AI server machine","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"MachineSet","x-kubephos-artifact-version":"v1alpha1"},"machineAccessRef":{"type":"string","title":"Machine access","format":"kubephos-artifact-ref","x-kubephos-artifact-type":"MachineAccess","x-kubephos-artifact-version":"v1alpha1"},"model":{"type":"string","title":"Model","enum":["qwen3-4b","qwen3-8b","qwen3-14b","qwen3-30b-a3b","qwen4-35b-a3b"]}}}`)

func (Plugin) Manifest() plugins.Manifest {
	return plugins.Manifest{
		ID: pluginID, Name: "AI server for Angelo", Version: "0.1.0",
		Description:     "Installs an open-source model server with a pinned model on a dedicated machine, reachable only by KubePhos over pinned TLS.",
		Schema:          schemaDefinition,
		ArtifactInputs:  []domain.ArtifactContract{{Type: "MachineSet", Version: "v1alpha1"}, {Type: "MachineAccess", Version: "v1alpha1"}},
		ArtifactOutputs: []domain.ArtifactContract{{Type: "ModelServerEndpoint", Version: "v1alpha1"}},
		Capabilities:    []string{"assistant.model-server.provision", "assistant.model-server.cleanup", "lifecycle.cleanup"},
		Permissions:     []string{"network.ssh", "network.egress"},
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
		return invalid(report, "machineSetRef", "Select a verified dedicated machine topology.")
	}
	if !strings.HasPrefix(spec.MachineAccessRef, "art_") || spec.MachineAccessRef == spec.MachineSetRef {
		return invalid(report, "machineAccessRef", "Select the matching encrypted machine access artifact.")
	}
	model, ok := modelai.FindModel(spec.Model)
	if !ok {
		return invalid(report, "model", "Choose a model from the KubePhos catalog.")
	}
	report.Issues = append(report.Issues, domain.ValidationIssue{Level: "info", Message: fmt.Sprintf("KubePhos will install the model server %s and %s (%.1f GB) after checking the machine.", serverVersion, model.Name, float64(model.SizeBytes)/1e9)})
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
	if _, ok := modelai.FindModel(spec.Model); !ok {
		return domain.Plan{}, errors.New("the model is not in the KubePhos catalog")
	}
	marker := make([]byte, 16)
	if _, err := rand.Read(marker); err != nil {
		return domain.Plan{}, err
	}
	input, err := json.Marshal(stepInput{Spec: spec, Marker: hex.EncodeToString(marker)})
	if err != nil {
		return domain.Plan{}, err
	}
	return domain.Plan{PluginID: pluginID, Steps: []domain.PlanStep{{
		ID: "install-ai-server", Name: "Install and verify the AI server", Input: input, Mutating: true,
		ArtifactInputs: []domain.ArtifactInput{
			{Name: "machines", Type: "MachineSet", Version: "v1alpha1", ArtifactID: spec.MachineSetRef},
			{Name: "machine-access", Type: "MachineAccess", Version: "v1alpha1", ArtifactID: spec.MachineAccessRef},
		},
		Outputs: []domain.ArtifactOutput{{Name: "model-server", Type: "ModelServerEndpoint", Version: "v1alpha1", MediaType: "application/json", Source: "/modelServer", Sensitive: true}},
	}}}, nil
}

func (plugin Plugin) Precheck(ctx context.Context, step domain.PlanStep, log plugins.Logger) (domain.HealthReport, error) {
	input, machines, access, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	if err := validateArtifacts(machines, access); err != nil {
		return unhealthy(err.Error(), "artifacts", "invalid"), nil
	}
	model, _ := modelai.FindModel(input.Model)
	command := installPrecheckCommand(model)
	if step.Cleanup {
		command = cleanupPrecheckCommand(input.Marker)
	} else if err := log("info", "Checking the machine's CPU, memory and disk, sudo access and the download sources"); err != nil {
		return domain.HealthReport{}, err
	}
	if _, err := plugin.runner().Run(ctx, machines.Spec.Machines[0], access, command); err != nil {
		return unhealthy("AI server precheck failed: "+err.Error(), "machine", "blocked"), nil
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The dedicated machine is ready for the AI server", Checks: map[string]string{"ssh": "verified", "sudo": "verified", "model": model.ID}}, nil
}

func (plugin Plugin) Execute(ctx context.Context, step domain.PlanStep, log plugins.Logger) (json.RawMessage, error) {
	input, machines, access, err := resolve(step)
	if err != nil {
		return nil, err
	}
	model, ok := modelai.FindModel(input.Model)
	if !ok {
		return nil, errors.New("the model is not in the KubePhos catalog")
	}
	target := machines.Spec.Machines[0]
	if err := log("info", fmt.Sprintf("Installing the model server %s and downloading %s (%.1f GB); both are checked against their SHA-256 before use", serverVersion, model.Name, float64(model.SizeBytes)/1e9)); err != nil {
		return nil, err
	}
	output, err := plugin.runner().Stream(ctx, target, access, installCommand(input.Marker, target.Address, model), reportProgress(log))
	if err != nil {
		return nil, err
	}
	fingerprint, key, err := parseInstallOutput(output)
	if err != nil {
		return nil, err
	}
	return json.Marshal(result{ModelServer: ModelServer{
		APIVersion: artifactAPI, Kind: "ModelServerEndpoint",
		Metadata: modelServerMeta{Name: target.Name, Version: serverVersion},
		Spec:     ModelServerSpec{BaseURL: baseURL(target.Address), Model: model.ID, APIKey: key, CertificateSHA256: fingerprint},
	}})
}

func (plugin Plugin) Verify(ctx context.Context, step domain.PlanStep, raw json.RawMessage, log plugins.Logger) (domain.HealthReport, error) {
	input, machines, access, err := resolve(step)
	if err != nil {
		return domain.HealthReport{}, err
	}
	target := machines.Spec.Machines[0]
	if step.Cleanup {
		if _, err := plugin.runner().Run(ctx, target, access, removedCommand()); err != nil {
			return unhealthy("AI server cleanup verification failed: "+err.Error(), "managedFiles", "present"), nil
		}
		return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The AI server, its model and its firewall rules were removed", Checks: map[string]string{"managedFiles": "absent"}}, nil
	}
	var value result
	if err := json.Unmarshal(raw, &value); err != nil {
		return domain.HealthReport{}, err
	}
	server := value.ModelServer
	if server.APIVersion != artifactAPI || server.Kind != "ModelServerEndpoint" || server.Metadata.Version != serverVersion || server.Spec.BaseURL != baseURL(target.Address) || server.Spec.Model != input.Model || !fingerprintPattern.MatchString(server.Spec.CertificateSHA256) || !keyPattern.MatchString(server.Spec.APIKey) {
		return unhealthy("The AI server endpoint does not match the validated plan", "artifact", "invalid"), nil
	}
	if err := log("info", modelai.ProgressMessage(98, "Asking the model a first question; loading it into memory can take a few minutes")); err != nil {
		return domain.HealthReport{}, err
	}
	if _, err := plugin.runner().Run(ctx, target, access, verifyCommand(input.Marker, server.Spec.Model, server.Spec.CertificateSHA256)); err != nil {
		return unhealthy("AI server health gate failed: "+err.Error(), "service", "unhealthy"), nil
	}
	return domain.HealthReport{Status: domain.HealthHealthy, Summary: "The AI server answers over pinned TLS with its API key", Checks: map[string]string{"service": "active", "firewall": "KubePhos only", "tls": "pinned", "model": server.Spec.Model, "version": serverVersion}}, nil
}

func (plugin Plugin) Cleanup(ctx context.Context, step domain.PlanStep, _ json.RawMessage, log plugins.Logger) error {
	input, machines, access, err := resolve(step)
	if err != nil {
		return err
	}
	if err := log("warning", "Removing the model server, its model, its keys and its firewall rules"); err != nil {
		return err
	}
	_, err = plugin.runner().Run(ctx, machines.Spec.Machines[0], access, cleanupCommand(input.Marker))
	return err
}

func (plugin Plugin) runner() commandRunner {
	if plugin.Runner != nil {
		return plugin.Runner
	}
	return &sshRunner{client: pluginssh.New()}
}

func baseURL(address string) string {
	return fmt.Sprintf("https://%s/v1", net.JoinHostPort(address, fmt.Sprint(port)))
}

// parseInstallOutput reads the last line the install script prints: the certificate
// fingerprint and the API key, both generated on the machine.
func parseInstallOutput(output string) (string, string, error) {
	fields := strings.Fields(lastLine(output))
	if len(fields) != 3 || fields[0] != "KUBEPHOS-AI-SERVER" || !fingerprintPattern.MatchString(fields[1]) || !keyPattern.MatchString(fields[2]) {
		return "", "", errors.New("the AI server did not report its certificate and API key")
	}
	return fields[1], fields[2], nil
}

func lastLine(value string) string {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func resolve(step domain.PlanStep) (stepInput, machineSet, machineAccess, error) {
	var input stepInput
	if err := json.Unmarshal(step.Input, &input); err != nil {
		return stepInput{}, machineSet{}, machineAccess{}, err
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(input.Marker) {
		return stepInput{}, machineSet{}, machineAccess{}, errors.New("the step marker is invalid")
	}
	machineValue, ok := step.ResolvedInputs["machines"]
	if !ok {
		return stepInput{}, machineSet{}, machineAccess{}, errors.New("verified MachineSet input is unavailable")
	}
	accessValue, ok := step.ResolvedInputs["machine-access"]
	if !ok {
		return stepInput{}, machineSet{}, machineAccess{}, errors.New("verified MachineAccess input is unavailable")
	}
	var machines machineSet
	if err := json.Unmarshal(machineValue.Value, &machines); err != nil {
		return stepInput{}, machineSet{}, machineAccess{}, err
	}
	var access machineAccess
	if err := json.Unmarshal(accessValue.Value, &access); err != nil {
		return stepInput{}, machineSet{}, machineAccess{}, err
	}
	return input, machines, access, nil
}

func validateArtifacts(machines machineSet, access machineAccess) error {
	if machines.APIVersion != artifactAPI || machines.Kind != "MachineSet" || len(machines.Spec.Machines) != 1 {
		return errors.New("the AI server requires one dedicated machine")
	}
	_, network, err := net.ParseCIDR(machines.Spec.NetworkCIDR)
	if err != nil || network.String() != machines.Spec.NetworkCIDR {
		return errors.New("machine topology does not contain a canonical managed network")
	}
	target := machines.Spec.Machines[0]
	address := net.ParseIP(target.Address)
	if target.Name == "" || target.SSHPort != 22 || target.SSHUser == "" || target.State != "running" || address == nil || address.To4() == nil || !network.Contains(address) {
		return errors.New("the dedicated AI server machine is invalid")
	}
	if access.APIVersion != artifactAPI || access.Kind != "MachineAccess" || access.Spec.Algorithm != "ssh-ed25519" {
		return errors.New("machine access identity is invalid")
	}
	signer, err := ssh.ParsePrivateKey([]byte(access.Spec.PrivateKey))
	if err != nil || strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) != strings.TrimSpace(access.Spec.PublicKey) {
		return errors.New("machine access key pair is invalid")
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

type sshRunner struct {
	client *pluginssh.Client
}

func (runner *sshRunner) Run(ctx context.Context, target machine, access machineAccess, command string) (string, error) {
	return runner.client.Run(ctx, sshTarget(target), access.Spec.PrivateKey, command)
}

func (runner *sshRunner) Stream(ctx context.Context, target machine, access machineAccess, command string, line func(string)) (string, error) {
	return runner.client.RunStreaming(ctx, sshTarget(target), access.Spec.PrivateKey, command, line)
}

func sshTarget(target machine) pluginssh.Target {
	return pluginssh.Target{Address: target.Address, Port: target.SSHPort, User: target.SSHUser}
}

// reportProgress turns the install script's progress markers, "KUBEPHOS-PROGRESS <percent>
// <detail>", into progress log lines. The script's other output, and markers that do not
// make a valid progress line, stay out of the log.
func reportProgress(log plugins.Logger) func(string) {
	return func(line string) {
		marker, ok := strings.CutPrefix(line, progressMarker+" ")
		if !ok {
			return
		}
		value, detail, _ := strings.Cut(marker, " ")
		percent, err := strconv.Atoi(value)
		if err != nil || percent < 0 || percent > 100 {
			return
		}
		message := modelai.ProgressMessage(percent, detail)
		if _, _, valid := modelai.ParseProgress(message); valid {
			_ = log("info", message)
		}
	}
}
