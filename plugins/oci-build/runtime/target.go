package ocibuild

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/plugins"
)

var digestExpression = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var imageTagExpression = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

// Target is the project of the managed registry that receives built images. Other build
// plugins publish through it, so that every image is built on the dedicated rootless
// executor and pushed with the project-scoped credential.
type Target struct {
	endpoint   registryEndpoint
	credential registryCredential
}

// Source is the part of a checked-out repository to build.
type Source struct {
	ContextPath string
	Dockerfile  string
	Commit      string
}

// Image is an image published to a Target, addressed by its digest.
type Image struct {
	Reference  string `json:"reference"`
	Registry   string `json:"registry"`
	Repository string `json:"repository"`
	Tag        string `json:"tag"`
	Digest     string `json:"digest"`
}

// ResolveTarget reads the verified registry-endpoint and registry-credential inputs of a step.
func ResolveTarget(step domain.PlanStep) (Target, error) {
	endpoint, credential, err := resolveRegistry(step)
	if err != nil {
		return Target{}, err
	}
	if err := validateTarget(endpoint, credential); err != nil {
		return Target{}, err
	}
	return Target{endpoint: endpoint, credential: credential}, nil
}

// TargetInputs are the plan inputs that ResolveTarget reads.
func TargetInputs(endpointRef, credentialRef string) []domain.ArtifactInput {
	return []domain.ArtifactInput{
		{Name: "registry-endpoint", Type: "RegistryEndpoint", Version: "v1alpha1", ArtifactID: endpointRef},
		{Name: "registry-credential", Type: "RegistryCredential", Version: "v1alpha1", ArtifactID: credentialRef},
	}
}

// Ready checks the rootless executor and that the push credential can sign in to the registry.
func (t Target) Ready(ctx context.Context) error {
	if _, err := readyExecutor(ctx, t.endpoint); err != nil {
		return err
	}
	return t.CheckAccess(ctx)
}

// CheckAccess checks that the push credential can sign in to the registry.
func (t Target) CheckAccess(ctx context.Context) error {
	if _, err := exec.LookPath("skopeo"); err != nil {
		return errors.New("OCI registry client is unavailable")
	}
	if err := registryPing(ctx, t.endpoint, t.credential); err != nil {
		return err
	}
	files, err := t.signIn(ctx)
	if err != nil {
		return err
	}
	return os.RemoveAll(files.root)
}

// Mirror is a pull-through cache of the registry for an upstream registry.
type Mirror struct {
	// Source is the upstream registry, such as docker.io; Repository is where the
	// registry serves it, such as harbor.example/dockerhub-proxy.
	Source     string
	Repository string
}

// Access is what a builder outside KubePhos, such as a build pod in a cluster, needs to
// push to the project of the registry and pull through its caches.
type Access struct {
	Host     string
	CABundle string
	Username string
	Password string
	Project  string
	Mirrors  []Mirror
}

// Access returns the address, certificate authority, push credential and caches of the target.
func (t Target) Access() Access {
	access := Access{Host: t.endpoint.Spec.Host, CABundle: t.endpoint.Spec.CABundle, Username: t.credential.Spec.Username, Password: t.credential.Spec.Password, Project: t.credential.Spec.Project}
	for _, mirror := range t.endpoint.Spec.Mirrors {
		if mirror.Source != "" && mirror.RewritePrefix != "" {
			access.Mirrors = append(access.Mirrors, Mirror{Source: mirror.Source, Repository: t.endpoint.Spec.Host + "/" + strings.TrimSuffix(mirror.RewritePrefix, "/")})
		}
	}
	return access
}

// URL is the HTTPS address of the registry, without a trailing slash.
func (t Target) URL() string {
	return strings.TrimSuffix(t.endpoint.Spec.URL, "/")
}

// Client returns an HTTPS client that trusts the certificate authority of the registry.
func (t Target) Client() (*http.Client, error) {
	return registryHTTPClient(t.endpoint)
}

// Reference is where an image of the target is pushed by tag.
func (t Target) Reference(imageName, imageTag string) string {
	return t.endpoint.Spec.Host + "/" + t.repository(imageName) + ":" + imageTag
}

// Find returns the image published under the tag, if there is one.
func (t Target) Find(ctx context.Context, imageName, imageTag string) (Image, bool, error) {
	if !imageNameExpression.MatchString(imageName) || !imageTagExpression.MatchString(imageTag) {
		return Image{}, false, errors.New("image name or tag is invalid")
	}
	files, err := t.signIn(ctx)
	if err != nil {
		return Image{}, false, err
	}
	defer os.RemoveAll(files.root)
	repository := t.repository(imageName)
	command := exec.CommandContext(ctx, "skopeo", "inspect", "--authfile", files.authFile, "--cert-dir", files.certDir, "--format", "{{.Digest}}", "docker://"+t.endpoint.Spec.Host+"/"+repository+":"+imageTag)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.ToLower(string(output))
		if strings.Contains(message, "manifest unknown") || strings.Contains(message, "not found") {
			return Image{}, false, nil
		}
		return Image{}, false, commandError("inspect published image", output, err)
	}
	digest := strings.TrimSpace(string(output))
	if !digestExpression.MatchString(digest) {
		return Image{}, false, errors.New("published image returned an invalid digest")
	}
	return t.image(repository, imageTag, digest), true, nil
}

// Publish builds a checked-out repository on the rootless executor and pushes the image.
// It removes the source-control metadata of root before building.
func (t Target) Publish(ctx context.Context, root string, source Source, imageName, imageTag string, log plugins.Logger) (Image, error) {
	if !imageNameExpression.MatchString(imageName) || !imageTagExpression.MatchString(imageTag) {
		return Image{}, errors.New("image name or tag is invalid")
	}
	settings, err := readyExecutor(ctx, t.endpoint)
	if err != nil {
		return Image{}, err
	}
	if err := os.RemoveAll(filepath.Join(root, ".git")); err != nil {
		return Image{}, errors.New("could not remove source-control metadata from the build context")
	}
	contextDirectory, dockerfile, err := buildPaths(root, source.ContextPath, source.Dockerfile)
	if err != nil {
		return Image{}, err
	}
	if err := validateBuildContext(contextDirectory); err != nil {
		return Image{}, err
	}
	dockerConfig, err := os.MkdirTemp("", "kubephos-docker-config-")
	if err != nil {
		return Image{}, err
	}
	repository := t.repository(imageName)
	taggedReference := t.endpoint.Spec.Host + "/" + repository + ":" + imageTag
	defer func() {
		removeLocalImage(settings, dockerConfig, taggedReference)
		os.RemoveAll(dockerConfig)
	}()
	files, err := t.signIn(ctx)
	if err != nil {
		return Image{}, err
	}
	defer os.RemoveAll(files.root)
	if err := log("info", "Building "+taggedReference+" on the dedicated rootless executor"); err != nil {
		return Image{}, err
	}
	if err := runLogged(ctx, dockerArguments(settings, "build", "--pull", "--label", "io.kubephos.source="+source.Commit, "--file", dockerfile, "--tag", taggedReference, contextDirectory), dockerConfig, log); err != nil {
		return Image{}, err
	}
	if err := log("info", "Publishing image to the managed registry"); err != nil {
		return Image{}, err
	}
	archive := filepath.Join(files.root, "image.tar")
	if output, err := exec.CommandContext(ctx, "docker", dockerArguments(settings, "save", "--output", archive, taggedReference)...).CombinedOutput(); err != nil {
		return Image{}, commandError("export built image", output, err)
	}
	if err := runLoggedProgram(ctx, "skopeo", []string{"copy", "--retry-times", "3", "--authfile", files.authFile, "--dest-cert-dir", files.certDir, "docker-archive:" + archive, "docker://" + taggedReference}, nil, log); err != nil {
		return Image{}, err
	}
	digest, err := repositoryDigest(ctx, files, taggedReference)
	if err != nil {
		return Image{}, err
	}
	image := t.image(repository, imageTag, digest)
	if err := log("info", "Published immutable image "+image.Reference); err != nil {
		return Image{}, err
	}
	return image, nil
}

// StagedImage is an image pushed to another project of the registry by a build that may
// not write to the target project, with a credential that can read it.
type StagedImage struct {
	Repository string // host/project/name
	Tag        string
	Username   string
	Password   string
}

// Promote copies a staged image into the target project, under the name and tag, by its
// digest and without changing it: the target project receives exactly what was built.
func (t Target) Promote(ctx context.Context, staged StagedImage, imageName, imageTag string, log plugins.Logger) (Image, error) {
	if !imageNameExpression.MatchString(imageName) || !imageTagExpression.MatchString(imageTag) || !imageTagExpression.MatchString(staged.Tag) {
		return Image{}, errors.New("image name or tag is invalid")
	}
	if !strings.HasPrefix(staged.Repository, t.endpoint.Spec.Host+"/") || strings.HasPrefix(staged.Repository, t.endpoint.Spec.Host+"/"+t.credential.Spec.Project+"/") {
		return Image{}, errors.New("the staged image is not in another project of the registry")
	}
	source, err := prepareRegistryClient(t.endpoint)
	if err != nil {
		return Image{}, err
	}
	defer os.RemoveAll(source.root)
	var reader registryCredential
	reader.Spec.Username, reader.Spec.Password = staged.Username, staged.Password
	if err := registryLogin(ctx, source, t.endpoint, reader); err != nil {
		return Image{}, err
	}
	digest, err := repositoryDigest(ctx, source, staged.Repository+":"+staged.Tag)
	if err != nil {
		return Image{}, err
	}
	destination, err := t.signIn(ctx)
	if err != nil {
		return Image{}, err
	}
	defer os.RemoveAll(destination.root)
	repository := t.repository(imageName)
	reference := t.endpoint.Spec.Host + "/" + repository + ":" + imageTag
	arguments := []string{"copy", "--retry-times", "3", "--preserve-digests",
		"--src-authfile", source.authFile, "--src-cert-dir", source.certDir,
		"--dest-authfile", destination.authFile, "--dest-cert-dir", destination.certDir,
		"docker://" + staged.Repository + "@" + digest, "docker://" + reference}
	if err := runLoggedProgram(ctx, "skopeo", arguments, nil, log); err != nil {
		return Image{}, err
	}
	published, err := repositoryDigest(ctx, destination, reference)
	if err != nil {
		return Image{}, err
	}
	if published != digest {
		return Image{}, errors.New("the published image does not match the built one")
	}
	return t.image(repository, imageTag, digest), nil
}

// Verify checks that the registry serves the image at its digest.
func (t Target) Verify(ctx context.Context, image Image) error {
	if !digestExpression.MatchString(image.Digest) || !strings.HasPrefix(image.Reference, t.endpoint.Spec.Host+"/"+t.credential.Spec.Project+"/") || !strings.HasSuffix(image.Reference, "@"+image.Digest) {
		return errors.New("image is not an immutable reference of the managed registry project")
	}
	files, err := t.signIn(ctx)
	if err != nil {
		return err
	}
	defer os.RemoveAll(files.root)
	digest, err := repositoryDigest(ctx, files, image.Reference)
	if err != nil {
		return err
	}
	if digest != image.Digest {
		return errors.New("registry manifest digest does not match the build result")
	}
	return nil
}

func (t Target) repository(imageName string) string {
	return t.credential.Spec.Project + "/" + imageName
}

func (t Target) image(repository, imageTag, digest string) Image {
	return Image{Reference: t.endpoint.Spec.Host + "/" + repository + "@" + digest, Registry: t.endpoint.Spec.Host, Repository: repository, Tag: imageTag, Digest: digest}
}

func (t Target) signIn(ctx context.Context) (registryClientFiles, error) {
	files, err := prepareRegistryClient(t.endpoint)
	if err != nil {
		return registryClientFiles{}, err
	}
	if err := registryLogin(ctx, files, t.endpoint, t.credential); err != nil {
		os.RemoveAll(files.root)
		return registryClientFiles{}, err
	}
	return files, nil
}

func readyExecutor(ctx context.Context, endpoint registryEndpoint) (dockerSettings, error) {
	settings, runner, err := configuredRunner()
	if err != nil {
		return settings, err
	}
	if err := plugins.ValidateRuntimeImage(runner, endpoint.Spec.Host+"/policy-check@sha256:"+strings.Repeat("0", 64)); err != nil {
		return settings, err
	}
	readyContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return settings, runner.Ready(readyContext)
}
