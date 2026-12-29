package applicationinspector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"kubephos.dev/kubephos/internal/catalog"
)

const helmFormat = "helm"

func supportedPackage(source catalog.Package) bool {
	return source.Type == "git" && (source.Format == manifestRenderer || source.Format == helmFormat)
}

// renderChart renders the chart at the package path of an already fetched
// repository. The entrypoints are values files inside the chart, and the
// descriptor values override them. Nothing is read from a cluster, and the
// chart dependencies must be part of the repository.
func renderChart(ctx context.Context, directory string, descriptor catalog.Descriptor) ([]byte, error) {
	source := descriptor.Spec.Package
	// A sparse checkout downloads the chart files in a single request.
	if source.Path != "." {
		sparse := exec.CommandContext(ctx, "git", "-C", directory, "sparse-checkout", "set", "--stdin")
		sparse.Stdin = strings.NewReader(source.Path + "\n")
		if output, err := sparse.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("read chart %s: %s", source.Path, boundedMessage(output, err))
		}
	}
	// Without symbolic links a chart cannot include files from outside the repository.
	checkout := exec.CommandContext(ctx, "git", "-C", directory, "-c", "core.symlinks=false", "checkout", "--quiet", "FETCH_HEAD")
	if output, err := checkout.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("read chart %s: %s", source.Path, boundedMessage(output, err))
	}
	home, err := os.MkdirTemp("", "kubephos-chart-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(home)
	values, err := json.Marshal(source.Values)
	if err != nil {
		return nil, fmt.Errorf("encode chart values: %w", err)
	}
	valuesPath := filepath.Join(home, "values.json")
	if err := os.WriteFile(valuesPath, values, 0o600); err != nil {
		return nil, err
	}
	chart := filepath.Join(directory, filepath.FromSlash(source.Path))
	arguments := []string{"template", descriptor.Spec.Interface.Group, chart, "--no-hooks"}
	for _, entrypoint := range append([]string{source.Entrypoint}, source.AdditionalEntrypoints...) {
		arguments = append(arguments, "--values", filepath.Join(chart, filepath.FromSlash(entrypoint)))
	}
	arguments = append(arguments, "--values", valuesPath)
	command := exec.CommandContext(ctx, "helm", arguments...)
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
	var manifest, problems bytes.Buffer
	command.Stdout, command.Stderr = &manifest, &problems
	if err := command.Run(); err != nil {
		return nil, fmt.Errorf("render chart %s: %s", source.Path, boundedMessage(problems.Bytes(), err))
	}
	if manifest.Len() > maxManifestBytes {
		return nil, fmt.Errorf("manifest exceeds %d bytes", maxManifestBytes)
	}
	return manifest.Bytes(), nil
}
