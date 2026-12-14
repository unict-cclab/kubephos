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

func TestEachBuildHasItsOwnProjectAndRobotAndRemovesThem(t *testing.T) {
	const project = "kubephos-build-0123456789"
	requests := []string{}
	var robotRequest, projectRequest map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests = append(requests, request.Method+" "+strings.TrimPrefix(request.RequestURI, "/api/v2.0"))
		body, _ := io.ReadAll(request.Body)
		switch request.Method + " " + request.URL.Path {
		case "POST /api/v2.0/projects":
			_ = json.Unmarshal(body, &projectRequest)
			response.WriteHeader(http.StatusCreated)
		case "POST /api/v2.0/robots":
			_ = json.Unmarshal(body, &robotRequest)
			response.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(response, `{"id":12,"name":"robot$kubephos-build-0123456789+build-1","secret":"s"}`)
		case "DELETE /api/v2.0/robots/12", "DELETE /api/v2.0/projects/" + project + "/repositories/autoscalers%2Fexample", "DELETE /api/v2.0/projects/" + project:
		default:
			http.Error(response, "unexpected", http.StatusTeapot)
		}
	}))
	defer server.Close()
	api := harborAPI{base: server.URL + "/api/v2.0", client: server.Client(), username: "admin", password: "secret"}
	ctx := context.Background()
	if err := api.createProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	if projectRequest["project_name"] != project || projectRequest["metadata"].(map[string]any)["public"] != "false" || projectRequest["storage_limit"] != float64(10<<30) {
		t.Fatalf("the build project is not private, or not bounded to 10 GiB: %v", projectRequest)
	}
	created, err := api.createRobot(ctx, project, "build-1")
	if err != nil || created.ID != 12 || created.Secret != "s" {
		t.Fatalf("robot = %+v, %v", created, err)
	}
	permissions, _ := json.Marshal(robotRequest["permissions"])
	if robotRequest["duration"] != float64(1) || string(permissions) != `[{"access":[{"action":"push","resource":"repository"},{"action":"pull","resource":"repository"}],"kind":"project","namespace":"`+project+`"}]` {
		t.Fatalf("the build robot may do more than push to its own project: %v", robotRequest)
	}
	for _, step := range []error{api.deleteRobot(ctx, created.ID), api.deleteRepository(ctx, project, "autoscalers/example"), api.deleteProject(ctx, project)} {
		if step != nil {
			t.Fatal(step)
		}
	}
	if repository := requests[len(requests)-2]; repository != "DELETE /projects/"+project+"/repositories/autoscalers%252Fexample" {
		t.Fatalf("the repository name was not encoded twice: %s", repository)
	}
}

func TestABuildNeverSharesAProjectThatAlreadyExists(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusConflict)
	}))
	defer server.Close()
	api := harborAPI{base: server.URL + "/api/v2.0", client: server.Client(), username: "admin", password: "secret"}
	if err := api.createProject(context.Background(), "kubephos-build-0123456789"); err == nil {
		t.Fatal("an existing project was reused for a build")
	}
}
