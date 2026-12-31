// Package sourcebuild builds the image of a strategy kept in a Git repository, in a
// temporary pod of the cluster of the run, and publishes it to the managed registry. It
// does not know the kind of the strategy: the plugin that uses it reads the descriptor of
// the repository and chooses the folder of the registry its images go to.
package sourcebuild

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"kubephos.dev/kubephos/internal/gitsource"
)

// TokenKind is the kind of the credential that holds the access token of a private
// repository, bound to that repository.
const TokenKind = "git-access-token"

var slugExpression = regexp.MustCompile(`[^a-z0-9]+`)

// Token is the value of a git-access-token credential.
type Token struct {
	RepositoryURL string `json:"repositoryURL"`
	Token         string `json:"token"`
}

// Repository is the Git side of a build.
type Repository interface {
	Resolve(context.Context, string) (string, error)
	Checkout(context.Context, string, string) error
}

// OpenRepository returns the repository with the token tokenRef names among the secrets,
// if any. A token is used only for the repository it was saved with.
func OpenRepository(repositoryURL, tokenRef string, secrets map[string]json.RawMessage) (gitsource.Repository, error) {
	repository := gitsource.Repository{URL: repositoryURL}
	if tokenRef == "" {
		return repository, nil
	}
	var token Token
	raw, ok := secrets[tokenRef]
	if !ok || json.Unmarshal(raw, &token) != nil || token.Token == "" {
		return repository, errors.New("the access token of the repository is unavailable")
	}
	if token.RepositoryURL != repositoryURL {
		return repository, errors.New("the access token was saved for another repository")
	}
	repository.Token = token.Token
	return repository, nil
}

// ImageName is where the images of a repository are kept in the registry project.
func ImageName(folder, repositoryURL string) string {
	path := strings.TrimPrefix(repositoryURL, "https://")
	if _, rest, found := strings.Cut(path, "/"); found {
		path = rest
	}
	slug := strings.Trim(slugExpression.ReplaceAllString(strings.ToLower(strings.TrimSuffix(path, ".git")), "-"), "-")
	if len(slug) > 120 {
		slug = strings.TrimRight(slug[:120], "-")
	}
	return folder + "/" + slug
}
