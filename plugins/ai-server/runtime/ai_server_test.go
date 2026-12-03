package aiserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/modelai"
	"kubephos.dev/kubephos/internal/schema"
)

const (
	fingerprint = "5f0e2b1c9a7d4e3f8a6b2c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f"
	apiKey      = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

func TestAIServerLifecycle(t *testing.T) {
	runner := &fakeRunner{}
	plugin := Plugin{Runner: runner}
	spec := json.RawMessage(`{"machineSetRef":"art_machines","machineAccessRef":"art_access","model":"qwen3-8b"}`)
	if report := plugin.Validate(context.Background(), Invocation{Input: spec}); !report.Valid {
		t.Fatalf("validation: %+v", report.Issues)
	}
	plan, err := plugin.Plan(context.Background(), spec)
	if err != nil {
		t.Fatal(err)
	}
	output := plan.Steps[0].Outputs[0]
	if output.Name != "model-server" || output.Type != "ModelServerEndpoint" || !output.Sensitive {
		t.Fatalf("the endpoint, which holds the API key, must be a sensitive output: %+v", output)
	}
	step := plan.Steps[0]
	step.ResolvedInputs = testArtifacts(t)
	logged := []string{}
	logs := func(_ string, message string) error { logged = append(logged, message); return nil }
	if health, err := plugin.Precheck(context.Background(), step, logs); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("precheck: %+v %v", health, err)
	}
	logged = nil
	value, err := plugin.Execute(context.Background(), step, logs)
	if err != nil {
		t.Fatal(err)
	}
	// Only the script's valid progress markers reach the log, as progress lines.
	if want := []string{logged[0], "Progress 2%: Installing system packages", "Progress 40%: Downloading the model: 2000 of 5030 MB"}; !reflect.DeepEqual(logged, want) {
		t.Fatalf("logs: %q", logged)
	}
	var decoded result
	if err := json.Unmarshal(value, &decoded); err != nil {
		t.Fatal(err)
	}
	if want := (ModelServerSpec{BaseURL: "https://10.10.0.21:8443/v1", Model: "qwen3-8b", APIKey: apiKey, CertificateSHA256: fingerprint}); decoded.ModelServer.Spec != want || decoded.ModelServer.Metadata.Version != serverVersion {
		t.Fatalf("endpoint: %+v", decoded.ModelServer)
	}
	if health, err := plugin.Verify(context.Background(), step, value, logs); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify: %+v %v", health, err)
	}
	// An endpoint that differs from the plan is never trusted.
	tampered := decoded
	tampered.ModelServer.Spec.BaseURL = "https://10.10.0.99:8443/v1"
	raw, _ := json.Marshal(tampered)
	if health, _ := plugin.Verify(context.Background(), step, raw, logs); health.Status != domain.HealthUnhealthy {
		t.Fatal("a tampered endpoint was accepted")
	}
	step.Cleanup = true
	if err := plugin.Cleanup(context.Background(), step, value, logs); err != nil {
		t.Fatal(err)
	}
	if err := plugin.Cleanup(context.Background(), step, value, logs); err != nil {
		t.Fatalf("cleanup must be idempotent: %v", err)
	}
	if health, err := plugin.Verify(context.Background(), step, nil, logs); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("cleanup verify: %+v %v", health, err)
	}
}

func TestPrecheckExplainsWhatTheMachineLacks(t *testing.T) {
	model, _ := modelai.FindModel("qwen3-30b-a3b")
	command := installPrecheckCommand(model)
	for _, want := range []string{"Qwen3 30B-A3B needs at least 8 CPU cores", "Qwen3 30B-A3B needs at least 24 GiB of memory", "Qwen3 30B-A3B needs 21 GiB of free disk", `test "$(nproc)" -ge 8`, "$2 >= 22649241", "$4 >= 22316067", "the model file is unreachable"} {
		if !strings.Contains(command, want) {
			t.Fatalf("precheck lacks %q", want)
		}
	}
}

// The install script is the security boundary of the server: verified downloads, a
// locked-down service, TLS, the key requirement and the firewall.
func TestInstallScriptIsLockedDown(t *testing.T) {
	model, _ := modelai.FindModel("qwen3-8b")
	script := installCommand("0123456789abcdef0123456789abcdef", "10.10.0.21", model)
	for _, want := range []string{
		serverSHA256, model.SHA256, "sha256sum -c", "--proto '\"'\"'=https'\"'\"'",
		"--tls-cert /etc/kubephos-ai/tls.crt", "--disable-web-ui", "--disable-gallery-endpoint", "--disable-backend-install", "--disable-runtime-settings", "--disable-metrics-endpoint", "--use-subtle-key-comparison", "--opaque-errors",
		"User=kubephos-ai", "NoNewPrivileges=yes", "CapabilityBoundingSet=", "ProtectSystem=strict", "ReadWritePaths=/var/lib/kubephos-ai",
		"tcp dport 8443 ip saddr $client accept", "tcp dport 8443 drop", "umask 077", "openssl rand -hex 32",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("install script lacks %q", want)
		}
	}
	for _, forbidden := range []string{" -k ", "--insecure", "curl -fsS -H \"Authorization", "Bearer $key\" http"} {
		if strings.Contains(script, forbidden) {
			t.Fatalf("install script contains %q", forbidden)
		}
	}
	if verify := verifyCommand("0123456789abcdef0123456789abcdef", "qwen3-8b", fingerprint); !strings.Contains(verify, "= 401") {
		t.Fatal("verification does not prove requests without the key are refused")
	}
}

// Every script must be valid bash, including the root part that runs through sudo.
func TestScriptsAreValidBash(t *testing.T) {
	model, _ := modelai.FindModel("qwen3-4b")
	marker := "0123456789abcdef0123456789abcdef"
	for name, command := range map[string]string{
		"precheck": installPrecheckCommand(model), "install": installCommand(marker, "10.10.0.21", model), "verify": verifyCommand(marker, model.ID, fingerprint),
		"cleanup precheck": cleanupPrecheckCommand(marker), "cleanup": cleanupCommand(marker), "removed": removedCommand(),
	} {
		parse := strings.Replace(command, `sudo -n env KUBEPHOS_CLIENT="$client" bash -c`, "bash -n -c", 1)
		if output, err := exec.Command("bash", "-n", "-c", parse).CombinedOutput(); err != nil {
			t.Fatalf("%s is not valid bash: %v %s", name, err, output)
		}
		if parse != command {
			if output, err := exec.Command("bash", "-c", parse).CombinedOutput(); err != nil {
				t.Fatalf("the root part of %s is not valid bash: %v %s", name, err, output)
			}
		}
	}
}

func TestInstallOutputMustCarryTheCertificateAndKey(t *testing.T) {
	if got, key, err := parseInstallOutput("apt output\nKUBEPHOS-AI-SERVER " + fingerprint + " " + apiKey + "\n"); err != nil || got != fingerprint || key != apiKey {
		t.Fatalf("valid output rejected: %v", err)
	}
	for _, invalid := range []string{"", "KUBEPHOS-AI-SERVER " + fingerprint, "KUBEPHOS-AI-SERVER short " + apiKey, "KUBEPHOS-AI-SERVER " + fingerprint + " " + apiKey + " extra"} {
		if _, _, err := parseInstallOutput(invalid); err == nil {
			t.Fatalf("invalid output accepted: %q", invalid)
		}
	}
}

func TestPackagedSchemaMatchesRuntimeAndCatalog(t *testing.T) {
	raw, err := os.ReadFile("../plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var descriptor struct {
		Spec struct {
			Schema map[string]any `yaml:"configurationSchema"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal(raw, &descriptor); err != nil {
		t.Fatal(err)
	}
	definition, _ := json.Marshal(descriptor.Spec.Schema)
	var packaged, runtime map[string]any
	_ = json.Unmarshal(definition, &packaged)
	if err := json.Unmarshal((Plugin{}).Manifest().Schema, &runtime); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(packaged, runtime) {
		t.Fatal("packaged schema differs from runtime")
	}
	enum := packaged["properties"].(map[string]any)["model"].(map[string]any)["enum"].([]any)
	ids := []any{}
	for _, model := range modelai.Models {
		ids = append(ids, model.ID)
	}
	if !reflect.DeepEqual(enum, ids) {
		t.Fatalf("schema models %v differ from the catalog %v", enum, ids)
	}
	input, _ := json.Marshal(Spec{MachineSetRef: "art_machines", MachineAccessRef: "art_access", Model: "qwen3-14b"})
	if issues, err := schema.Validate(definition, input); err != nil || len(issues) > 0 {
		t.Fatalf("valid input rejected: %v %+v", err, issues)
	}
}

func testArtifacts(t *testing.T) map[string]domain.ResolvedArtifact {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "test")
	if err != nil {
		t.Fatal(err)
	}
	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	machines := json.RawMessage(`{"apiVersion":"artifacts.kubephos.dev/v1alpha1","kind":"MachineSet","spec":{"networkCIDR":"10.10.0.0/24","machines":[{"name":"angelo-ai","address":"10.10.0.21","sshPort":22,"sshUser":"ubuntu","state":"running"}]}}`)
	access, _ := json.Marshal(map[string]any{"apiVersion": artifactAPI, "kind": "MachineAccess", "spec": map[string]string{"algorithm": "ssh-ed25519", "publicKey": strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic))), "privateKey": string(pem.EncodeToMemory(block))}})
	return map[string]domain.ResolvedArtifact{"machines": {Value: machines}, "machine-access": {Value: access}}
}

// fakeRunner plays the machine: it records commands and answers like a server would.
type fakeRunner struct {
	installed bool
}

func (runner *fakeRunner) Stream(ctx context.Context, target machine, access machineAccess, command string, line func(string)) (string, error) {
	output, err := runner.Run(ctx, target, access, command)
	for _, value := range strings.Split(strings.TrimSpace(output), "\n") {
		line(value)
	}
	return output, err
}

func (runner *fakeRunner) Run(_ context.Context, _ machine, _ machineAccess, command string) (string, error) {
	switch {
	case strings.Contains(command, "non-interactive sudo is unavailable"):
		return "", nil
	case strings.Contains(command, "openssl rand -hex 32"):
		runner.installed = true
		return "KUBEPHOS-PROGRESS 2 Installing system packages\nReading package lists...\nKUBEPHOS-PROGRESS 140 Too far\nKUBEPHOS-PROGRESS 40 Downloading the model: 2000 of 5030 MB\nKUBEPHOS-AI-SERVER " + fingerprint + " " + apiKey + "\n", nil
	case strings.Contains(command, "Reply with the word ready."):
		if !runner.installed {
			return "", errors.New("the model server is not running")
		}
		return "", nil
	case strings.Contains(command, "userdel kubephos-ai"):
		runner.installed = false
		return "", nil
	case strings.HasPrefix(command, "test ! -e /etc/kubephos-ai"):
		if runner.installed {
			return "", errors.New("managed files remain")
		}
		return "", nil
	default:
		return "", errors.New("unexpected command: " + command[:min(len(command), 60)])
	}
}
