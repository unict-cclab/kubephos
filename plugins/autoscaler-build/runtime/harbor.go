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

// robot is a robot account of the registry, created for one build.
type robot struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

// harborAPI calls the Harbor API with the management identity of the registry.
type harborAPI struct {
	base     string
	client   *http.Client
	username string
	password string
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

// buildProjectQuota bounds what one build may push to the registry: 10 GiB.
const buildProjectQuota = int64(10) << 30

// createProject creates the private project of one build. Each build has its own: its
// robot can neither read the code other builds stage nor replace their images, and only
// KubePhos copies an image from there into the project the clusters pull from.
func (api harborAPI) createProject(ctx context.Context, project string) error {
	request := map[string]any{"project_name": project, "metadata": map[string]string{"public": "false"}, "storage_limit": buildProjectQuota}
	return api.call(ctx, http.MethodPost, "/projects", request, nil, http.StatusCreated)
}

// deleteProject deletes the empty project of a build.
func (api harborAPI) deleteProject(ctx context.Context, project string) error {
	return api.call(ctx, http.MethodDelete, "/projects/"+url.PathEscape(project), nil, nil, http.StatusOK, http.StatusNotFound)
}

// createRobot creates a robot that may only push to and pull from the project, for a day
// at most: the build deletes it as soon as it ends.
func (api harborAPI) createRobot(ctx context.Context, project, name string) (robot, error) {
	request := map[string]any{
		"name": name, "description": "KubePhos build of one autoscaler image", "level": "project", "duration": 1,
		"permissions": []map[string]any{{"kind": "project", "namespace": project, "access": []map[string]string{
			{"resource": "repository", "action": "push"}, {"resource": "repository", "action": "pull"},
		}}},
	}
	var created robot
	if err := api.call(ctx, http.MethodPost, "/robots", request, &created, http.StatusCreated); err != nil {
		return robot{}, err
	}
	if created.ID <= 0 || created.Name == "" || created.Secret == "" {
		return robot{}, errors.New("the registry did not return the build robot")
	}
	return created, nil
}

func (api harborAPI) deleteRobot(ctx context.Context, id int64) error {
	return api.call(ctx, http.MethodDelete, "/robots/"+strconv.FormatInt(id, 10), nil, nil, http.StatusOK, http.StatusNotFound)
}

// deleteRepository deletes a repository of the project with its images. Harbor reads the
// repository name encoded twice, since it holds slashes.
func (api harborAPI) deleteRepository(ctx context.Context, project, repository string) error {
	path := "/projects/" + url.PathEscape(project) + "/repositories/" + url.PathEscape(url.PathEscape(repository))
	return api.call(ctx, http.MethodDelete, path, nil, nil, http.StatusOK, http.StatusNotFound)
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
		if out != nil && status < 300 && len(bytes.TrimSpace(answer)) > 0 {
			if err := json.Unmarshal(answer, out); err != nil {
				return fmt.Errorf("Harbor %s %s returned invalid JSON", method, path)
			}
		}
		return nil
	}
	return fmt.Errorf("Harbor %s %s returned %s", method, path, response.Status)
}
