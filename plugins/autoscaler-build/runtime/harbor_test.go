package autoscalerbuild

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestABuildRobotMayOnlyPushToTheBuildProjectAndIsRemovedWithItsImage(t *testing.T) {
	requests := []string{}
	var robotRequest map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests = append(requests, request.Method+" "+strings.TrimPrefix(request.RequestURI, "/api/v2.0"))
		body, _ := io.ReadAll(request.Body)
		switch request.Method + " " + request.URL.Path {
		case "POST /api/v2.0/projects":
			response.WriteHeader(http.StatusConflict)
		case "POST /api/v2.0/robots":
			_ = json.Unmarshal(body, &robotRequest)
			response.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(response, `{"id":12,"name":"robot$kubephos-builds+build-1","secret":"s"}`)
		case "DELETE /api/v2.0/robots/12", "DELETE /api/v2.0/projects/kubephos-builds/repositories/autoscalers%2Fexample":
		default:
			http.Error(response, "unexpected", http.StatusTeapot)
		}
	}))
	defer server.Close()
	api := harborAPI{base: server.URL + "/api/v2.0", client: server.Client(), username: "admin", password: "secret"}
	ctx := context.Background()
	if err := api.ensureProject(ctx, buildProject); err != nil {
		t.Fatalf("an existing build project was refused: %v", err)
	}
	created, err := api.createRobot(ctx, buildProject, "build-1")
	if err != nil || created.ID != 12 || created.Secret != "s" {
		t.Fatalf("robot = %+v, %v", created, err)
	}
	permissions, _ := json.Marshal(robotRequest["permissions"])
	if robotRequest["duration"] != float64(1) || string(permissions) != `[{"access":[{"action":"push","resource":"repository"},{"action":"pull","resource":"repository"}],"kind":"project","namespace":"kubephos-builds"}]` {
		t.Fatalf("the build robot may do more than push to the build project: %v", robotRequest)
	}
	if err := api.deleteRobot(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := api.deleteRepository(ctx, buildProject, "autoscalers/example"); err != nil {
		t.Fatal(err)
	}
	if last := requests[len(requests)-1]; last != "DELETE /projects/kubephos-builds/repositories/autoscalers%252Fexample" {
		t.Fatalf("the repository name was not encoded twice: %s", last)
	}
}
