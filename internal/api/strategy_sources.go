package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"kubephos.dev/kubephos/internal/autoscalersource"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/gitsource"
	"kubephos.dev/kubephos/internal/id"
	"kubephos.dev/kubephos/internal/sourcebuild"
	strategybuild "kubephos.dev/kubephos/plugins/strategy-build/runtime"
)

// strategySourceInput connects a Catalog autoscaler to a Git repository. Token is the
// access token of a private repository: it is stored encrypted, never returned, and only
// the person who added it may replace or remove it, or point the entry elsewhere.
type strategySourceInput struct {
	RepositoryURL string `json:"repositoryURL"`
	Branch        string `json:"branch"`
	Commit        string `json:"commit"`
	Token         string `json:"token"`
	RemoveToken   bool   `json:"removeToken"`
}

// connectedSource is a repository that was read successfully: its source, the commit
// and descriptor read, and the token to store with it, if any.
type connectedSource struct {
	Source     domain.StrategySource
	Commit     string
	Descriptor autoscalersource.Descriptor
	Token      string
}

func (input *strategySourceInput) normalize() {
	input.RepositoryURL = strings.TrimSuffix(strings.TrimSpace(input.RepositoryURL), "/")
	input.Branch = strings.TrimSpace(input.Branch)
	input.Commit = strings.ToLower(strings.TrimSpace(input.Commit))
	input.Token = strings.TrimSpace(input.Token)
	if input.Branch == "" {
		input.Branch = "main"
	}
}

// inspectStrategySource reads the descriptor of a repository before it is connected, so
// that the person connecting it sees the commit, the parameters and the permissions.
func (s *Server) inspectStrategySource(response http.ResponseWriter, request *http.Request) {
	var input struct {
		strategySourceInput
		StrategyID string `json:"strategyId"`
	}
	if err := decodeJSON(request, &input); err != nil {
		writeError(response, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	var existing domain.CatalogStrategy
	if input.StrategyID != "" {
		var err error
		if existing, err = s.store.GetCatalogStrategy(request.Context(), input.StrategyID); err != nil {
			writeError(response, http.StatusNotFound, "not_found", "Catalog entry not found.")
			return
		}
	}
	connected, failure := s.connectStrategySource(request.Context(), requestUser(request), input.strategySourceInput, existing)
	if failure != nil {
		failure.write(response)
		return
	}
	writeJSON(response, http.StatusOK, map[string]any{"commit": connected.Commit, "descriptor": connected.Descriptor})
}

// connectStrategySource reads the repository with the new token, or with the stored one
// when the person who added it keeps it, and checks its descriptor.
func (s *Server) connectStrategySource(ctx context.Context, user domain.User, input strategySourceInput, existing domain.CatalogStrategy) (connectedSource, *managedOperationFailure) {
	input.normalize()
	if !sourceTokenEditable(existing, user) {
		return connectedSource{}, &managedOperationFailure{status: http.StatusForbidden, code: "source_token_owner", message: "Only the person who added the access token can change the repository of this entry."}
	}
	if err := gitsource.ValidateURL(input.RepositoryURL); err != nil {
		return connectedSource{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_source", message: err.Error()}
	}
	if err := gitsource.ValidateBranch(input.Branch); err != nil {
		return connectedSource{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_source", message: err.Error()}
	}
	if input.Commit != "" && !gitsource.ValidCommit(input.Commit) {
		return connectedSource{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_source", message: "The pinned commit must be a full 40-character SHA."}
	}
	if len(input.Token) > 1024 || strings.ContainsAny(input.Token, " \t\r\n") {
		return connectedSource{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "invalid_source", message: "The access token is invalid."}
	}
	token := input.Token
	if token == "" && !input.RemoveToken && existing.SourceTokenID != "" {
		stored, err := s.strategySourceToken(ctx, existing)
		if err != nil {
			return connectedSource{}, &managedOperationFailure{status: http.StatusInternalServerError, code: "token_unavailable", message: "Could not read the stored access token."}
		}
		token = stored.Token
	}
	repository := gitsource.Repository{URL: input.RepositoryURL, Token: token}
	commit := input.Commit
	if commit == "" {
		var err error
		if commit, err = repository.Resolve(ctx, input.Branch); err != nil {
			return connectedSource{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "source_unavailable", message: err.Error()}
		}
	}
	descriptor, err := autoscalersource.Fetch(ctx, repository, commit)
	if err != nil {
		return connectedSource{}, &managedOperationFailure{status: http.StatusUnprocessableEntity, code: "source_unavailable", message: err.Error()}
	}
	return connectedSource{
		Source:     domain.StrategySource{RepositoryURL: input.RepositoryURL, Branch: input.Branch, Commit: input.Commit, Permissions: descriptor.Spec.Permissions},
		Commit:     commit,
		Descriptor: descriptor,
		Token:      token,
	}, nil
}

// saveStrategySourceToken stores the token of a connected repository for the person who
// added it, bound to that repository, or removes the stored one.
func (s *Server) saveStrategySourceToken(ctx context.Context, user domain.User, strategy domain.CatalogStrategy, token string) error {
	if token == "" {
		if strategy.SourceTokenID == "" {
			return nil
		}
		return s.store.SetCatalogStrategyToken(ctx, strategy.ID, nil)
	}
	value, _ := json.Marshal(sourcebuild.Token{RepositoryURL: strategy.Source.RepositoryURL, Token: token})
	nonce, ciphertext, fingerprint, err := s.vault.Encrypt(value)
	if err != nil {
		return err
	}
	credentialID := id.New("cred")
	return s.store.SetCatalogStrategyToken(ctx, strategy.ID, &domain.EncryptedCredential{
		Credential: domain.Credential{ID: credentialID, Name: "repository-token-" + credentialID, Kind: sourcebuild.TokenKind, Fingerprint: fingerprint, OwnerUserID: user.ID},
		Nonce:      nonce, Ciphertext: ciphertext,
	})
}

func (s *Server) strategySourceToken(ctx context.Context, strategy domain.CatalogStrategy) (sourcebuild.Token, error) {
	var token sourcebuild.Token
	credential, err := s.store.GetEncryptedCredential(ctx, strategy.SourceTokenID)
	if err != nil {
		return token, err
	}
	raw, err := s.vault.Decrypt(credential.Nonce, credential.Ciphertext)
	if err != nil {
		return token, err
	}
	if json.Unmarshal(raw, &token) != nil || token.Token == "" {
		return token, errors.New("stored access token is invalid")
	}
	return token, nil
}

// sourceTokenEditable reports whether the user may change the repository of the entry:
// anyone when it has no token, only the person who added it otherwise.
func sourceTokenEditable(strategy domain.CatalogStrategy, user domain.User) bool {
	return strategy.SourceTokenID == "" || strategy.SourceTokenOwnerID == user.ID
}

// describeStrategySource tells the reader whether the repository is private and whether
// the token is theirs; the token itself is never returned.
func describeStrategySource(strategy *domain.CatalogStrategy, user domain.User) {
	strategy.SourcePrivate = strategy.SourceTokenID != ""
	strategy.SourceTokenOwned = strategy.SourcePrivate && strategy.SourceTokenOwnerID == user.ID
}

// strategyBuildStage builds a Catalog strategy kept in a repository when the run reaches
// it, in a temporary pod of the cluster of the run that pushes to the managed registry of
// the cluster. It returns no stage for other entries.
func (s *Server) strategyBuildStage(ctx context.Context, strategyID string, cluster domain.ManagedResource, clusterConnectionID string, index int) (*domain.PipelineStage, *managedOperationFailure) {
	strategy, err := s.store.GetCatalogStrategy(ctx, strategyID)
	if err != nil {
		return nil, &managedOperationFailure{status: http.StatusConflict, code: "invalid_strategy", message: "A Catalog entry of the configuration is no longer available."}
	}
	if strategy.Source == nil {
		return nil, nil
	}
	plugin, err := s.pluginForCapability("", "strategy.source.build")
	if err != nil {
		return nil, &managedOperationFailure{status: http.StatusConflict, code: "capability_unavailable", message: err.Error()}
	}
	registry, failure := s.clusterRegistry(ctx, cluster)
	if failure != nil {
		return nil, failure
	}
	spec := strategybuild.Spec{
		Kind:                 strategy.Kind,
		ClusterConnectionRef: clusterConnectionID, RegistryEndpointRef: registry.endpoint, RegistryCredentialRef: registry.push, RegistryManagementCredentialRef: registry.management,
		RepositoryURL: strategy.Source.RepositoryURL, Branch: strategy.Source.Branch, Commit: strategy.Source.Commit,
		TokenRef: strategy.SourceTokenID, Permissions: strategy.Source.Permissions,
	}
	return &domain.PipelineStage{ID: fmt.Sprintf("strategy-build-%d", index+1), PluginID: plugin.Manifest().ID, Title: "Build " + strategy.Name + " from its repository", Spec: marshalRaw(spec)}, nil
}

// managedRegistry is the managed Harbor of a cluster: its endpoint, the push credential of
// its project and its management credential, as artifact IDs.
type managedRegistry struct {
	endpoint, push, management string
}

// clusterRegistry returns the managed Harbor the cluster pulls its images from.
func (s *Server) clusterRegistry(ctx context.Context, cluster domain.ManagedResource) (managedRegistry, *managedOperationFailure) {
	var spec struct {
		HarborID string `json:"harborId"`
	}
	if json.Unmarshal(cluster.Spec, &spec) == nil && spec.HarborID != "" {
		if registry, failure := s.harborRegistry(ctx, spec.HarborID); failure == nil {
			return registry, nil
		}
	}
	return managedRegistry{}, &managedOperationFailure{status: http.StatusConflict, code: "registry_invalid", message: "The managed registry of the cluster is unavailable, so the autoscaler cannot be built."}
}

// harborRegistry returns the endpoint and credentials of a ready managed Harbor.
func (s *Server) harborRegistry(ctx context.Context, harborID string) (managedRegistry, *managedOperationFailure) {
	unavailable := &managedOperationFailure{status: http.StatusConflict, code: "registry_invalid", message: "The managed registry is unavailable."}
	harbor, err := s.store.GetManagedResource(ctx, harborID)
	if err != nil || harbor.Kind != "harbor" || harbor.Status != "ready" || harbor.ArtifactID == "" || harbor.PipelineRunID == "" {
		return managedRegistry{}, unavailable
	}
	registry := managedRegistry{endpoint: harbor.ArtifactID}
	for name, id := range map[string]*string{"registry-push-credential": &registry.push, "registry-management-credential": &registry.management} {
		credential, err := s.store.GetPipelineRunArtifact(ctx, harbor.PipelineRunID, name)
		if err != nil || credential.Type != "RegistryCredential" || !credential.Sensitive {
			return managedRegistry{}, unavailable
		}
		*id = credential.ID
	}
	return registry, nil
}
