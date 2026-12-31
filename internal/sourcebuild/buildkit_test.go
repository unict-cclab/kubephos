package sourcebuild

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

const head = "0123456789abcdef0123456789abcdef01234567"

type podValue struct {
	Spec struct {
		AutomountServiceAccountToken bool              `json:"automountServiceAccountToken"`
		ActiveDeadlineSeconds        int64             `json:"activeDeadlineSeconds"`
		RuntimeClassName             string            `json:"runtimeClassName"`
		NodeSelector                 map[string]string `json:"nodeSelector"`
		Containers                   []struct {
			Image           string              `json:"image"`
			Stdin           bool                `json:"stdin"`
			StdinOnce       bool                `json:"stdinOnce"`
			Command         []string            `json:"command"`
			Env             []map[string]string `json:"env"`
			SecurityContext struct {
				RunAsUser       int               `json:"runAsUser"`
				RunAsNonRoot    bool              `json:"runAsNonRoot"`
				Privileged      bool              `json:"privileged"`
				SeccompProfile  map[string]string `json:"seccompProfile"`
				AppArmorProfile map[string]string `json:"appArmorProfile"`
			} `json:"securityContext"`
		} `json:"containers"`
	} `json:"spec"`
}

func decodePod(t *testing.T, pod map[string]any) (podValue, string) {
	t.Helper()
	raw, _ := json.Marshal(pod)
	var value podValue
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	return value, string(raw)
}

func TestTheBuildPodBuildsRootlessOnThePreparedManagementNodes(t *testing.T) {
	destination := "harbor.example/kubephos-builds/autoscalers/example:git-" + head[:12]
	value, raw := decodePod(t, buildPod(ocibuild.Source{ContextPath: "autoscaler", Dockerfile: "Dockerfile", Commit: head}, destination, []string{"management-1"}))
	container := value.Spec.Containers[0]
	if value.Spec.AutomountServiceAccountToken || value.Spec.NodeSelector["kubephos.dev/role"] != "management" || value.Spec.NodeSelector["kubephos.dev/image-builds"] != "gvisor" || value.Spec.RuntimeClassName != buildRuntimeClass ||
		!container.Stdin || !container.StdinOnce || container.Image != buildkitImage || !strings.Contains(buildkitImage, "-rootless@sha256:") {
		t.Fatalf("unexpected build pod %s", raw)
	}
	if value.Spec.ActiveDeadlineSeconds <= 0 || value.Spec.ActiveDeadlineSeconds > int64(buildTimeout.Seconds())+600 {
		t.Fatalf("the build pod may outlive its build: %s", raw)
	}
	if !strings.Contains(raw, `"matchFields":[{"key":"metadata.name","operator":"In","values":["management-1"]}]`) {
		t.Fatalf("the build pod may run on a node without gVisor: %s", raw)
	}
	security := container.SecurityContext
	if security.RunAsUser != buildkitUser || !security.RunAsNonRoot || security.Privileged ||
		security.AppArmorProfile["type"] != "Localhost" || security.AppArmorProfile["localhostProfile"] != buildProfile {
		t.Fatalf("the build pod is not confined to its unprivileged user and profile: %s", raw)
	}
	for _, expected := range []string{
		"--frontend=dockerfile.v0", "context=/tmp/context", "dockerfile=/tmp/context", "filename=Dockerfile",
		"label:io.kubephos.source=" + head, "type=image,name=" + destination + ",push=true",
	} {
		if !slices.Contains(container.Command, expected) {
			t.Fatalf("argument %s is missing: %v", expected, container.Command)
		}
	}
	env := map[string]string{}
	for _, variable := range container.Env {
		env[variable["name"]] = variable["value"]
	}
	if env["BUILDKITD_FLAGS"] != "--oci-worker-no-process-sandbox --config="+buildSecretPath+"/buildkitd.toml" || env["DOCKER_CONFIG"] != buildSecretPath {
		t.Fatalf("BuildKit does not read its configuration and credential from the secret: %v", container.Env)
	}
	if strings.Contains(raw, "push-secret") {
		t.Fatal("the pod carries the push credential instead of mounting its secret")
	}
}

func TestADockerfileInAFolderIsReadFromThatFolderOfTheContext(t *testing.T) {
	value, _ := decodePod(t, buildPod(ocibuild.Source{ContextPath: ".", Dockerfile: "docker/build.Dockerfile", Commit: head}, "harbor.example/p/i:t", []string{"management-1"}))
	command := value.Spec.Containers[0].Command
	if !slices.Contains(command, "dockerfile=/tmp/context/docker") || !slices.Contains(command, "filename=build.Dockerfile") {
		t.Fatalf("unexpected Dockerfile arguments %v", command)
	}
}

func TestBuildKitPullsPublicImagesThroughTheRegistryCaches(t *testing.T) {
	config := buildkitConfig(access)
	expected := "[registry.\"docker.io\"]\n  mirrors = [\"harbor.example/dockerhub-proxy\"]\n[registry.\"gcr.io\"]\n  mirrors = [\"harbor.example/gcr-proxy\"]\n"
	if config != expected {
		t.Fatalf("buildkitd.toml =\n%s", config)
	}
}
