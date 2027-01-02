package sourcebuild

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

// The managed registry keeps the latest images of each repository: a retention
// rule of the registry project deletes the older ones every week, and the garbage
// collection that follows frees their space. Every build sets both up through the Harbor
// API, so registries installed before get them too, and removes the staging projects
// that builds interrupted by a restart of KubePhos left behind.
const (
	// KeptImages is how many of the latest pushed images each repository keeps.
	KeptImages = 3
	// Harbor cron expressions, with seconds: Sundays at 02:00, then at 03:00.
	retentionCron  = "0 0 2 * * 0"
	collectionCron = "0 0 3 * * 0"
)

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

// Retain keeps the latest images of the repositories in the folder of the registry project.
func (Cluster) Retain(ctx context.Context, step domain.PlanStep, folder string) error {
	target, err := ocibuild.ResolveTarget(step)
	if err != nil {
		return err
	}
	api, err := newHarborAPI(step, target)
	if err != nil {
		return err
	}
	if err := api.keepLatestImages(ctx, target.Access().Project, folder); err != nil {
		return err
	}
	if err := api.removeLeftoverBuilds(ctx, time.Now()); err != nil {
		return err
	}
	return api.scheduleCollection(ctx)
}

// legacyBuildProject is the staging project all builds shared before each had its own.
const legacyBuildProject = "kubephos-builds"

var buildProjectName = regexp.MustCompile(`^kubephos-build-[0-9a-f]{10}$`)

// removeLeftoverBuilds deletes, with their images, the staging projects of builds that
// ended long ago, and the project builds shared before. A build removes its own project
// when it ends; one is left only when KubePhos stopped during the build, whose pod has
// stopped by then.
func (api harborAPI) removeLeftoverBuilds(ctx context.Context, now time.Time) error {
	const pageSize = 100
	for page := 1; ; page++ {
		var projects []struct {
			Name         string    `json:"name"`
			CreationTime time.Time `json:"creation_time"`
		}
		if err := api.call(ctx, http.MethodGet, fmt.Sprintf("/projects?name=kubephos-build&page=%d&page_size=%d", page, pageSize), nil, &projects, http.StatusOK); err != nil {
			return err
		}
		for _, project := range projects {
			leftover := project.Name == legacyBuildProject || buildProjectName.MatchString(project.Name) && now.Sub(project.CreationTime) > 2*buildTimeout
			if !leftover {
				continue
			}
			if err := api.deleteProjectWithImages(ctx, project.Name); err != nil {
				return err
			}
		}
		if len(projects) < pageSize {
			return nil
		}
	}
}

// deleteProjectWithImages deletes the repositories of a project, then the project.
func (api harborAPI) deleteProjectWithImages(ctx context.Context, project string) error {
	for {
		var repositories []struct {
			Name string `json:"name"`
		}
		if err := api.call(ctx, http.MethodGet, "/projects/"+url.PathEscape(project)+"/repositories?page_size=100", nil, &repositories, http.StatusOK, http.StatusNotFound); err != nil {
			return err
		}
		if len(repositories) == 0 {
			return api.deleteProject(ctx, project)
		}
		for _, repository := range repositories {
			if err := api.deleteRepository(ctx, project, strings.TrimPrefix(repository.Name, project+"/")); err != nil {
				return err
			}
		}
	}
}

// keepLatestImages adds the rule of the folder to the retention policy of the project, or
// creates the policy. Rules for other repositories are kept as they are.
func (api harborAPI) keepLatestImages(ctx context.Context, project, folder string) error {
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
		policy := retentionPolicy{Algorithm: "or", Rules: []retentionRule{folderRule(folder)}, Trigger: weeklyTrigger(), Scope: retentionScope{Level: "project", Ref: details.ProjectID}}
		return api.call(ctx, http.MethodPost, "/retentions", policy, nil, http.StatusCreated)
	}
	if _, err := strconv.ParseInt(details.Metadata.RetentionID, 10, 64); err != nil {
		return errors.New("the retention policy of the registry project is invalid")
	}
	var policy retentionPolicy
	if err := api.call(ctx, http.MethodGet, "/retentions/"+details.Metadata.RetentionID, nil, &policy, http.StatusOK); err != nil {
		return err
	}
	if !mergeFolderRule(&policy, folder) {
		return nil
	}
	return api.call(ctx, http.MethodPut, "/retentions/"+details.Metadata.RetentionID, policy, nil, http.StatusOK)
}

// mergeFolderRule puts the rule of the folder in the policy and a weekly schedule when
// it has none. It reports whether the policy changed.
func mergeFolderRule(policy *retentionPolicy, folder string) bool {
	rules := make([]retentionRule, 0, len(policy.Rules)+1)
	current := false
	for _, rule := range policy.Rules {
		if !isFolderRule(rule, folder) {
			rules = append(rules, rule)
			continue
		}
		current = !rule.Disabled && rule.Action == "retain" && rule.Template == "latestPushedK" && fmt.Sprint(rule.Params["latestPushedK"]) == strconv.Itoa(KeptImages)
	}
	cron, _ := policy.Trigger.Settings["cron"].(string)
	scheduled := policy.Trigger.Kind == "Schedule" && cron != ""
	if current && scheduled {
		return false
	}
	policy.Rules = append(rules, folderRule(folder))
	if policy.Algorithm == "" {
		policy.Algorithm = "or"
	}
	if !scheduled {
		policy.Trigger = weeklyTrigger()
	}
	return true
}

func isFolderRule(rule retentionRule, folder string) bool {
	for _, selector := range rule.ScopeSelectors["repository"] {
		if selector.Pattern == folderPattern(folder) {
			return true
		}
	}
	return false
}

// folderPattern selects the repositories of a folder of the registry project.
func folderPattern(folder string) string {
	return folder + "/**"
}

// folderRule keeps the latest pushed images of each repository of the folder, tagged or not.
func folderRule(folder string) retentionRule {
	return retentionRule{
		Action: "retain", Template: "latestPushedK", Params: map[string]any{"latestPushedK": KeptImages},
		TagSelectors:   []retentionSelector{{Kind: "doublestar", Decoration: "matches", Pattern: "**", Extras: `{"untagged":true}`}},
		ScopeSelectors: map[string][]retentionSelector{"repository": {{Kind: "doublestar", Decoration: "repoMatches", Pattern: folderPattern(folder)}}},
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
