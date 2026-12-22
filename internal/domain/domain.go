package domain

import (
	"encoding/json"
	"time"
)

const (
	RuntimeExecutionIDToken = "${KUBEPHOS_EXECUTION_ID}"

	OperationReady       = "ready"
	OperationQueued      = "queued"
	OperationPrechecking = "prechecking"
	OperationRunning     = "running"
	OperationVerifying   = "verifying"
	OperationSucceeded   = "succeeded"
	OperationFailed      = "failed"
	OperationCanceled    = "canceled"

	StepPending     = "pending"
	StepQueued      = "queued"
	StepPrechecking = "prechecking"
	StepRunning     = "running"
	StepVerifying   = "verifying"
	StepSucceeded   = "succeeded"
	StepFailed      = "failed"
	StepCanceled    = "canceled"

	HealthUnknown   = "unknown"
	HealthHealthy   = "healthy"
	HealthDegraded  = "degraded"
	HealthUnhealthy = "unhealthy"
)

type Workspace struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type Pipeline struct {
	ID          string             `json:"id"`
	WorkspaceID string             `json:"workspaceId"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Definition  PipelineDefinition `json:"definition"`
	Resolution  PipelineResolution `json:"resolution"`
	Validation  ValidationReport   `json:"validation"`
	Hash        string             `json:"hash"`
	CreatedAt   time.Time          `json:"createdAt"`
	UpdatedAt   time.Time          `json:"updatedAt"`
}

type PipelineDefinition struct {
	MaxParallelStages int             `json:"maxParallelStages,omitempty"`
	Stages            []PipelineStage `json:"stages"`
	Result            PipelineOutput  `json:"result"`
	CleanupAfterRun   bool            `json:"cleanupAfterRun,omitempty"`
}

type PipelineStage struct {
	DependsOn []string          `json:"dependsOn,omitempty"`
	ID        string            `json:"id"`
	PluginID  string            `json:"pluginId"`
	Title     string            `json:"title"`
	Spec      json.RawMessage   `json:"spec"`
	Bindings  []PipelineBinding `json:"bindings,omitempty"`
}

type PipelineBinding struct {
	Path       string `json:"path"`
	FromStage  string `json:"fromStage"`
	FromOutput string `json:"fromOutput"`
}

type PipelineOutput struct {
	Stage   string `json:"stage"`
	Output  string `json:"output,omitempty"`
	Type    string `json:"type,omitempty"`
	Version string `json:"version,omitempty"`
}

type PipelineResolution struct {
	Stages []ResolvedPipelineStage `json:"stages"`
	Result ArtifactContract        `json:"result"`
}

type ResolvedPipelineStage struct {
	ID            string            `json:"id"`
	PluginID      string            `json:"pluginId"`
	PluginVersion string            `json:"pluginVersion"`
	PluginDigest  string            `json:"pluginDigest,omitempty"`
	Spec          json.RawMessage   `json:"spec"`
	Bindings      []PipelineBinding `json:"bindings,omitempty"`
	Plan          Plan              `json:"plan"`
}

type PipelineRun struct {
	ApplicationNamespace string             `json:"applicationNamespace,omitempty"`
	PauseBeforeStage     string             `json:"pauseBeforeStage,omitempty"`
	ExecutionRequested   bool               `json:"executionRequested,omitempty"`
	InitializedAt        *time.Time         `json:"initializedAt,omitempty"`
	Phase                string             `json:"phase,omitempty"`
	ID                   string             `json:"id"`
	PipelineID           string             `json:"pipelineId"`
	WorkspaceID          string             `json:"workspaceId"`
	ClusterResourceID    string             `json:"clusterResourceId,omitempty"`
	OwnerUserID          string             `json:"ownerUserId,omitempty"`
	IsolationMode        string             `json:"isolationMode,omitempty"`
	Name                 string             `json:"name"`
	Status               string             `json:"status"`
	PipelineHash         string             `json:"pipelineHash"`
	ResultType           string             `json:"resultType"`
	ResultVersion        string             `json:"resultVersion"`
	ResultArtifactID     string             `json:"resultArtifactId,omitempty"`
	CleanupError         string             `json:"cleanupError,omitempty"` // cleanup failed after a verified result was kept
	CancelRequested      bool               `json:"cancelRequested"`
	TerminalStatus       string             `json:"-"`
	Error                string             `json:"error,omitempty"`
	CreatedAt            time.Time          `json:"createdAt"`
	QueuedAt             *time.Time         `json:"queuedAt,omitempty"`
	ScheduledFor         *time.Time         `json:"scheduledFor,omitempty"`
	StartedAt            *time.Time         `json:"startedAt,omitempty"`
	CompletedAt          *time.Time         `json:"completedAt,omitempty"`
	Stages               []PipelineRunStage `json:"stages"`
}

type PipelineRunStage struct {
	ID                 string          `json:"id"`
	RunID              string          `json:"runId"`
	Position           int             `json:"position"`
	StageID            string          `json:"stageId"`
	PluginID           string          `json:"pluginId"`
	Title              string          `json:"title"`
	Status             string          `json:"status"`
	OperationID        string          `json:"operationId,omitempty"`
	Spec               json.RawMessage `json:"spec,omitempty"`
	Error              string          `json:"error,omitempty"`
	StartedAt          *time.Time      `json:"startedAt,omitempty"`
	CompletedAt        *time.Time      `json:"completedAt,omitempty"`
	CleanupOperationID string          `json:"cleanupOperationId,omitempty"`
	CleanupStatus      string          `json:"cleanupStatus,omitempty"`
	CleanupError       string          `json:"cleanupError,omitempty"`
	CleanupStartedAt   *time.Time      `json:"cleanupStartedAt,omitempty"`
	CleanupCompletedAt *time.Time      `json:"cleanupCompletedAt,omitempty"`
}

type Experiment struct {
	ConfigurationSnapshot    json.RawMessage     `json:"configurationSnapshot,omitempty"`
	ID                       string              `json:"id"`
	WorkspaceID              string              `json:"workspaceId"`
	ConfigurationID          string              `json:"configurationId,omitempty"`
	OwnerUserID              string              `json:"ownerUserId,omitempty"`
	OwnerUsername            string              `json:"ownerUsername,omitempty"`
	Kind                     string              `json:"kind"`
	Name                     string              `json:"name"`
	Description              string              `json:"description"`
	Status                   string              `json:"status"`
	CancelRequested          bool                `json:"cancelRequested"`
	ResultType               string              `json:"resultType"`
	ResultVersion            string              `json:"resultVersion"`
	Variants                 []ExperimentVariant `json:"variants"`
	ScheduledFor             *time.Time          `json:"scheduledFor,omitempty"`
	RestSecondsBetweenTrials int                 `json:"restSecondsBetweenTrials,omitempty"` // delay before each next run
	FirstTrialPilot          bool                `json:"firstTrialPilot,omitempty"`          // pilot run at position 0 per configuration
	CreatedAt                time.Time           `json:"createdAt"`
	UpdatedAt                time.Time           `json:"updatedAt"`
}

type ExperimentFigure struct {
	ID                string    `json:"id"`
	ExperimentID      string    `json:"experimentId"`
	Metric            string    `json:"metric"`
	Format            string    `json:"format"`
	SourceArtifactIDs []string  `json:"sourceArtifactIds"`
	StorageKey        string    `json:"-"`
	Digest            string    `json:"digest"`
	SizeBytes         int64     `json:"sizeBytes"`
	CreatedAt         time.Time `json:"createdAt"`
}

type ExperimentVariant struct {
	ID              string            `json:"id"`
	ExperimentID    string            `json:"experimentId"`
	Position        int               `json:"position"`
	Name            string            `json:"name"`
	Alias           string            `json:"alias"`
	Color           string            `json:"color,omitempty"`
	PipelineID      string            `json:"pipelineId,omitempty"`
	PipelineHash    string            `json:"pipelineHash,omitempty"`
	ConfigurationID string            `json:"configurationId,omitempty"`
	Configuration   json.RawMessage   `json:"configuration"`
	Trials          []ExperimentTrial `json:"trials"`
}

type ExperimentTrial struct {
	ID               string     `json:"id"`
	VariantID        string     `json:"variantId"`
	Position         int        `json:"position"`
	Status           string     `json:"status"`
	OperationID      string     `json:"operationId"`
	PipelineRunID    string     `json:"pipelineRunId,omitempty"`
	ResultArtifactID string     `json:"resultArtifactId"`
	Error            string     `json:"error,omitempty"`
	CleanupError     string     `json:"cleanupError,omitempty"` // warning: valid result, environment may not be clean
	Pilot            bool       `json:"pilot,omitempty"`        // warm-up run excluded from statistics
	ScheduledFor     *time.Time `json:"scheduledFor,omitempty"`
	CreatedAt        time.Time  `json:"createdAt"`
	StartedAt        *time.Time `json:"startedAt,omitempty"`
	CompletedAt      *time.Time `json:"completedAt,omitempty"`
}

type ExperimentConfiguration struct {
	Kind              string           `json:"kind"`
	ID                string           `json:"id"`
	WorkspaceID       string           `json:"workspaceId"`
	ClusterResourceID string           `json:"clusterResourceId"`
	OwnerUserID       string           `json:"ownerUserId,omitempty"`
	OwnerUsername     string           `json:"ownerUsername,omitempty"`
	Name              string           `json:"name"`
	Description       string           `json:"description"`
	ApplicationRef    string           `json:"applicationRef"`
	ApplicationDigest string           `json:"applicationDigest"`
	Definition        json.RawMessage  `json:"definition"`
	Validation        ValidationReport `json:"validation"`
	CreatedAt         time.Time        `json:"createdAt"`
	UpdatedAt         time.Time        `json:"updatedAt"`
}

type Credential struct {
	// OwnerUserID is set on a credential that only its owner sees, such as the access
	// token of a private repository; such credentials are not listed with the others.
	OwnerUserID string    `json:"-"`
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Fingerprint string    `json:"fingerprint"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

type ProviderConnection struct {
	Connectivity  *Connectivity   `json:"connectivity,omitempty"`
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Description   string          `json:"description"`
	Provider      string          `json:"provider"`
	PluginID      string          `json:"pluginId"`
	Configuration json.RawMessage `json:"-"`
	CreatedAt     time.Time       `json:"createdAt"`
	UpdatedAt     time.Time       `json:"updatedAt"`
}

type ManagedResource struct {
	Connectivity            *Connectivity    `json:"connectivity,omitempty"`
	ID                      string           `json:"id"`
	WorkspaceID             string           `json:"workspaceId"`
	Name                    string           `json:"name"`
	Kind                    string           `json:"kind"`
	Provider                string           `json:"provider"`
	ConnectionID            string           `json:"connectionId,omitempty"`
	PluginID                string           `json:"pluginId"`
	PluginVersion           string           `json:"pluginVersion"`
	PluginDigest            string           `json:"pluginDigest,omitempty"`
	Spec                    json.RawMessage  `json:"spec"`
	OperationID             string           `json:"operationId,omitempty"`
	PipelineID              string           `json:"pipelineId,omitempty"`
	PipelineRunID           string           `json:"pipelineRunId,omitempty"`
	ArtifactID              string           `json:"artifactId,omitempty"`
	DeletionOperationID     string           `json:"deletionOperationId,omitempty"`
	DeletionPipelineID      string           `json:"deletionPipelineId,omitempty"`
	DeletionPipelineRunID   string           `json:"deletionPipelineRunId,omitempty"`
	RecreationPipelineID    string           `json:"recreationPipelineId,omitempty"`
	RecreationPipelineRunID string           `json:"recreationPipelineRunId,omitempty"`
	Status                  string           `json:"status"`
	Error                   string           `json:"error,omitempty"`
	Validation              ValidationReport `json:"validation"`
	CreatedAt               time.Time        `json:"createdAt"`
	UpdatedAt               time.Time        `json:"updatedAt"`
}

type Connectivity struct {
	Status    string               `json:"status"`
	CheckedAt time.Time            `json:"checkedAt"`
	Message   string               `json:"message,omitempty"`
	Targets   []ConnectivityTarget `json:"targets,omitempty"`
}

type ConnectivityTarget struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type ManagedResourceDependency struct {
	ResourceID  string `json:"resourceId"`
	DependsOnID string `json:"dependsOnId"`
	Relation    string `json:"relation"`
}

type CatalogApplication struct {
	ID          string          `json:"id"`
	Reference   string          `json:"reference"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Origin      string          `json:"origin"`
	Descriptor  json.RawMessage `json:"descriptor"`
	Digest      string          `json:"digest"`
	Enabled     bool            `json:"enabled"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

type CatalogStrategy struct {
	ID               string `json:"id"`
	WorkspaceID      string `json:"workspaceId"`
	HarborResourceID string `json:"harborResourceId,omitempty"`
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	PluginID         string `json:"pluginId"`
	SourceImage      string `json:"sourceImage"`
	SourceDigest     string `json:"sourceDigest,omitempty"`
	MirroredImage    string `json:"mirroredImage,omitempty"`
	MirroredDigest   string `json:"mirroredDigest,omitempty"`
	// Source is the Git repository the entry is built from at every run, instead of an image.
	Source *StrategySource `json:"source,omitempty"`
	// SourceTokenID is the credential with the access token of a private repository, and
	// SourceTokenOwnerID the person who added it: the only one who may see or change it.
	SourceTokenID      string `json:"-"`
	SourceTokenOwnerID string `json:"-"`
	// SourcePrivate and SourceTokenOwned describe the token to the person reading the entry.
	SourcePrivate        bool            `json:"sourcePrivate,omitempty"`
	SourceTokenOwned     bool            `json:"sourceTokenOwned,omitempty"`
	DefaultConfiguration json.RawMessage `json:"defaultConfiguration"`
	OperationID          string          `json:"operationId,omitempty"`
	ArtifactID           string          `json:"artifactId,omitempty"`
	Status               string          `json:"status"`
	Error                string          `json:"error,omitempty"`
	CreatedAt            time.Time       `json:"createdAt"`
	UpdatedAt            time.Time       `json:"updatedAt"`
}

// StrategySource is a Git repository with a kubephos-autoscaler.yaml descriptor. Each run
// builds the latest commit of Branch, or Commit when it is pinned. Permissions are those
// approved when the repository was connected.
type StrategySource struct {
	RepositoryURL string   `json:"repositoryURL"`
	Branch        string   `json:"branch"`
	Commit        string   `json:"commit,omitempty"`
	Permissions   []string `json:"permissions"`
}

type EncryptedCredential struct {
	Credential
	Nonce      []byte
	Ciphertext []byte
}

type DiscoveredResource struct {
	ExternalID string          `json:"externalId"`
	Kind       string          `json:"kind"`
	Name       string          `json:"name"`
	State      string          `json:"state"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
}

type DiscoveryResult struct {
	Resources []DiscoveredResource `json:"resources"`
}

type InfrastructureResource struct {
	ID          string          `json:"id"`
	Provider    string          `json:"provider"`
	ExternalID  string          `json:"externalId"`
	WorkspaceID string          `json:"workspaceId,omitempty"`
	Kind        string          `json:"kind"`
	Name        string          `json:"name"`
	State       string          `json:"state"`
	Ownership   string          `json:"ownership"`
	Protection  string          `json:"protection"`
	Metadata    json.RawMessage `json:"metadata"`
	LastSeenAt  time.Time       `json:"lastSeenAt"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
}

type AuditEvent struct {
	Sequence   int64           `json:"sequence"`
	Actor      string          `json:"actor"`
	Action     string          `json:"action"`
	TargetType string          `json:"targetType"`
	TargetID   string          `json:"targetId,omitempty"`
	Outcome    string          `json:"outcome"`
	Details    json.RawMessage `json:"details"`
	CreatedAt  time.Time       `json:"createdAt"`
}

type User struct {
	ID         string `json:"id"`
	Username   string `json:"username"`
	ExternalID string `json:"-"`
	Email      string `json:"email,omitempty"`
	// Avatar is the seed of the avatar the person picked, empty for the initial.
	Avatar    string    `json:"avatar,omitempty"`
	Role      string    `json:"role"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ResourceBenchmark records a benchmark of a managed cluster or standalone VM.
type ResourceBenchmark struct {
	ID          string `json:"id"`
	ResourceID  string `json:"resourceId"`
	ClusterID   string `json:"clusterId,omitempty"`
	RequestedBy string `json:"requestedBy,omitempty"`
	// Status is running, succeeded or failed.
	Status string `json:"status"`
	// Stage is what a running benchmark measures; Percent how much of it is done.
	Stage      string          `json:"stage,omitempty"`
	Percent    int             `json:"percent"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
}

// Simulation is a try of autoscalers of the Catalog against a model of a cluster.
type Simulation struct {
	ID          string `json:"id"`
	RequestedBy string `json:"requestedBy,omitempty"`
	// Status is running, succeeded, failed or stopped.
	Status     string          `json:"status"`
	Settings   json.RawMessage `json:"settings"`
	Percent    int             `json:"percent"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  time.Time       `json:"startedAt"`
	FinishedAt *time.Time      `json:"finishedAt,omitempty"`
}

type ClusterUserAssignment struct {
	UserID            string    `json:"userId"`
	ClusterResourceID string    `json:"clusterResourceId"`
	AssignedBy        string    `json:"assignedBy"`
	CreatedAt         time.Time `json:"createdAt"`
}

type Session struct {
	TokenHash string
	CSRFToken string
	ExpiresAt time.Time
	User      User
}

type PluginPackage struct {
	Sequence         int64     `json:"sequence"`
	PluginID         string    `json:"pluginId"`
	Version          string    `json:"version"`
	Digest           string    `json:"digest"`
	Descriptor       string    `json:"-"`
	DescriptorDigest string    `json:"descriptorDigest"`
	Active           bool      `json:"active"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type PluginImportJob struct {
	ID               string          `json:"id"`
	Status           string          `json:"status"`
	Progress         int             `json:"progress"`
	Message          string          `json:"message"`
	Error            string          `json:"error,omitempty"`
	Descriptor       string          `json:"-"`
	DescriptorDigest string          `json:"descriptorDigest"`
	Manifest         json.RawMessage `json:"manifest,omitempty"`
	PluginID         string          `json:"pluginId,omitempty"`
	Version          string          `json:"version,omitempty"`
	Digest           string          `json:"digest,omitempty"`
	PackageSequence  *int64          `json:"packageSequence,omitempty"`
	CreatedAt        time.Time       `json:"createdAt"`
	StartedAt        *time.Time      `json:"startedAt,omitempty"`
	CompletedAt      *time.Time      `json:"completedAt,omitempty"`
	UpdatedAt        time.Time       `json:"updatedAt"`
}

type PluginRuntimeRegistry struct {
	EndpointArtifactID   string `json:"endpointArtifactId"`
	CredentialArtifactID string `json:"credentialArtifactId"`
}

type PluginRuntimeProfile struct {
	EndpointArtifactID   string                  `json:"endpointArtifactId"`
	CredentialArtifactID string                  `json:"credentialArtifactId"`
	Registries           []PluginRuntimeRegistry `json:"registries"`
	CreatedAt            time.Time               `json:"createdAt"`
	UpdatedAt            time.Time               `json:"updatedAt"`
}

type Operation struct {
	ID              string           `json:"id"`
	WorkspaceID     string           `json:"workspaceId"`
	PluginID        string           `json:"pluginId"`
	PluginVersion   string           `json:"pluginVersion"`
	PluginDigest    string           `json:"pluginDigest,omitempty"`
	Title           string           `json:"title"`
	Status          string           `json:"status"`
	Spec            json.RawMessage  `json:"spec"`
	Plan            Plan             `json:"plan"`
	Validation      ValidationReport `json:"validation"`
	PlanHash        string           `json:"planHash"`
	CancelRequested bool             `json:"cancelRequested"`
	Error           string           `json:"error,omitempty"`
	CreatedAt       time.Time        `json:"createdAt"`
	QueuedAt        *time.Time       `json:"queuedAt,omitempty"`
	StartedAt       *time.Time       `json:"startedAt,omitempty"`
	CompletedAt     *time.Time       `json:"completedAt,omitempty"`
	Steps           []OperationStep  `json:"steps,omitempty"`
	Artifacts       []Artifact       `json:"artifacts,omitempty"`
}

type OperationStep struct {
	ID          string          `json:"id"`
	OperationID string          `json:"operationId"`
	Position    int             `json:"position"`
	Name        string          `json:"name"`
	Status      string          `json:"status"`
	Input       json.RawMessage `json:"input"`
	Result      json.RawMessage `json:"result,omitempty"`
	Health      json.RawMessage `json:"health,omitempty"`
	Error       string          `json:"error,omitempty"`
	StartedAt   *time.Time      `json:"startedAt,omitempty"`
	CompletedAt *time.Time      `json:"completedAt,omitempty"`
}

type Plan struct {
	PluginID string     `json:"pluginId"`
	Steps    []PlanStep `json:"steps"`
}

type PlanStep struct {
	ID             string                      `json:"id"`
	Name           string                      `json:"name"`
	Input          json.RawMessage             `json:"input"`
	Mutating       bool                        `json:"mutating,omitempty"`
	Cleanup        bool                        `json:"cleanup,omitempty"`
	ArtifactInputs []ArtifactInput             `json:"artifactInputs,omitempty"`
	Outputs        []ArtifactOutput            `json:"outputs,omitempty"`
	ResolvedInputs map[string]ResolvedArtifact `json:"resolvedInputs,omitempty"`
	Effects        []ResourceEffect            `json:"effects,omitempty"`
}

type ArtifactInput struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Version    string `json:"version"`
	ArtifactID string `json:"artifactId,omitempty"`
	FromStep   string `json:"fromStep,omitempty"`
	FromOutput string `json:"fromOutput,omitempty"`
}

type ArtifactContract struct {
	Type    string `json:"type"`
	Version string `json:"version"`
}

type ArtifactOutput struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	Version   string `json:"version"`
	MediaType string `json:"mediaType"`
	Source    string `json:"source"`
	Sensitive bool   `json:"sensitive,omitempty"`
}

type ResolvedArtifact struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Version   string          `json:"version"`
	MediaType string          `json:"mediaType"`
	Digest    string          `json:"digest"`
	SizeBytes int64           `json:"sizeBytes"`
	Sensitive bool            `json:"sensitive"`
	Value     json.RawMessage `json:"value,omitempty"`
}

type ResourceEffect struct {
	Action     string `json:"action"`
	ExternalID string `json:"externalId"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
}

type ValidationReport struct {
	Valid     bool              `json:"valid"`
	Issues    []ValidationIssue `json:"issues"`
	CheckedAt time.Time         `json:"checkedAt"`
}

type ValidationIssue struct {
	Level   string `json:"level"`
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

type HealthReport struct {
	Status  string            `json:"status"`
	Summary string            `json:"summary"`
	Checks  map[string]string `json:"checks"`
}

type LogEntry struct {
	Sequence    int64     `json:"sequence"`
	OperationID string    `json:"operationId"`
	StepID      string    `json:"stepId,omitempty"`
	Level       string    `json:"level"`
	Source      string    `json:"source"`
	Message     string    `json:"message"`
	CreatedAt   time.Time `json:"createdAt"`
}

type PipelineRunLogEntry struct {
	LogEntry
	StageID       string `json:"stageId"`
	StageTitle    string `json:"stageTitle"`
	StagePosition int    `json:"stagePosition"`
	Phase         string `json:"phase"`
}

type Artifact struct {
	ID              string    `json:"id"`
	OperationID     string    `json:"operationId"`
	WorkspaceID     string    `json:"workspaceId,omitempty"`
	StepID          string    `json:"stepId,omitempty"`
	OutputName      string    `json:"outputName,omitempty"`
	Name            string    `json:"name"`
	Type            string    `json:"type"`
	Version         string    `json:"version"`
	MediaType       string    `json:"mediaType"`
	StorageKey      string    `json:"-"`
	Digest          string    `json:"digest"`
	SizeBytes       int64     `json:"sizeBytes"`
	StorageDigest   string    `json:"-"`
	StoredSizeBytes int64     `json:"-"`
	EncryptionNonce []byte    `json:"-"`
	Sensitive       bool      `json:"sensitive"`
	VerifiedAt      time.Time `json:"verifiedAt"`
	CreatedAt       time.Time `json:"createdAt"`
}

type DashboardStats struct {
	Workspaces       int `json:"workspaces"`
	ActiveOperations int `json:"activeOperations"`
	ReadyOperations  int `json:"readyOperations"`
	FailedOperations int `json:"failedOperations"`
}
