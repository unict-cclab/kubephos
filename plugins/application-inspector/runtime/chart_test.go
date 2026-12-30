package applicationinspector

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/catalog"
)

func chartRepository(t *testing.T, prepare func(chart string)) (string, string) {
	t.Helper()
	for _, tool := range []string{"git", "helm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	directory := t.TempDir()
	chart := filepath.Join(directory, "charts", "demo")
	if err := os.MkdirAll(filepath.Join(chart, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"Chart.yaml":            "apiVersion: v2\nname: demo\nversion: 0.1.0\n",
		"values.yaml":           "image: demo:latest\nreplicas: 1\n",
		"templates/config.yaml": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: demo}\ndata:\n  image: {{ .Values.image }}\n  replicas: {{ .Values.replicas | quote }}\n  file: {{ .Files.Get \"note.txt\" | quote }}\n",
		"templates/hook.yaml":   "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: hook\n  annotations: {helm.sh/hook: post-install}\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(chart, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	prepare(chart)
	git := func(arguments ...string) string {
		command := exec.Command("git", append([]string{"-C", directory, "-c", "user.name=test", "-c", "user.email=test@example.com"}, arguments...)...)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", arguments, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git("init", "--quiet")
	git("add", ".")
	git("commit", "--quiet", "-m", "chart")
	return "file://" + directory, git("rev-parse", "HEAD")
}

func chartDescriptor(repository, revision string) catalog.Descriptor {
	var descriptor catalog.Descriptor
	descriptor.Spec.Interface.Group = "demo"
	descriptor.Spec.Package = catalog.Package{Type: "git", Format: helmFormat, Repository: repository, Revision: revision, Path: "charts/demo", Entrypoint: "values.yaml"}
	return descriptor
}

func TestFetchPackageRendersChartWithDescriptorValues(t *testing.T) {
	descriptor := chartDescriptor(chartRepository(t, func(string) {}))
	content, err := fetchPackage(context.Background(), descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if manifest := string(content.Manifest); !strings.Contains(manifest, "image: demo:latest") || strings.Contains(manifest, "name: hook") {
		t.Fatalf("unexpected chart defaults: %s", manifest)
	}
	descriptor.Spec.Package.Values = map[string]any{"image": "demo:1.2.3"}
	content, err = fetchPackage(context.Background(), descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if manifest := string(content.Manifest); !strings.Contains(manifest, "image: demo:1.2.3") || !strings.Contains(manifest, `replicas: "1"`) {
		t.Fatalf("descriptor values were not applied: %s", manifest)
	}
}

func TestFetchPackageKeepsChartInsideRepository(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("outside-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	descriptor := chartDescriptor(chartRepository(t, func(chart string) {
		if err := os.Symlink(secret, filepath.Join(chart, "note.txt")); err != nil {
			t.Fatal(err)
		}
	}))
	content, err := fetchPackage(context.Background(), descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(content.Manifest), "outside-content") {
		t.Fatal("the chart read a file outside the repository")
	}
}

func TestFetchPackageJoinsPlainManifests(t *testing.T) {
	descriptor := chartDescriptor(chartRepository(t, func(string) {}))
	source := &descriptor.Spec.Package
	source.Format, source.Entrypoint, source.AdditionalEntrypoints = manifestRenderer, "Chart.yaml", []string{"values.yaml"}
	content, err := fetchPackage(context.Background(), descriptor)
	if err != nil {
		t.Fatal(err)
	}
	if manifest := string(content.Manifest); !strings.Contains(manifest, "name: demo") || !strings.Contains(manifest, "image: demo:latest") || !strings.Contains(manifest, "---") {
		t.Fatalf("unexpected joined manifest: %s", manifest)
	}
}
