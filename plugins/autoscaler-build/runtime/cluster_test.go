package autoscalerbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

var access = ocibuild.Access{Host: "harbor.example", CABundle: "CA", Username: "robot", Password: "push-secret", Project: "development", Mirrors: []ocibuild.Mirror{
	{Source: "docker.io", Repository: "harbor.example/dockerhub-proxy"},
	{Source: "gcr.io", Repository: "harbor.example/gcr-proxy"},
}}

func TestTheBuildPodPushesToTheRegistryAndPullsThroughItsCaches(t *testing.T) {
	pod := buildPod(access, ocibuild.Source{ContextPath: "autoscaler", Dockerfile: "Dockerfile", Commit: head}, "harbor.example/development/autoscalers/example:git-"+head[:12])
	raw, _ := json.Marshal(pod)
	var value struct {
		Spec struct {
			AutomountServiceAccountToken bool              `json:"automountServiceAccountToken"`
			NodeSelector                 map[string]string `json:"nodeSelector"`
			Containers                   []struct {
				Image     string   `json:"image"`
				Stdin     bool     `json:"stdin"`
				StdinOnce bool     `json:"stdinOnce"`
				Args      []string `json:"args"`
			} `json:"containers"`
		} `json:"spec"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	container := value.Spec.Containers[0]
	if value.Spec.AutomountServiceAccountToken || value.Spec.NodeSelector["kubephos.dev/role"] != "management" || !container.Stdin || !container.StdinOnce || container.Image != kanikoImage {
		t.Fatalf("unexpected build pod %s", raw)
	}
	for _, expected := range []string{
		"--context=tar://stdin",
		"--destination=harbor.example/development/autoscalers/example:git-" + head[:12],
		"--registry-certificate=harbor.example=/kaniko/.docker/ca.crt",
		"--registry-map=index.docker.io=harbor.example/dockerhub-proxy",
		"--registry-map=gcr.io=harbor.example/gcr-proxy",
	} {
		if !slices.Contains(container.Args, expected) {
			t.Fatalf("argument %s is missing: %v", expected, container.Args)
		}
	}
	if strings.Contains(string(raw), "push-secret") {
		t.Fatal("the pod carries the push credential instead of mounting its secret")
	}
}

func TestTheBuildNamespaceHoldsOnlyTheBuildRobotAndReachesNoPrivateNetwork(t *testing.T) {
	robotAccess := access
	robotAccess.Username, robotAccess.Password = "robot$kubephos-builds+build-0123456789", "robot-secret"
	raw, err := buildResources("kubephos-build-0123456789", robotAccess, endpoint{IP: "192.168.175.21", Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	documents := strings.Split(string(raw), "\n---\n")
	if len(documents) != 3 || !strings.Contains(documents[0], `"kind":"Namespace"`) || !strings.Contains(documents[0], `"pod-security.kubernetes.io/enforce":"baseline"`) {
		t.Fatalf("unexpected resources %s", raw)
	}
	var secret struct {
		StringData map[string]string `json:"stringData"`
	}
	if err := json.Unmarshal([]byte(documents[1]), &secret); err != nil {
		t.Fatal(err)
	}
	if secret.StringData["ca.crt"] != "CA" || !strings.Contains(secret.StringData["config.json"], `"harbor.example"`) || strings.Contains(string(raw), "push-secret") {
		t.Fatalf("the build holds another credential than its robot: %v", secret.StringData)
	}
	policy := documents[2]
	for _, expected := range []string{`"kind":"NetworkPolicy"`, `"podSelector":{}`, `"ingress":[]`, `"policyTypes":["Ingress","Egress"]`,
		`"kubernetes.io/metadata.name":"kube-system"`, `"port":53`, `"cidr":"192.168.175.21/32"`, `"port":443`,
		`"cidr":"0.0.0.0/0"`, `"10.0.0.0/8"`, `"172.16.0.0/12"`, `"192.168.0.0/16"`} {
		if !strings.Contains(policy, expected) {
			t.Fatalf("network policy is missing %s: %s", expected, policy)
		}
	}
}

func TestTheRegistryIsReachedByItsAddress(t *testing.T) {
	for address, expected := range map[string]endpoint{
		"https://192.168.175.21":      {IP: "192.168.175.21", Port: 443},
		"https://192.168.175.21:8443": {IP: "192.168.175.21", Port: 8443},
	} {
		value, err := registryAddress(context.Background(), address)
		if err != nil || value != expected {
			t.Fatalf("%s = %+v, %v", address, value, err)
		}
	}
	for _, address := range []string{"http://192.168.175.21", "https://[::1]", "not a url"} {
		if _, err := registryAddress(context.Background(), address); err == nil {
			t.Fatalf("%s was accepted", address)
		}
	}
}

func TestTheBuildContextIsSentWithoutGitMetadata(t *testing.T) {
	root := t.TempDir()
	for path, content := range map[string]string{"Dockerfile": "FROM scratch\n", "app/main.py": "print(1)\n", ".git/config": "[remote]\n"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := contextArchive(root)
	if err != nil {
		t.Fatal(err)
	}
	compressed, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewReader(compressed)
	names := []string{}
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, header.Name)
	}
	slices.Sort(names)
	if strings.Join(names, ",") != "Dockerfile,app,app/main.py" {
		t.Fatalf("archive holds %v", names)
	}
	if _, err := contextArchive(filepath.Join(root, "missing")); err == nil {
		t.Fatal("a missing build context was accepted")
	}
}
