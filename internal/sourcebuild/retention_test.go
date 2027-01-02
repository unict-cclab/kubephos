package sourcebuild

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHarbor answers the Harbor API calls of the retention setup and records the writes.
type fakeHarbor struct {
	mu          sync.Mutex
	retentionID string
	policy      string
	gcSchedule  string
	writes      map[string]string
}

func (f *fakeHarbor) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if user, password, ok := request.BasicAuth(); !ok || user != "admin" || password != "secret" {
		http.Error(response, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(request.Body)
	route := request.Method + " " + strings.TrimPrefix(request.URL.Path, "/api/v2.0")
	switch route {
	case "GET /projects/development":
		_, _ = io.WriteString(response, `{"project_id":7,"metadata":{"retention_id":"`+f.retentionID+`"}}`)
	case "GET /retentions/" + f.retentionID:
		_, _ = io.WriteString(response, f.policy)
	case "GET /system/gc/schedule":
		if f.gcSchedule == "" {
			http.NotFound(response, request)
			return
		}
		_, _ = io.WriteString(response, f.gcSchedule)
	case "POST /retentions", "POST /system/gc/schedule":
		f.writes[route] = string(body)
		response.WriteHeader(http.StatusCreated)
	case "PUT /retentions/" + f.retentionID, "PUT /system/gc/schedule":
		f.writes[route] = string(body)
	default:
		http.Error(response, "unexpected "+route, http.StatusTeapot)
	}
}

func harborFor(t *testing.T, fake *fakeHarbor) harborAPI {
	t.Helper()
	fake.writes = map[string]string{}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return harborAPI{base: server.URL + "/api/v2.0", client: server.Client(), username: "admin", password: "secret"}
}

func setUp(t *testing.T, api harborAPI) {
	t.Helper()
	if err := api.keepLatestImages(context.Background(), "development", "autoscalers"); err != nil {
		t.Fatal(err)
	}
	if err := api.scheduleCollection(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestARegistryWithoutPoliciesKeepsTheLatestThreeImagesAndCollectsWeekly(t *testing.T) {
	fake := &fakeHarbor{}
	setUp(t, harborFor(t, fake))
	var policy retentionPolicy
	if err := json.Unmarshal([]byte(fake.writes["POST /retentions"]), &policy); err != nil {
		t.Fatalf("retention policy = %q", fake.writes["POST /retentions"])
	}
	rule := policy.Rules[0]
	if len(policy.Rules) != 1 || policy.Scope.Ref != 7 || policy.Scope.Level != "project" || policy.Trigger.Settings["cron"] != retentionCron {
		t.Fatalf("policy = %+v", policy)
	}
	if rule.Template != "latestPushedK" || rule.Params["latestPushedK"] != float64(3) || rule.ScopeSelectors["repository"][0].Pattern != "autoscalers/**" {
		t.Fatalf("rule = %+v", rule)
	}
	schedule := fake.writes["POST /system/gc/schedule"]
	if !strings.Contains(schedule, `"cron":"`+collectionCron+`"`) || !strings.Contains(schedule, `"delete_untagged":false`) {
		t.Fatalf("collection schedule = %s", schedule)
	}
}

func TestTheRulesAndScheduleOfOtherRepositoriesAreKept(t *testing.T) {
	fake := &fakeHarbor{
		retentionID: "4",
		policy:      `{"id":4,"algorithm":"or","rules":[{"id":1,"action":"retain","template":"always","params":{},"tag_selectors":[{"kind":"doublestar","decoration":"matches","pattern":"**"}],"scope_selectors":{"repository":[{"kind":"doublestar","decoration":"repoMatches","pattern":"tools/**"}]}}],"trigger":{"kind":"Schedule","settings":{"cron":"0 0 5 * * *"}},"scope":{"level":"project","ref":7}}`,
		gcSchedule:  `{"schedule":{"type":"Daily","cron":"0 0 0 * * *"}}`,
	}
	setUp(t, harborFor(t, fake))
	var policy retentionPolicy
	if err := json.Unmarshal([]byte(fake.writes["PUT /retentions/4"]), &policy); err != nil {
		t.Fatalf("writes = %v", fake.writes)
	}
	if len(policy.Rules) != 2 || !strings.Contains(fake.writes["PUT /retentions/4"], `"tools/**"`) || !isFolderRule(policy.Rules[1], "autoscalers") || policy.Trigger.Settings["cron"] != "0 0 5 * * *" {
		t.Fatalf("policy = %+v", policy)
	}
	if _, changed := fake.writes["PUT /system/gc/schedule"]; changed || fake.writes["POST /system/gc/schedule"] != "" {
		t.Fatalf("the collection schedule set in Harbor was replaced: %v", fake.writes)
	}
	// The next build finds everything in place and writes nothing.
	fake.policy = fake.writes["PUT /retentions/4"]
	setUp(t, harborFor(t, fake))
	if len(fake.writes) != 0 {
		t.Fatalf("an unchanged registry was written to: %v", fake.writes)
	}
}

func TestAnUnscheduledCollectionIsScheduled(t *testing.T) {
	fake := &fakeHarbor{gcSchedule: `{"schedule":{"type":"None"}}`}
	setUp(t, harborFor(t, fake))
	if !strings.Contains(fake.writes["PUT /system/gc/schedule"], `"type":"Custom"`) {
		t.Fatalf("writes = %v", fake.writes)
	}
}

func TestHarborErrorsAreReported(t *testing.T) {
	api := harborFor(t, &fakeHarbor{})
	api.password = "wrong"
	if err := api.keepLatestImages(context.Background(), "development", "autoscalers"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("error = %v", err)
	}
}

func TestInterruptedAndSharedBuildProjectsAreRemovedButNotRunningOnes(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	stored := map[string][]string{
		"kubephos-builds":           {"kubephos-builds/autoscalers/old"},
		"kubephos-build-00000000aa": {"kubephos-build-00000000aa/autoscalers/example"},
		"kubephos-build-00000000bb": {"kubephos-build-00000000bb/autoscalers/example"},
		"kubephos-build-notabuild":  {"kubephos-build-notabuild/keep"},
	}
	created := map[string]time.Time{"kubephos-builds": now.Add(-24 * time.Hour), "kubephos-build-00000000aa": now.Add(-3 * time.Hour), "kubephos-build-00000000bb": now.Add(-10 * time.Minute), "kubephos-build-notabuild": now.Add(-48 * time.Hour)}
	deleted := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		path := strings.TrimPrefix(request.URL.EscapedPath(), "/api/v2.0")
		switch {
		case request.Method == http.MethodGet && path == "/projects":
			if request.URL.Query().Get("name") != "kubephos-build" {
				http.Error(response, "unfiltered", http.StatusTeapot)
				return
			}
			projects := []map[string]any{}
			for name := range stored {
				projects = append(projects, map[string]any{"name": name, "creation_time": created[name].Format(time.RFC3339)})
			}
			_ = json.NewEncoder(response).Encode(projects)
		case request.Method == http.MethodGet && strings.HasSuffix(path, "/repositories"):
			project := strings.TrimSuffix(strings.TrimPrefix(path, "/projects/"), "/repositories")
			repositories := []map[string]string{}
			for _, name := range stored[project] {
				repositories = append(repositories, map[string]string{"name": name})
			}
			_ = json.NewEncoder(response).Encode(repositories)
		case request.Method == http.MethodDelete && strings.Contains(path, "/repositories/"):
			project, _, _ := strings.Cut(strings.TrimPrefix(path, "/projects/"), "/repositories/")
			deleted = append(deleted, path)
			stored[project] = nil
		case request.Method == http.MethodDelete:
			project := strings.TrimPrefix(path, "/projects/")
			deleted = append(deleted, path)
			delete(stored, project)
		default:
			http.Error(response, "unexpected", http.StatusTeapot)
		}
	}))
	defer server.Close()
	api := harborAPI{base: server.URL + "/api/v2.0", client: server.Client(), username: "admin", password: "secret"}
	if err := api.removeLeftoverBuilds(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	slices.Sort(deleted)
	expected := []string{
		"/projects/kubephos-build-00000000aa",
		"/projects/kubephos-build-00000000aa/repositories/autoscalers%252Fexample",
		"/projects/kubephos-builds",
		"/projects/kubephos-builds/repositories/autoscalers%252Fold",
	}
	if !slices.Equal(deleted, expected) {
		t.Fatalf("deleted %v", deleted)
	}
}
