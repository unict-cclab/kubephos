// Package nodeautoscaling defines provider-independent decisions for application pools.
// A policy proposes a size; infrastructure credentials and lifecycle remain in KubePhos.
package nodeautoscaling

import (
	"encoding/json"
	"errors"
	"fmt"
	"kubephos.dev/kubephos/internal/clustercapacity"
	"regexp"
	"strings"
	"time"
)

const DefaultPolicyID = "pending-pods-default"

// DefaultPolicy is built in; it does not require a catalog entry.
func DefaultPolicy() Policy {
	return Policy{ID: DefaultPolicyID, Name: "Pending Pods (Default)", Kind: "pending-pods", Parameters: json.RawMessage(`{}`)}
}

type InvalidSettings struct{ Message string }

func (e *InvalidSettings) Error() string { return e.Message }

type Policy struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Image      string          `json:"image,omitempty"`
	Parameters json.RawMessage `json:"parameters"`
	CreatedBy  string          `json:"createdBy,omitempty"`
	ModifiedBy string          `json:"modifiedBy,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

type Settings struct {
	Member          string          `json:"member"`
	Pool            string          `json:"pool"`
	Enabled         bool            `json:"enabled"`
	PolicyID        string          `json:"policyId"`
	MinNodes        int             `json:"minNodes"`
	MaxNodes        int             `json:"maxNodes"`
	IntervalSeconds int             `json:"intervalSeconds"`
	CooldownSeconds int             `json:"cooldownSeconds"`
	Parameters      json.RawMessage `json:"parameters"`
	Revision        int64           `json:"revision"`
}

var imagePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/@-]{0,511}$`)

func (p Policy) Validate() error {
	if strings.TrimSpace(p.Name) == "" || len([]rune(p.Name)) > 120 {
		return errors.New("Name must contain 1–120 characters.")
	}
	switch p.Kind {
	case "pending-pods":
		if p.Image != "" {
			return errors.New("Only custom policies accept an image.")
		}
	case "custom-image":
		if !imagePattern.MatchString(p.Image) || !strings.Contains(p.Image, "/") || !(strings.Contains(p.Image[strings.LastIndex(p.Image, "/")+1:], ":") || strings.Contains(p.Image, "@sha256:")) {
			return errors.New("Use a versioned image reference.")
		}
	default:
		return errors.New("Select a supported policy type.")
	}
	return ValidateParameters(p.Parameters)
}
func ValidateParameters(raw json.RawMessage) error {
	var value map[string]any
	if len(raw) == 0 || len(raw) > 16384 || json.Unmarshal(raw, &value) != nil || value == nil {
		return errors.New("Parameters must be a JSON object of at most 16 KiB.")
	}
	return nil
}
func (s Settings) Validate(count int) error {
	if s.Pool == "" || len(s.Pool) > 32 || len(s.Member) > 63 {
		return errors.New("Select an application pool.")
	}
	if s.IntervalSeconds < 30 || s.IntervalSeconds > 3600 {
		return errors.New("Check interval must be between 30 and 3600 seconds.")
	}
	if s.CooldownSeconds < 60 || s.CooldownSeconds > 86400 {
		return errors.New("Cooldown must be between 60 and 86400 seconds.")
	}
	if s.MinNodes < 1 || s.MaxNodes < s.MinNodes || s.MaxNodes > 12 {
		return errors.New("Node bounds must satisfy 1 ≤ minimum ≤ maximum ≤ 12.")
	}
	if s.Enabled && count > s.MaxNodes {
		return errors.New("Maximum nodes must be at least the current node count.")
	}
	if s.Enabled && s.PolicyID == "" {
		return errors.New("Select a cluster autoscaler.")
	}
	return ValidateParameters(s.Parameters)
}

type Node struct {
	ResourceVersion string                    `json:"-"`
	Annotations     map[string]string         `json:"-"`
	Allocatable     clustercapacity.Resources `json:"allocatable"`
	Requested       clustercapacity.Resources `json:"requested"`
	Name            string                    `json:"name"`
	Labels          map[string]string         `json:"labels"`
	Ready           bool                      `json:"ready"`
	Unschedulable   bool                      `json:"unschedulable"`
	WorkloadPods    int                       `json:"workloadPods"`
}
type PendingPod struct {
	Namespace     string            `json:"namespace"`
	Name          string            `json:"name"`
	NodeSelector  map[string]string `json:"nodeSelector"`
	Unschedulable bool              `json:"unschedulable"`
}
type Snapshot struct {
	APIVersion   string          `json:"apiVersion"`
	Cluster      string          `json:"cluster"`
	Pool         string          `json:"pool"`
	CurrentNodes int             `json:"currentNodes"`
	MinNodes     int             `json:"minNodes"`
	MaxNodes     int             `json:"maxNodes"`
	Nodes        []Node          `json:"nodes"`
	PendingPods  []PendingPod    `json:"pendingPods"`
	Parameters   json.RawMessage `json:"parameters"`
}
type Decision struct {
	DesiredNodes int    `json:"desiredNodes"`
	Reason       string `json:"reason"`
}

func DecodeDecision(raw []byte, snapshot Snapshot) (Decision, error) {
	var d Decision
	if len(raw) > 16384 || json.Unmarshal(raw, &d) != nil {
		return d, errors.New("Policy must return a JSON decision.")
	}
	if d.DesiredNodes < snapshot.MinNodes || d.DesiredNodes > snapshot.MaxNodes {
		return d, errors.New("Policy decision exceeds the pool bounds.")
	}
	if len([]rune(d.Reason)) > 500 {
		return d, errors.New("Policy reason must contain at most 500 characters.")
	}
	return d, nil
}

// PendingDecision conservatively adds one node for pods explicitly targeting this
// pool. It never interprets unrelated pending pods as a demand for more machines.
// Empty-node removal is shared by every policy in the infrastructure adapter.
func PendingDecision(s Snapshot) Decision {
	if s.CurrentNodes < s.MinNodes {
		return Decision{s.MinNodes, "Pool is below its minimum size."}
	}
	for _, pod := range s.PendingPods {
		if !pod.Unschedulable || pod.NodeSelector["kubephos.dev/pool"] != s.Pool {
			continue
		}
		if s.CurrentNodes < s.MaxNodes {
			return Decision{s.CurrentNodes + 1, fmt.Sprintf("Pending pods target pool %s.", s.Pool)}
		}
		return Decision{s.CurrentNodes, "Pool has reached its maximum size."}
	}
	if s.CurrentNodes > s.MinNodes && CanRemove(s, fmt.Sprintf("%s-%s-%d", s.Cluster, s.Pool, s.CurrentNodes)) {
		return Decision{s.CurrentNodes - 1, "The trailing pool node is empty."}
	}
	return Decision{s.CurrentNodes, "No scaling is needed."}
}

// Only the trailing node may be removed by the current topology reconciler. Never
// evict workloads speculatively: custom policies must obey this same invariant.
func CanRemove(s Snapshot, name string) bool {
	for _, node := range s.Nodes {
		if node.Name == name {
			return node.Ready && !node.Unschedulable && node.WorkloadPods == 0
		}
	}
	return false
}
