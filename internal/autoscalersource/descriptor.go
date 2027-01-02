// Package autoscalersource reads an autoscaler kept in a Git repository. The descriptor
// kubephos-autoscaler.yaml, at the root of each commit, says how to build the image, which
// parameters the autoscaler takes and which permissions it needs. The format is described
// in docs/autoscaler-controller.md.
package autoscalersource

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"kubephos.dev/kubephos/internal/gitsource"
	"kubephos.dev/kubephos/internal/strategysource"
)

// DescriptorPath is where the descriptor is read from in every commit.
const DescriptorPath = "kubephos-autoscaler.yaml"

// Permissions are what an autoscaler may ask for in its descriptor. Each one is a group
// of rules of the role the controller runs with, in the application namespace only.
var Permissions = []string{"manage-hpas", "read-metrics", "resize-pods", "scale-workloads"}

var parameterExpression = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Kind is how autoscalers are built from a repository.
var Kind = strategysource.Kind{
	Name: "autoscaler", ArtifactName: "autoscaler-image", ArtifactType: "AutoscalerImage", Folder: "autoscalers", Permissions: Permissions,
	Read: func(root string) (strategysource.Strategy, error) {
		descriptor, err := Read(root)
		if err != nil {
			return strategysource.Strategy{}, err
		}
		return strategysource.Strategy{Name: descriptor.Metadata.Name, Build: descriptor.Spec.Build, Parameters: descriptor.ParameterDefaults(), Permissions: descriptor.Spec.Permissions}, nil
	},
}

// Descriptor is the content of kubephos-autoscaler.yaml.
type Descriptor struct {
	APIVersion string                  `yaml:"apiVersion" json:"apiVersion"`
	Kind       string                  `yaml:"kind" json:"kind"`
	Metadata   strategysource.Metadata `yaml:"metadata" json:"metadata"`
	Spec       Spec                    `yaml:"spec" json:"spec"`
}

type Spec struct {
	Runtime     string               `yaml:"runtime" json:"runtime"`
	Build       strategysource.Build `yaml:"build" json:"build"`
	Defaults    Defaults             `yaml:"defaults" json:"defaults"`
	Parameters  map[string]Parameter `yaml:"parameters" json:"parameters"`
	Permissions []string             `yaml:"permissions" json:"permissions"`
}

// Defaults are the settings a new Catalog entry starts with. The replica bounds are
// optional: an autoscaler with bounds of its own leaves them out.
type Defaults struct {
	IntervalSeconds int `yaml:"intervalSeconds" json:"intervalSeconds"`
	MinReplicas     int `yaml:"minReplicas" json:"minReplicas,omitempty"`
	MaxReplicas     int `yaml:"maxReplicas" json:"maxReplicas,omitempty"`
}

// Settings returns the defaults as the settings of a Catalog entry, without the bounds
// left out.
func (d Defaults) Settings() map[string]any {
	settings := map[string]any{"intervalSeconds": d.IntervalSeconds}
	if d.MinReplicas != 0 {
		settings["minReplicas"] = d.MinReplicas
	}
	if d.MaxReplicas != 0 {
		settings["maxReplicas"] = d.MaxReplicas
	}
	return settings
}

// ValidateReplicaBounds checks optional replica bounds, where 0 means not set: each is
// between 1 and 1000, and the minimum is not above the maximum.
func ValidateReplicaBounds(minimum, maximum int) error {
	if minimum < 0 || minimum > 1000 || maximum < 0 || maximum > 1000 || minimum != 0 && maximum != 0 && minimum > maximum {
		return errors.New("replica bounds, when set, must satisfy 1 <= minimum <= maximum <= 1000")
	}
	return nil
}

// Parameter is an environment variable the autoscaler reads, with its default value.
type Parameter struct {
	Title       string   `yaml:"title" json:"title,omitempty"`
	Description string   `yaml:"description" json:"description,omitempty"`
	Default     string   `yaml:"default" json:"default"`
	Enum        []string `yaml:"enum" json:"enum,omitempty"`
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

// Fetch reads the descriptor of a commit of the repository.
func Fetch(ctx context.Context, repository gitsource.Repository, commit string) (Descriptor, error) {
	return strategysource.Fetch(ctx, repository, commit, Read)
}

// ValidParameterName reports whether name can be passed as a parameter: an environment
// variable name, not starting with KUBEPHOS_ and not HOME, which the contract reserves.
func ValidParameterName(name string) bool {
	return parameterExpression.MatchString(name) && !strings.HasPrefix(strings.ToUpper(name), "KUBEPHOS_") && name != "HOME"
}

// ParameterDefaults returns the default value of every parameter, as a JSON object.
func (d Descriptor) ParameterDefaults() string {
	values := map[string]string{}
	for name, parameter := range d.Spec.Parameters {
		values[name] = parameter.Default
	}
	raw, _ := json.Marshal(values)
	return string(raw)
}

func (d *Descriptor) normalize() error {
	if err := strategysource.ValidateHeader(d.APIVersion, d.Kind, "Autoscaler", d.Metadata); err != nil {
		return err
	}
	if d.Spec.Runtime != "controller" {
		return errors.New("spec.runtime must be controller")
	}
	if err := d.Spec.Build.Normalize(); err != nil {
		return err
	}
	defaults := &d.Spec.Defaults
	if defaults.IntervalSeconds == 0 {
		defaults.IntervalSeconds = 15
	}
	if defaults.IntervalSeconds < 5 || defaults.IntervalSeconds > 3600 {
		return errors.New("spec.defaults.intervalSeconds must be between 5 and 3600")
	}
	if err := ValidateReplicaBounds(defaults.MinReplicas, defaults.MaxReplicas); err != nil {
		return fmt.Errorf("spec.defaults: %w", err)
	}
	if len(d.Spec.Parameters) > 200 {
		return errors.New("spec.parameters may hold up to 200 parameters")
	}
	if d.Spec.Parameters == nil {
		d.Spec.Parameters = map[string]Parameter{}
	}
	for name, parameter := range d.Spec.Parameters {
		if !ValidParameterName(name) {
			return fmt.Errorf("parameter %q must be a variable name of letters, digits and underscores, not starting with KUBEPHOS_", name)
		}
		if len(parameter.Title) > 80 || len(parameter.Description) > 280 || len(parameter.Default) > 4096 || len(parameter.Enum) > 50 {
			return fmt.Errorf("parameter %s is too long", name)
		}
		if len(parameter.Enum) > 0 && !slices.Contains(parameter.Enum, parameter.Default) {
			return fmt.Errorf("the default of parameter %s must be one of its values", name)
		}
	}
	seen := map[string]bool{}
	for _, permission := range d.Spec.Permissions {
		if !slices.Contains(Permissions, permission) {
			return fmt.Errorf("permission %q is unknown; use %s", permission, strings.Join(Permissions, ", "))
		}
		if seen[permission] {
			return fmt.Errorf("permission %s is listed twice", permission)
		}
		seen[permission] = true
	}
	if d.Spec.Permissions == nil {
		d.Spec.Permissions = []string{}
	}
	sort.Strings(d.Spec.Permissions)
	return nil
}
