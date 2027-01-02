package strategysource

import "slices"

// Kind is a kind of strategy that can be built from a repository.
type Kind struct {
	// Name is the kind of its Catalog entries.
	Name string
	// ArtifactName and ArtifactType are what a build hands to the plugin that runs it.
	ArtifactName string
	ArtifactType string
	// Folder holds its images in the registry project.
	Folder string
	// Permissions are those its descriptor may ask for.
	Permissions []string
	// Read reads its descriptor at the root of a checked-out commit.
	Read func(root string) (Strategy, error)
}

// Strategy is what a build needs from a descriptor, whatever its kind.
type Strategy struct {
	Name  string
	Build Build
	// Parameters are the defaults of the descriptor, as a JSON object.
	Parameters  string
	Permissions []string
}

// MissingPermissions returns the requested permissions beyond the approved ones.
func MissingPermissions(requested, approved []string) []string {
	missing := []string{}
	for _, permission := range requested {
		if !slices.Contains(approved, permission) {
			missing = append(missing, permission)
		}
	}
	return missing
}
