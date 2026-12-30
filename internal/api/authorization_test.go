package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

// Every route of the server, asked by someone who is not an administrator: those that change
// something or show what administrators keep are refused before their handler. A new route is
// refused unless it is allowed here on purpose.
func TestAUserCannotReachTheRoutesOfAdministrators(t *testing.T) {
	s, pool := transferServer(t, "")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO users(id,username,external_id,role) VALUES('boss','boss','boss','admin'),('member','member','member','user')`); err != nil {
		t.Fatal(err)
	}
	session, token, err := s.issueSession(ctx, domain.User{ID: "member"})
	if err != nil {
		t.Fatal(err)
	}
	reached := false
	handler := s.authenticate(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	reaches := func(method, path string) bool {
		reached = false
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		r.Header.Set("X-CSRF-Token", session.CSRFToken)
		handler.ServeHTTP(httptest.NewRecorder(), r)
		return reached
	}
	source, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	mutations := []string{}
	for _, route := range regexp.MustCompile(`HandleFunc\("([A-Z]+) (/api/v1/[^"]+)"`).FindAllStringSubmatch(string(source), -1) {
		path := regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(route[2], "x")
		if mutating(route[1]) && reaches(route[1], path) {
			mutations = append(mutations, route[1]+" "+strings.TrimPrefix(route[2], "/api/v1/"))
		}
	}
	slices.Sort(mutations)
	want := []string{ // each checks whose resource it is
		"DELETE admin-requests/{id}",
		"DELETE application-deployments/{id}",
		"DELETE comparisons/{id}",
		"DELETE experiment-configurations/{id}",
		"DELETE experiments/{id}",
		"PATCH admin-requests/{id}",
		"POST account/notifications/telegram/connect",
		"POST account/notifications/telegram/disconnect",
		"POST account/notifications/telegram/test",
		"POST admin-requests",
		"POST application-deployments",
		"POST application-deployments/{id}/retry",
		"POST auth/logout",
		"POST auth/setup",
		"POST catalog/applications/{id}/resolve",
		"POST comparisons",
		"POST comparisons/{id}/refresh",
		"POST experiment-configurations",
		"POST experiment-configurations/{id}/clone",
		"POST experiment-instances",
		"POST experiment-suites",
		"POST experiments",
		"POST experiments/start",
		"POST experiments/{id}/cancel",
		"POST experiments/{id}/figures",
		"POST experiments/{id}/live-dashboard",
		"POST experiments/{id}/start-traffic",
		"POST kubernetes-clusters/{id}/live-dashboard",
		"PUT account/avatar",
		"PUT account/notifications/telegram",
		"PUT application-deployments/{id}/placement",
		"PUT comparisons/{id}",
		"PUT experiment-configurations/{id}",
	}
	if !slices.Equal(mutations, want) {
		t.Errorf("a user can ask for:\n%s", strings.Join(mutations, "\n"))
	}
	for _, path := range []string{"/api/v1/users", "/api/v1/connections/x", "/api/v1/credentials", "/api/v1/audit", "/api/v1/administration/telegram", "/api/v1/terminals/x/connect", "/api/v1/kubernetes-clusters/x/kubeconfig", "/api/v1/kubernetes-clusters/x/ssh%2Dkey"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			if reaches(method, path) {
				t.Errorf("a user can %s %s", method, path)
			}
		}
	}
	// Losing or gaining the role counts at once, in the sessions already open too.
	if _, err := pool.Exec(ctx, `UPDATE users SET role='admin' WHERE id='member'`); err != nil || !reaches(http.MethodGet, "/api/v1/users") {
		t.Fatalf("a new administrator is refused: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE users SET role='user' WHERE id='member'`); err != nil || reaches(http.MethodGet, "/api/v1/users") {
		t.Fatalf("a former administrator still gets in: %v", err)
	}
}
