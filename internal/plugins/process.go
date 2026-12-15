package plugins

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/managedcomponents"
	"kubephos.dev/kubephos/internal/schema"
)

type descriptor struct {
	APIVersion string `yaml:"apiVersion"`
	Kind       string `yaml:"kind"`
	Metadata   struct {
		ID          string `yaml:"id"`
		Name        string `yaml:"name"`
		Version     string `yaml:"version"`
		Description string `yaml:"description"`
	} `yaml:"metadata"`
	Spec struct {
		Protocol            string         `yaml:"protocol"`
		Provider            string         `yaml:"provider"`
		Commands            []string       `yaml:"commands"`
		ConfigurationSchema map[string]any `yaml:"configurationSchema"`
		CredentialSchemas   []struct {
			Kind        string         `yaml:"kind"`
			Name        string         `yaml:"name"`
			Description string         `yaml:"description"`
			Schema      map[string]any `yaml:"schema"`
		} `yaml:"credentialSchemas"`
		Artifacts struct {
			Inputs  []domain.ArtifactContract `yaml:"inputs"`
			Outputs []domain.ArtifactContract `yaml:"outputs"`
		} `yaml:"artifacts"`
		Targeting *struct {
			RequiredTrait string `yaml:"requiredTrait"`
		} `yaml:"targeting"`
		Permissions  []string `yaml:"permissions"`
		Capabilities []string `yaml:"capabilities"`
		// RequiredComponents names managed cluster components, such as chaos-mesh.
		RequiredComponents []string `yaml:"requiredComponents"`
		Runtime            struct {
			Executable string `yaml:"executable"`
			Image      string `yaml:"image"`
			Timeout    string `yaml:"timeout"`
		} `yaml:"runtime"`
	} `yaml:"spec"`
}

type Process struct {
	manifest    Manifest
	executable  string
	image       string
	runner      ContainerRunner
	timeout     time.Duration
	resolver    SecretResolver
	connections ConnectionResolver
	catalog     CatalogResolver
	secretKinds map[string]bool
}

const pluginLogLineLimit = 16 * 1024
const pluginLogByteLimit = 1 << 20
const pluginLogEventLimit = 1000
const pluginErrorLineLimit = 128
const pluginErrorMessageLimit = 2048
const pluginHandshakeTimeout = 60 * time.Second

var pluginIDExpression = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,126}[a-z0-9])?$`)
var providerExpression = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,78}[a-z0-9])?$`)
var versionExpression = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)
var capabilityExpression = regexp.MustCompile(`^[a-z][a-z0-9.-]*(?::[a-z0-9][a-z0-9._-]{0,79})?$`)
var artifactTypeExpression = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9.-]{0,127}$`)
var artifactVersionExpression = regexp.MustCompile(`^v[0-9]+(?:alpha[0-9]+|beta[0-9]+)?$`)
var targetTraitExpression = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
var ociNameExpression = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._-][a-z0-9]+)|(?::[0-9]+))*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*(?::[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?$`)

func LoadDirectory(directory string, resolver SecretResolver, connections ConnectionResolver, catalogResolver CatalogResolver, runners ...ContainerRunner) (*Registry, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	values := []Plugin{}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(directory, entry.Name(), "plugin.yaml")
		value, err := LoadProcess(path, resolver, connections, catalogResolver, runners...)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load %s: %w", path, err)
		}
		pluginID := value.Manifest().ID
		if seen[pluginID] {
			return nil, fmt.Errorf("plugin %q is declared more than once", pluginID)
		}
		seen[pluginID] = true
		values = append(values, value)
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("no plugins found in %s", directory)
	}
	return NewRegistry(values...), nil
}

func ValidatePackage(path string, runners ...ContainerRunner) (Manifest, error) {
	path, err := descriptorPath(path)
	if err != nil {
		return Manifest{}, err
	}
	plugin, err := LoadProcess(path, nil, nil, nil, runners...)
	if err != nil {
		return Manifest{}, err
	}
	return plugin.Manifest(), nil
}

func InspectPackage(path string) (Manifest, error) {
	path, err := descriptorPath(path)
	if err != nil {
		return Manifest{}, err
	}
	value, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	return InspectDefinition(value)
}

func descriptorPath(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return path, nil
	}
	candidates := []string{filepath.Join(path, "plugin.yaml"), filepath.Join(path, ".kubephos", "plugin.yaml")}
	found := []string{}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			found = append(found, candidate)
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if len(found) == 0 {
		return "", errors.New("plugin descriptor not found; expected plugin.yaml or .kubephos/plugin.yaml")
	}
	if len(found) > 1 {
		return "", errors.New("multiple plugin descriptors found; keep only plugin.yaml or .kubephos/plugin.yaml")
	}
	return found[0], nil
}

func LoadProcess(path string, resolver SecretResolver, connections ConnectionResolver, catalogResolver CatalogResolver, runners ...ContainerRunner) (*Process, error) {
	value, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return loadDefinition(value, filepath.Dir(path), resolver, connections, catalogResolver, true, runners...)
}

func LoadDefinition(value []byte, resolver SecretResolver, connections ConnectionResolver, catalogResolver CatalogResolver, runners ...ContainerRunner) (*Process, error) {
	return loadDefinition(value, "", resolver, connections, catalogResolver, true, runners...)
}

func InspectDefinition(value []byte) (Manifest, error) {
	plugin, err := loadDefinition(value, "", nil, nil, nil, false)
	if err != nil {
		return Manifest{}, err
	}
	return plugin.Manifest(), nil
}

func loadDefinition(value []byte, baseDirectory string, resolver SecretResolver, connections ConnectionResolver, catalogResolver CatalogResolver, verify bool, runners ...ContainerRunner) (*Process, error) {
	var definition descriptor
	decoder := yaml.NewDecoder(bytes.NewReader(value))
	decoder.KnownFields(true)
	if err := decoder.Decode(&definition); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, errors.New("plugin descriptor must contain one YAML document")
		}
		return nil, err
	}
	if definition.APIVersion != "plugins.kubephos.io/v1alpha1" || definition.Kind != "Plugin" || definition.Spec.Protocol != "v1alpha1" {
		return nil, errors.New("unsupported plugin contract")
	}
	if !pluginIDExpression.MatchString(definition.Metadata.ID) {
		return nil, errors.New("plugin id is invalid")
	}
	if strings.TrimSpace(definition.Metadata.Name) != definition.Metadata.Name || len(definition.Metadata.Name) == 0 || len(definition.Metadata.Name) > 120 {
		return nil, errors.New("plugin name is invalid")
	}
	if !versionExpression.MatchString(definition.Metadata.Version) {
		return nil, errors.New("plugin version is invalid")
	}
	if len(definition.Metadata.Description) > 500 {
		return nil, errors.New("plugin description is too long")
	}
	if definition.Spec.Provider != "" && !providerExpression.MatchString(definition.Spec.Provider) {
		return nil, errors.New("plugin provider is invalid")
	}
	for _, capability := range definition.Spec.Capabilities {
		if strings.HasPrefix(capability, "infrastructure.") && definition.Spec.Provider == "" {
			return nil, errors.New("infrastructure plugins must declare a provider")
		}
	}
	required := []string{"describe", "validate", "plan", "precheck", "execute", "verify", "status", "cancel", "cleanup"}
	commandSet := make(map[string]bool, len(definition.Spec.Commands))
	for _, command := range definition.Spec.Commands {
		if commandSet[command] || !contains(required, command) {
			return nil, fmt.Errorf("plugin command %q is invalid or duplicated", command)
		}
		commandSet[command] = true
	}
	for _, command := range required {
		if !commandSet[command] {
			return nil, fmt.Errorf("required command %q is missing", command)
		}
	}
	if err := validateManifestValues(definition.Spec.Capabilities, "capability"); err != nil {
		return nil, err
	}
	if err := validateManifestValues(definition.Spec.Permissions, "permission"); err != nil {
		return nil, err
	}
	if err := validateArtifactContracts(definition.Spec.Artifacts.Inputs, "input"); err != nil {
		return nil, err
	}
	if err := validateArtifactContracts(definition.Spec.Artifacts.Outputs, "output"); err != nil {
		return nil, err
	}
	hasTargetBinding := false
	for _, input := range definition.Spec.Artifacts.Inputs {
		if input.Type == "TargetBinding" {
			hasTargetBinding = true
		}
	}
	if hasTargetBinding && (definition.Spec.Targeting == nil || !targetTraitExpression.MatchString(definition.Spec.Targeting.RequiredTrait)) {
		return nil, errors.New("plugins consuming TargetBinding must declare a valid targeting.requiredTrait")
	}
	if !hasTargetBinding && definition.Spec.Targeting != nil {
		return nil, errors.New("targeting requires a TargetBinding artifact input")
	}
	if (definition.Spec.Runtime.Executable == "") == (definition.Spec.Runtime.Image == "") {
		return nil, errors.New("plugin runtime must declare exactly one executable or image")
	}
	executable := ""
	image := definition.Spec.Runtime.Image
	var runtimeManifest Runtime
	if definition.Spec.Runtime.Executable != "" {
		if baseDirectory == "" {
			return nil, errors.New("imported plugins must use an OCI image runtime")
		}
		if !filepath.IsLocal(definition.Spec.Runtime.Executable) {
			return nil, errors.New("plugin executable must be a file inside the plugin directory")
		}
		executable = filepath.Join(baseDirectory, definition.Spec.Runtime.Executable)
		info, err := os.Stat(executable)
		if err != nil {
			return nil, err
		}
		if info.Mode()&0111 == 0 {
			return nil, fmt.Errorf("plugin executable %s is not executable", executable)
		}
		runtimeManifest = Runtime{Kind: "bundled"}
	} else {
		digest, err := validateOCIReference(image)
		if err != nil {
			return nil, err
		}
		if verify && (len(runners) == 0 || runners[0] == nil) {
			return nil, errors.New("OCI plugin runner is unavailable")
		}
		if verify {
			if err := ValidateRuntimeImage(runners[0], image); err != nil {
				return nil, err
			}
		}
		runtimeManifest = Runtime{Kind: "oci", Reference: image, Digest: digest}
	}
	schemaDefinition, err := json.Marshal(definition.Spec.ConfigurationSchema)
	if err != nil {
		return nil, err
	}
	if definition.Spec.ConfigurationSchema["type"] != "object" {
		return nil, errors.New("plugin configuration schema root must have type object")
	}
	if err := schema.ValidateDefinition(schemaDefinition); err != nil {
		return nil, fmt.Errorf("plugin configuration schema: %w", err)
	}
	timeout := 30 * time.Minute
	if definition.Spec.Runtime.Timeout != "" {
		if len(definition.Spec.Runtime.Timeout) > 64 {
			return nil, errors.New("plugin runtime timeout is invalid")
		}
		timeout, err = time.ParseDuration(definition.Spec.Runtime.Timeout)
		if err != nil || timeout <= 0 || timeout > 24*time.Hour {
			return nil, errors.New("plugin runtime timeout is invalid")
		}
	}
	credentialSchemas := make([]CredentialSchema, 0, len(definition.Spec.CredentialSchemas))
	credentialKinds := map[string]bool{}
	for _, value := range definition.Spec.CredentialSchemas {
		if !providerExpression.MatchString(value.Kind) || strings.TrimSpace(value.Name) != value.Name || len(value.Name) == 0 || len(value.Name) > 120 || credentialKinds[value.Kind] {
			return nil, errors.New("credential schema identity is incomplete")
		}
		credentialKinds[value.Kind] = true
		raw, err := json.Marshal(value.Schema)
		if err != nil {
			return nil, err
		}
		if value.Schema["type"] != "object" {
			return nil, fmt.Errorf("credential schema %q root must have type object", value.Kind)
		}
		if err := schema.ValidateDefinition(raw); err != nil {
			return nil, fmt.Errorf("credential schema %q: %w", value.Kind, err)
		}
		credentialSchemas = append(credentialSchemas, CredentialSchema{Kind: value.Kind, Name: value.Name, Description: value.Description, Schema: raw})
	}
	for _, component := range definition.Spec.RequiredComponents {
		if !managedcomponents.KnownClusterComponent(component) {
			return nil, fmt.Errorf("required cluster component %q is unknown", component)
		}
	}
	secretKinds := map[string]bool{}
	for _, permission := range definition.Spec.Permissions {
		if strings.HasPrefix(permission, "secrets.read:") {
			secretKinds[strings.TrimPrefix(permission, "secrets.read:")] = true
		}
	}
	var targeting *Targeting
	if definition.Spec.Targeting != nil {
		targeting = &Targeting{RequiredTrait: definition.Spec.Targeting.RequiredTrait}
	}
	plugin := &Process{
		manifest: Manifest{
			ID:                 definition.Metadata.ID,
			Provider:           definition.Spec.Provider,
			Name:               definition.Metadata.Name,
			Version:            definition.Metadata.Version,
			Description:        definition.Metadata.Description,
			Schema:             schemaDefinition,
			CredentialSchemas:  credentialSchemas,
			ArtifactInputs:     definition.Spec.Artifacts.Inputs,
			ArtifactOutputs:    definition.Spec.Artifacts.Outputs,
			Targeting:          targeting,
			Capabilities:       definition.Spec.Capabilities,
			RequiredComponents: definition.Spec.RequiredComponents,
			Permissions:        definition.Spec.Permissions,
			Runtime:            runtimeManifest,
		},
		executable:  executable,
		image:       image,
		timeout:     timeout,
		resolver:    resolver,
		connections: connections,
		catalog:     catalogResolver,
		secretKinds: secretKinds,
	}
	if len(runners) > 0 {
		plugin.runner = runners[0]
	}
	if !verify {
		return plugin, nil
	}
	describeContext, cancel := context.WithTimeout(context.Background(), pluginHandshakeTimeout)
	defer cancel()
	var described Manifest
	if err := plugin.invoke(describeContext, "describe", map[string]any{}, &described, nil); err != nil {
		return nil, fmt.Errorf("describe plugin: %w", err)
	}
	if described.ID != plugin.manifest.ID || described.Version != plugin.manifest.Version || described.Provider != plugin.manifest.Provider ||
		!reflect.DeepEqual(described.Targeting, plugin.manifest.Targeting) ||
		!reflect.DeepEqual(described.ArtifactInputs, plugin.manifest.ArtifactInputs) || !reflect.DeepEqual(described.ArtifactOutputs, plugin.manifest.ArtifactOutputs) {
		return nil, errors.New("plugin executable identity does not match its descriptor")
	}
	return plugin, nil
}

func (p *Process) Manifest() Manifest {
	return p.manifest
}

func (p *Process) Validate(ctx context.Context, raw json.RawMessage) domain.ValidationReport {
	var report domain.ValidationReport
	if err := p.invoke(ctx, "validate", raw, &report, nil); err != nil {
		return domain.ValidationReport{Valid: false, CheckedAt: time.Now().UTC(), Issues: []domain.ValidationIssue{{Level: "error", Path: "$", Message: err.Error()}}}
	}
	return report
}

func (p *Process) Plan(ctx context.Context, raw json.RawMessage) (domain.Plan, error) {
	var plan domain.Plan
	err := p.invoke(ctx, "plan", raw, &plan, nil)
	return plan, err
}

func (p *Process) Precheck(ctx context.Context, step domain.PlanStep, log Logger) (domain.HealthReport, error) {
	var health domain.HealthReport
	err := p.invoke(ctx, "precheck", map[string]any{"step": step}, &health, log)
	return health, err
}

func (p *Process) Execute(ctx context.Context, step domain.PlanStep, log Logger) (json.RawMessage, error) {
	var result json.RawMessage
	err := p.invoke(ctx, "execute", map[string]any{"step": step}, &result, log)
	return result, err
}

func (p *Process) Verify(ctx context.Context, step domain.PlanStep, result json.RawMessage, log Logger) (domain.HealthReport, error) {
	var health domain.HealthReport
	err := p.invoke(ctx, "verify", map[string]any{"step": step, "result": result}, &health, log)
	return health, err
}

func (p *Process) Cleanup(ctx context.Context, step domain.PlanStep, result json.RawMessage, log Logger) error {
	var response map[string]any
	return p.invoke(ctx, "cleanup", map[string]any{"step": step, "result": result}, &response, log)
}

func (p *Process) invoke(parent context.Context, command string, input, output any, log Logger) error {
	ctx, cancel := context.WithTimeout(parent, p.timeout)
	defer cancel()
	inputPayload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	referencePayload, err := referenceResolutionPayload(inputPayload)
	if err != nil {
		return err
	}
	connectionValues, err := p.resolveConnections(ctx, referencePayload)
	if err != nil {
		return err
	}
	catalogValues, err := p.resolveCatalog(ctx, referencePayload)
	if err != nil {
		return err
	}
	secretPayloads := []json.RawMessage{referencePayload}
	for _, configuration := range connectionValues {
		secretPayloads = append(secretPayloads, configuration)
	}
	secretInput, err := json.Marshal(secretPayloads)
	if err != nil {
		return err
	}
	resolved, err := p.resolveSecrets(ctx, secretInput)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{"input": json.RawMessage(inputPayload), "secrets": resolved, "connections": connectionValues, "catalog": catalogValues})
	if err != nil {
		return err
	}
	var stdout []byte
	var messages []string
	var processErr error
	outputExceeded := false
	if p.image != "" {
		stdout, messages, processErr = p.runner.Run(ctx, p.image, command, payload, contains(p.manifest.Permissions, "network.egress"), log)
	} else {
		process := exec.CommandContext(ctx, p.executable, command)
		process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		process.Cancel = func() error {
			if process.Process == nil {
				return os.ErrProcessDone
			}
			if err := syscall.Kill(-process.Process.Pid, syscall.SIGTERM); errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			} else {
				return err
			}
		}
		process.WaitDelay = 10 * time.Second
		process.Env = withoutRuntimeEnvironment(os.Environ())
		releaseEnvironment := func() {}
		if contains(p.manifest.Permissions, "executor.build") && (command == "precheck" || command == "execute" || command == "verify") {
			provider, ok := p.runner.(RuntimeEnvironment)
			if !ok {
				return errors.New("dedicated OCI build executor is unavailable")
			}
			values, release, err := provider.Environment(ctx)
			if err != nil {
				return err
			}
			releaseEnvironment = release
			process.Env = append(process.Env, values...)
		}
		defer releaseEnvironment()
		process.Stdin = bytes.NewReader(payload)
		output := &limitedBuffer{limit: pluginOutputLimit}
		process.Stdout = output
		stderr, err := process.StderrPipe()
		if err != nil {
			return err
		}
		lines := make(chan []string, 1)
		if err := process.Start(); err != nil {
			return err
		}
		go scanLines(stderr, lines, log)
		messages = <-lines
		processErr = process.Wait()
		stdout = output.Bytes()
		outputExceeded = output.exceeded
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if outputExceeded {
		return errPluginOutputTooLarge
	}
	if processErr != nil {
		return errors.New(pluginErrorMessage(messages, processErr))
	}
	if err := json.Unmarshal(stdout, output); err != nil {
		return fmt.Errorf("plugin returned invalid JSON: %w", err)
	}
	return nil
}

func pluginErrorMessage(messages []string, fallback error) string {
	message := ""
	for index := len(messages) - 1; index >= 0; index-- {
		if value := strings.TrimSpace(messages[index]); value != "" {
			message = value
			break
		}
	}
	if message == "" && fallback != nil {
		message = fallback.Error()
	}
	if len(message) > pluginErrorMessageLimit {
		message = message[:pluginErrorMessageLimit]
	}
	return message
}

func withoutRuntimeEnvironment(values []string) []string {
	keys := map[string]bool{
		"KUBEPHOS_PLUGIN_RUNTIME_HOST":       true,
		"KUBEPHOS_PLUGIN_RUNTIME_CA":         true,
		"KUBEPHOS_PLUGIN_RUNTIME_CERT":       true,
		"KUBEPHOS_PLUGIN_RUNTIME_KEY":        true,
		"KUBEPHOS_PLUGIN_ALLOWED_REGISTRIES": true,
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		key, _, found := strings.Cut(value, "=")
		if !found || !keys[key] {
			result = append(result, value)
		}
	}
	return result
}

func validateOCIReference(reference string) (string, error) {
	parts := strings.Split(reference, "@sha256:")
	if len(parts) != 2 || !ociNameExpression.MatchString(parts[0]) || len(parts[1]) != 64 {
		return "", errors.New("OCI plugin image must use an immutable sha256 digest")
	}
	for _, character := range parts[1] {
		if !strings.ContainsRune("0123456789abcdef", character) {
			return "", errors.New("OCI plugin image has an invalid sha256 digest")
		}
	}
	return "sha256:" + parts[1], nil
}

func validateManifestValues(values []string, kind string) error {
	seen := map[string]bool{}
	for _, value := range values {
		if !capabilityExpression.MatchString(value) || seen[value] {
			return fmt.Errorf("plugin %s %q is invalid or duplicated", kind, value)
		}
		seen[value] = true
	}
	return nil
}

func validateArtifactContracts(values []domain.ArtifactContract, direction string) error {
	seen := map[string]bool{}
	for _, value := range values {
		key := value.Type + "/" + value.Version
		if !artifactTypeExpression.MatchString(value.Type) || !artifactVersionExpression.MatchString(value.Version) || seen[key] {
			return fmt.Errorf("plugin artifact %s contract %q is invalid or duplicated", direction, key)
		}
		seen[key] = true
	}
	return nil
}

func referenceResolutionPayload(payload []byte) ([]byte, error) {
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return nil, err
	}
	if root, ok := value.(map[string]any); ok {
		delete(root, "result")
	}
	removeResolvedInputs(value)
	return json.Marshal(value)
}

func removeResolvedInputs(value any) {
	switch current := value.(type) {
	case map[string]any:
		delete(current, "resolvedInputs")
		for _, item := range current {
			removeResolvedInputs(item)
		}
	case []any:
		for _, item := range current {
			removeResolvedInputs(item)
		}
	}
}

func (p *Process) resolveCatalog(ctx context.Context, payload []byte) (map[string]json.RawMessage, error) {
	result := map[string]json.RawMessage{}
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return nil, err
	}
	refs := map[string]bool{}
	collectRefs(value, "app:", refs)
	if len(refs) > 0 && !contains(p.manifest.Permissions, "catalog.read:applications") {
		return nil, errors.New("plugin is not permitted to read catalog applications")
	}
	for applicationRef := range refs {
		if p.catalog == nil {
			return nil, errors.New("catalog resolver is unavailable")
		}
		descriptor, err := p.catalog(ctx, applicationRef)
		if err != nil {
			return nil, fmt.Errorf("resolve catalog application %s: %w", applicationRef, err)
		}
		result[applicationRef] = descriptor
	}
	return result, nil
}

func (p *Process) resolveConnections(ctx context.Context, payload []byte) (map[string]json.RawMessage, error) {
	result := map[string]json.RawMessage{}
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return nil, err
	}
	refs := map[string]bool{}
	collectRefs(value, "conn_", refs)
	for connectionID := range refs {
		if p.connections == nil {
			return nil, errors.New("connection resolver is unavailable")
		}
		provider, configuration, err := p.connections(ctx, connectionID)
		if err != nil {
			return nil, fmt.Errorf("resolve connection %s: %w", connectionID, err)
		}
		if provider != p.manifest.Provider && !contains(p.manifest.Permissions, "connections.read:"+provider) {
			return nil, fmt.Errorf("plugin is not permitted to read provider connection %q", provider)
		}
		result[connectionID] = configuration
	}
	return result, nil
}

func (p *Process) resolveSecrets(ctx context.Context, payload []byte) (map[string]json.RawMessage, error) {
	result := map[string]json.RawMessage{}
	if len(p.secretKinds) == 0 {
		return result, nil
	}
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return nil, err
	}
	refs := map[string]bool{}
	collectRefs(value, "cred_", refs)
	for credentialID := range refs {
		if p.resolver == nil {
			return nil, errors.New("credential resolver is unavailable")
		}
		kind, secret, err := p.resolver(ctx, credentialID)
		if err != nil {
			return nil, fmt.Errorf("resolve credential %s: %w", credentialID, err)
		}
		if !p.secretKinds[kind] {
			return nil, fmt.Errorf("plugin is not permitted to read credential kind %q", kind)
		}
		result[credentialID] = secret
	}
	return result, nil
}

func collectRefs(value any, prefix string, result map[string]bool) {
	switch current := value.(type) {
	case map[string]any:
		for _, item := range current {
			collectRefs(item, prefix, result)
		}
	case []any:
		for _, item := range current {
			collectRefs(item, prefix, result)
		}
	case string:
		if strings.HasPrefix(current, prefix) {
			result[current] = true
		}
	}
}

func scanLines(reader io.Reader, result chan<- []string, log Logger) {
	lines := make([]string, 0, pluginErrorLineLimit)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), pluginLogLineLimit)
	events := 0
	bytesLogged := 0
	truncated := false
	for scanner.Scan() {
		line := scanner.Text()
		if len(lines) == pluginErrorLineLimit {
			copy(lines, lines[1:])
			lines[len(lines)-1] = line
		} else {
			lines = append(lines, line)
		}
		if log != nil && events < pluginLogEventLimit && bytesLogged+len(line) <= pluginLogByteLimit {
			_ = log("info", line)
			events++
			bytesLogged += len(line)
		} else if log != nil && !truncated {
			_ = log("warning", "Plugin log output was truncated after reaching the safety limit.")
			truncated = true
		}
	}
	if scanner.Err() != nil {
		_, _ = io.Copy(io.Discard, reader)
		if log != nil && !truncated {
			_ = log("warning", "Plugin log output contained a line beyond the safety limit.")
		}
	}
	result <- lines
}

func contains(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}
