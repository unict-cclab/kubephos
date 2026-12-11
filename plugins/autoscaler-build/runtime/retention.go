package autoscalerbuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"kubephos.dev/kubephos/internal/domain"
	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

// The managed registry keeps the latest images of each autoscaler repository: a retention
// rule of the registry project deletes the older ones every week, and the garbage
// collection that follows frees their space. Every build sets both up through the Harbor
// API, so registries installed before get them too.
const (
	// keptImages is how many of the latest pushed images each repository keeps.
	keptImages = 3
	// retentionPattern selects the repositories of the autoscaler images, in the project.
	retentionPattern = "autoscalers/**"
	// Harbor cron expressions, with seconds: Sundays at 02:00, then at 03:00.
	retentionCron  = "0 0 2 * * 0"
	collectionCron = "0 0 3 * * 0"
)

type managementCredential struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Role string `json:"role"`
	} `json:"metadata"`
	Spec struct {
		Server   string `json:"server"`
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"spec"`
}

type retentionPolicy struct {
	ID        int64            `json:"id,omitempty"`
	Algorithm string           `json:"algorithm"`
	Rules     []retentionRule  `json:"rules"`
	Trigger   retentionTrigger `json:"trigger"`
	Scope     retentionScope   `json:"scope"`
}

type retentionRule struct {
	ID             int64                          `json:"id,omitempty"`
	Priority       int                            `json:"priority,omitempty"`
	Disabled       bool                           `json:"disabled"`
	Action         string                         `json:"action"`
	Template       string                         `json:"template"`
	Params         map[string]any                 `json:"params"`
	TagSelectors   []retentionSelector            `json:"tag_selectors"`
	ScopeSelectors map[string][]retentionSelector `json:"scope_selectors"`
}

type retentionSelector struct {
	Kind       string `json:"kind"`
	Decoration string `json:"decoration"`
	Pattern    string `json:"pattern"`
	Extras     string `json:"extras,omitempty"`
}

type retentionTrigger struct {
	Kind     string         `json:"kind"`
	Settings map[string]any `json:"settings"`
}

type retentionScope struct {
	Level string `json:"level"`
	Ref   int64  `json:"ref"`
}

type collectionSchedule struct {
	Schedule *struct {
		Type string `json:"type"`
		Cron string `json:"cron"`
	} `json:"schedule"`
}

// harborAPI calls the Harbor API with the management identity of the registry.
type harborAPI struct {
	base     string
	client   *http.Client
	username string
	password string
}

func (clusterBuilder) Retain(ctx context.Context, step domain.PlanStep) error {
	target, err := ocibuild.ResolveTarget(step)
	if err != nil {
		return err
	}
	api, err := newHarborAPI(step, target)
	if err != nil {
		return err
	}
	if err := api.keepLatestImages(ctx, target.Access().Project); err != nil {
		return err
	}
	return api.scheduleCollection(ctx)
}

func newHarborAPI(step domain.PlanStep, target ocibuild.Target) (harborAPI, error) {
	var credential managementCredential
	input, ok := step.ResolvedInputs["registry-management-credential"]
	if !ok || json.Unmarshal(input.Value, &credential) != nil {
		return harborAPI{}, errors.New("the management credential of the registry is unavailable")
	}
	if credential.Kind != "RegistryCredential" || credential.Metadata.Role != "management" || credential.Spec.Server != target.Access().Host || credential.Spec.Username == "" || credential.Spec.Password == "" {
		return harborAPI{}, errors.New("the management credential does not belong to the registry")
	}
	client, err := target.Client()
	if err != nil {
		return harborAPI{}, err
	}
	return harborAPI{base: target.URL() + "/api/v2.0", client: client, username: credential.Spec.Username, password: credential.Spec.Password}, nil
}

// keepLatestImages adds the autoscaler rule to the retention policy of the project, or
// creates the policy. Rules for other repositories are kept as they are.
func (api harborAPI) keepLatestImages(ctx context.Context, project string) error {
	var details struct {
		ProjectID int64 `json:"project_id"`
		Metadata  struct {
			RetentionID string `json:"retention_id"`
		} `json:"metadata"`
	}
	if err := api.call(ctx, http.MethodGet, "/projects/"+url.PathEscape(project), nil, &details, http.StatusOK); err != nil {
		return err
	}
	if details.ProjectID <= 0 {
		return fmt.Errorf("registry project %s is unavailable", project)
	}
	if details.Metadata.RetentionID == "" {
		policy := retentionPolicy{Algorithm: "or", Rules: []retentionRule{autoscalerRule()}, Trigger: weeklyTrigger(), Scope: retentionScope{Level: "project", Ref: details.ProjectID}}
		return api.call(ctx, http.MethodPost, "/retentions", policy, nil, http.StatusCreated)
	}
	if _, err := strconv.ParseInt(details.Metadata.RetentionID, 10, 64); err != nil {
		return errors.New("the retention policy of the registry project is invalid")
	}
	var policy retentionPolicy
	if err := api.call(ctx, http.MethodGet, "/retentions/"+details.Metadata.RetentionID, nil, &policy, http.StatusOK); err != nil {
		return err
	}
	if !mergeAutoscalerRule(&policy) {
		return nil
	}
	return api.call(ctx, http.MethodPut, "/retentions/"+details.Metadata.RetentionID, policy, nil, http.StatusOK)
}

// mergeAutoscalerRule puts the autoscaler rule in the policy and a weekly schedule when
// it has none. It reports whether the policy changed.
func mergeAutoscalerRule(policy *retentionPolicy) bool {
	rules := make([]retentionRule, 0, len(policy.Rules)+1)
	current := false
	for _, rule := range policy.Rules {
		if !isAutoscalerRule(rule) {
			rules = append(rules, rule)
			continue
		}
		current = !rule.Disabled && rule.Action == "retain" && rule.Template == "latestPushedK" && fmt.Sprint(rule.Params["latestPushedK"]) == strconv.Itoa(keptImages)
	}
	cron, _ := policy.Trigger.Settings["cron"].(string)
	scheduled := policy.Trigger.Kind == "Schedule" && cron != ""
	if current && scheduled {
		return false
	}
	policy.Rules = append(rules, autoscalerRule())
	if policy.Algorithm == "" {
		policy.Algorithm = "or"
	}
	if !scheduled {
		policy.Trigger = weeklyTrigger()
	}
	return true
}

func isAutoscalerRule(rule retentionRule) bool {
	for _, selector := range rule.ScopeSelectors["repository"] {
		if selector.Pattern == retentionPattern {
			return true
		}
	}
	return false
}

// autoscalerRule keeps the latest pushed images of each autoscaler repository, tagged or not.
func autoscalerRule() retentionRule {
	return retentionRule{
		Action: "retain", Template: "latestPushedK", Params: map[string]any{"latestPushedK": keptImages},
		TagSelectors:   []retentionSelector{{Kind: "doublestar", Decoration: "matches", Pattern: "**", Extras: `{"untagged":true}`}},
		ScopeSelectors: map[string][]retentionSelector{"repository": {{Kind: "doublestar", Decoration: "repoMatches", Pattern: retentionPattern}}},
	}
}

func weeklyTrigger() retentionTrigger {
	return retentionTrigger{Kind: "Schedule", Settings: map[string]any{"cron": retentionCron}}
}

// scheduleCollection schedules a weekly garbage collection, which frees the space of
// deleted images, unless the registry already has a schedule.
func (api harborAPI) scheduleCollection(ctx context.Context) error {
	var current collectionSchedule
	if err := api.call(ctx, http.MethodGet, "/system/gc/schedule", nil, &current, http.StatusOK, http.StatusNotFound); err != nil {
		return err
	}
	if current.Schedule != nil && current.Schedule.Type != "" && current.Schedule.Type != "None" {
		return nil
	}
	schedule := map[string]any{"schedule": map[string]string{"type": "Custom", "cron": collectionCron}, "parameters": map[string]any{"delete_untagged": false, "workers": 1}}
	if current.Schedule == nil {
		return api.call(ctx, http.MethodPost, "/system/gc/schedule", schedule, nil, http.StatusCreated, http.StatusOK)
	}
	return api.call(ctx, http.MethodPut, "/system/gc/schedule", schedule, nil, http.StatusOK)
}

// call sends one request and decodes a successful JSON answer into out.
func (api harborAPI) call(ctx context.Context, method, path string, body, out any, accepted ...int) error {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, api.base+path, payload)
	if err != nil {
		return err
	}
	request.SetBasicAuth(api.username, api.password)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Is-Resource-Name", "true")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := api.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	for _, status := range accepted {
		if response.StatusCode != status {
			continue
		}
		if out != nil && status == http.StatusOK && len(bytes.TrimSpace(answer)) > 0 {
			if err := json.Unmarshal(answer, out); err != nil {
				return fmt.Errorf("Harbor %s %s returned invalid JSON", method, path)
			}
		}
		return nil
	}
	return fmt.Errorf("Harbor %s %s returned %s", method, path, response.Status)
}
