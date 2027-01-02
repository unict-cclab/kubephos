// Package strategysource holds what the descriptors of the strategies kept in a Git
// repository have in common, whatever their kind: each kind has a package of its own, such
// as autoscalersource, with the rest of its descriptor.
package strategysource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/gitsource"
)

const (
	apiVersion      = "kubephos.dev/v1alpha1"
	descriptorLimit = 64 << 10
)

var nameExpression = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
var pathExpression = regexp.MustCompile(`^[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)*$`)

type Metadata struct {
	Name        string `yaml:"name" json:"name"`
	Description string `yaml:"description" json:"description,omitempty"`
}

// Build is the part of the repository the image is built from.
type Build struct {
	Context    string `yaml:"context" json:"context"`
	Dockerfile string `yaml:"dockerfile" json:"dockerfile"`
}

// Decode reads a descriptor, refusing the fields it does not know.
func Decode(raw []byte, descriptor any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	decoder.KnownFields(true)
	return decoder.Decode(descriptor)
}

// ReadFile reads the descriptor called name at the root of a checked-out commit.
func ReadFile(root, name string) ([]byte, error) {
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("the commit has no %s at the root of the repository", name)
	}
	if !info.Mode().IsRegular() || info.Size() > descriptorLimit {
		return nil, fmt.Errorf("%s must be a regular file of at most 64 KiB", name)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, descriptorLimit+1))
}

// Fetch checks a commit of the repository out and reads its descriptor with read.
func Fetch[Descriptor any](ctx context.Context, repository gitsource.Repository, commit string, read func(root string) (Descriptor, error)) (Descriptor, error) {
	var none Descriptor
	directory, err := os.MkdirTemp("", "kubephos-descriptor-")
	if err != nil {
		return none, err
	}
	defer os.RemoveAll(directory)
	if err := repository.Checkout(ctx, commit, directory); err != nil {
		return none, err
	}
	return read(directory)
}

// ValidateHeader checks the version, the kind and the metadata of a descriptor.
func ValidateHeader(version, kind, expectedKind string, metadata Metadata) error {
	if version != apiVersion || kind != expectedKind {
		return fmt.Errorf("apiVersion must be %s and kind %s", apiVersion, expectedKind)
	}
	if !ValidName(metadata.Name) {
		return errors.New("metadata.name must be lowercase letters, digits and dashes, up to 63 characters")
	}
	if len(metadata.Description) > 280 {
		return errors.New("metadata.description must not exceed 280 characters")
	}
	return nil
}

// ValidName reports whether name can be the name of a strategy.
func ValidName(name string) bool {
	return nameExpression.MatchString(name)
}

// Normalize fills in the paths left out and checks that they stay in the repository.
func (b *Build) Normalize() error {
	if b.Context == "" {
		b.Context = "."
	}
	if b.Dockerfile == "" {
		b.Dockerfile = "Dockerfile"
	}
	if b.Context != "." && !safePath(b.Context) || !safePath(b.Dockerfile) {
		return errors.New("spec.build.context and spec.build.dockerfile must be relative paths inside the repository")
	}
	return nil
}

func safePath(value string) bool {
	if len(value) > 256 || !pathExpression.MatchString(value) {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}
