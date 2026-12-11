package autoscalersource

import (
	"errors"
	"regexp"
	"slices"

	"kubephos.dev/kubephos/internal/gitsource"
)

// ArtifactType and ArtifactVersion name the artifact a build from a repository hands to
// the autoscaler controller.
const (
	ArtifactType    = "AutoscalerImage"
	ArtifactVersion = "v1alpha1"
	artifactAPI     = "artifacts.kubephos.dev/v1alpha1"
)

var imageExpression = regexp.MustCompile(`^[a-z0-9.-]+(?::[0-9]+)?/[a-z0-9._/-]+@sha256:[0-9a-f]{64}$`)

// Artifact is the image built from one commit, with what its descriptor asks for.
type Artifact struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   ArtifactMetadata `json:"metadata"`
	Spec       ArtifactSpec     `json:"spec"`
}

type ArtifactMetadata struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type ArtifactSpec struct {
	// Image is the built image in the managed registry, by digest.
	Image string `json:"image"`
	// Reused tells that an earlier run had already built this commit.
	Reused bool   `json:"reused"`
	Source Source `json:"source"`
	// Parameters are the defaults of the descriptor, as a JSON object.
	Parameters  string   `json:"parameters"`
	Permissions []string `json:"permissions"`
}

// Source is the commit an image was built from.
type Source struct {
	RepositoryURL string `json:"repositoryURL"`
	Branch        string `json:"branch,omitempty"`
	Commit        string `json:"commit"`
}

// NewArtifact describes the image built from the commit of a descriptor.
func NewArtifact(descriptor Descriptor, image string, source Source, reused bool) Artifact {
	return Artifact{
		APIVersion: artifactAPI, Kind: ArtifactType,
		Metadata: ArtifactMetadata{Name: descriptor.Metadata.Name, Version: source.Commit[:12]},
		Spec:     ArtifactSpec{Image: image, Reused: reused, Source: source, Parameters: descriptor.ParameterDefaults(), Permissions: descriptor.Spec.Permissions},
	}
}

// MissingPermissions returns the permissions the image asks for beyond approved.
func (a Artifact) MissingPermissions(approved []string) []string {
	return missingPermissions(a.Spec.Permissions, approved)
}

// Validate checks that the artifact names an image by digest, an exact commit and only
// known permissions.
func (a Artifact) Validate() error {
	if a.APIVersion != artifactAPI || a.Kind != ArtifactType || !nameExpression.MatchString(a.Metadata.Name) {
		return errors.New("the autoscaler image artifact is invalid")
	}
	if !imageExpression.MatchString(a.Spec.Image) {
		return errors.New("the autoscaler image must be referenced by digest")
	}
	if gitsource.ValidateURL(a.Spec.Source.RepositoryURL) != nil || !gitsource.ValidCommit(a.Spec.Source.Commit) || a.Metadata.Version != a.Spec.Source.Commit[:12] {
		return errors.New("the autoscaler image does not name the commit it was built from")
	}
	for _, permission := range a.Spec.Permissions {
		if !slices.Contains(Permissions, permission) {
			return errors.New("the autoscaler image asks for an unknown permission")
		}
	}
	return nil
}
