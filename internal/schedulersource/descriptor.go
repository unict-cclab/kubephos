// Package schedulersource reads a scheduler kept in a Git repository, from the descriptor
// kubephos-scheduler.yaml at the root of each commit. Nothing uses it yet: README.md
// says what is missing to offer it in the Catalog.
package schedulersource

import (
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/strategysource"
)

// DescriptorPath is where the descriptor is read from in every commit.
const DescriptorPath = "kubephos-scheduler.yaml"

// Kind is how schedulers are built from a repository.
var Kind = strategysource.Kind{
	Name: "scheduler", ArtifactName: "scheduler-image", ArtifactType: "SchedulerImage", Folder: "schedulers",
	Read: func(root string) (strategysource.Strategy, error) {
		descriptor, err := Read(root)
		if err != nil {
			return strategysource.Strategy{}, err
		}
		return strategysource.Strategy{Name: descriptor.Metadata.Name, Build: descriptor.Spec.Build, Parameters: "{}", Permissions: []string{}}, nil
	},
}

// Descriptor is the content of kubephos-scheduler.yaml.
type Descriptor struct {
	APIVersion string                  `yaml:"apiVersion" json:"apiVersion"`
	Kind       string                  `yaml:"kind" json:"kind"`
	Metadata   strategysource.Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec                    `yaml:"spec" json:"spec"`
}

type Spec struct {
	Build strategysource.Build `yaml:"build" json:"build"`
	// Configuration is the KubeSchedulerConfiguration a new Catalog entry starts with.
	// Without it, the entry starts with the one of KubePhos.
	Configuration string `yaml:"configuration" json:"configuration,omitempty"`
}

// Parse reads and validates a descriptor, filling in the defaults it leaves out.
func Parse(raw []byte) (Descriptor, error) {
	var descriptor Descriptor
	if err := strategysource.Decode(raw, &descriptor); err != nil {
		return Descriptor{}, fmt.Errorf("%s is not a valid descriptor: %w", DescriptorPath, err)
	}
	if err := descriptor.normalize(); err != nil {
		return Descriptor{}, fmt.Errorf("%s: %w", DescriptorPath, err)
	}
	return descriptor, nil
}

// Read reads the descriptor at the root of a checked-out commit.
func Read(root string) (Descriptor, error) {
	raw, err := strategysource.ReadFile(root, DescriptorPath)
	if err != nil {
		return Descriptor{}, err
	}
	return Parse(raw)
}

func (d *Descriptor) normalize() error {
	if err := strategysource.ValidateHeader(d.APIVersion, d.Kind, "Scheduler", d.Metadata); err != nil {
		return err
	}
	if err := d.Spec.Build.Normalize(); err != nil {
		return err
	}
	if d.Spec.Configuration == "" {
		return nil
	}
	var configuration struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string `yaml:"kind"`
	}
	if yaml.Unmarshal([]byte(d.Spec.Configuration), &configuration) != nil || configuration.Kind != "KubeSchedulerConfiguration" || !strings.HasPrefix(configuration.APIVersion, "kubescheduler.config.k8s.io/") {
		return errors.New("spec.configuration must be a KubeSchedulerConfiguration")
	}
	return nil
}
