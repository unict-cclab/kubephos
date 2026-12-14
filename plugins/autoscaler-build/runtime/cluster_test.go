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

func TestTheBuildNamespaceHoldsOnlyTheBuildRobotAndReachesNoPrivateNetwork(t *testing.T) {
	robotAccess := access
	robotAccess.Username, robotAccess.Password = "robot$kubephos-builds+build-0123456789", "robot-secret"
	raw, err := buildResources("kubephos-build-0123456789", robotAccess, endpoint{IP: "192.168.175.21", Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	documents := strings.Split(string(raw), "\n---\n")
	if len(documents) != 4 || !strings.Contains(documents[0], `"kind":"Namespace"`) || !strings.Contains(documents[0], `"pod-security.kubernetes.io/enforce":"privileged"`) ||
		!strings.Contains(documents[1], `"kind":"RuntimeClass"`) || !strings.Contains(documents[1], `"handler":"runsc"`) {
		t.Fatalf("unexpected resources %s", raw)
	}
	var secret struct {
		StringData map[string]string `json:"stringData"`
	}
	if err := json.Unmarshal([]byte(documents[2]), &secret); err != nil {
		t.Fatal(err)
	}
	if secret.StringData["ca.crt"] != "CA" || !strings.Contains(secret.StringData["config.json"], `"harbor.example"`) || secret.StringData["buildkitd.toml"] != buildkitConfig(robotAccess) || strings.Contains(string(raw), "push-secret") {
		t.Fatalf("the build holds another credential than its robot: %v", secret.StringData)
	}
	policy := documents[3]
	for _, expected := range []string{`"kind":"NetworkPolicy"`, `"podSelector":{}`, `"ingress":[]`, `"policyTypes":["Ingress","Egress"]`,
		`"kubernetes.io/metadata.name":"kube-system"`, `"port":53`, `"cidr":"192.168.175.21/32"`, `"port":443`,
		`"cidr":"0.0.0.0/0"`, `"10.0.0.0/8"`, `"172.16.0.0/12"`, `"192.168.0.0/16"`, `{"ports":[{"port":80,"protocol":"TCP"},{"port":443,"protocol":"TCP"}],"to":[{"ipBlock":{"cidr":"0.0.0.0/0","except":`} {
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

func TestTheBuildContextAndDockerfileStayInsideTheRepository(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for name, content := range map[string]string{"autoscaler/Dockerfile": "FROM scratch\n", "autoscaler/docker/build.Dockerfile": "FROM scratch\n", "secret.Dockerfile": "FROM scratch\n"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"server": outside, "autoscaler/escape": outside, "autoscaler/linked.Dockerfile": filepath.Join(root, "secret.Dockerfile")} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	for _, accepted := range []ocibuild.Source{{ContextPath: "autoscaler", Dockerfile: "Dockerfile"}, {ContextPath: "autoscaler", Dockerfile: "docker/build.Dockerfile"}, {ContextPath: ".", Dockerfile: "autoscaler/Dockerfile"}} {
		if directory, err := buildContext(root, accepted); err != nil || !strings.HasPrefix(directory, root) {
			t.Fatalf("%+v: %s, %v", accepted, directory, err)
		}
	}
	// A folder or a Dockerfile that is a symbolic link could reach the files of the server.
	for _, refused := range []ocibuild.Source{
		{ContextPath: "server", Dockerfile: "Dockerfile"},
		{ContextPath: "autoscaler/escape", Dockerfile: "Dockerfile"},
		{ContextPath: "autoscaler", Dockerfile: "escape/Dockerfile"},
		{ContextPath: "autoscaler", Dockerfile: "linked.Dockerfile"},
		{ContextPath: "autoscaler", Dockerfile: "missing"},
		{ContextPath: "autoscaler", Dockerfile: "docker"},
	} {
		if _, err := buildContext(root, refused); err == nil {
			t.Fatalf("%+v was accepted", refused)
		}
	}
}
