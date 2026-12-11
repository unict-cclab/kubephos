package autoscalerbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/gitsource"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"kubephos.dev/kubephos/internal/plugins"
	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

const (
	// kanikoImage builds a Dockerfile without privileges or a container runtime. Clusters
	// pull it through the Harbor proxy, like every public image.
	kanikoImage = "gcr.io/kaniko-project/executor:v1.24.0"
	// The build waits this long for its pod and the build itself.
	podStartTimeout = "10m"
	buildTimeout    = 45 * time.Minute
	// The build context sent to the pod, compressed, and its files.
	contextByteLimit = 512 << 20
	contextFileLimit = 100000
	// buildLogLines is how much of the build output the run log keeps.
	buildLogLines = 400
)

// clusterBuilder builds in a temporary namespace of the cluster of the run: KubePhos sends
// the checked-out code to a Kaniko pod, which builds it and pushes the image to the build
// project of the managed registry, with a robot created for that build alone. The code of
// the Dockerfile runs in that pod, so the pod reaches only the DNS, the registry and the
// Internet: not the cluster, nor the private networks around it. KubePhos then copies the
// image, by its digest, into the project the clusters pull from. The namespace, the pod,
// the robot and the staged image are removed after the build.
type clusterBuilder struct{}

type clusterConnection struct {
	Spec struct {
		Kubeconfig string `json:"kubeconfig"`
	} `json:"spec"`
}

func (clusterBuilder) Ready(ctx context.Context, step domain.PlanStep) error {
	cluster, target, err := resolveBuild(step)
	if err != nil {
		return err
	}
	if output, err := kubeconfigutil.RunKubectl(ctx, cluster.Spec.Kubeconfig, nil, "get", "--raw=/readyz"); err != nil {
		return fmt.Errorf("the Kubernetes API is not ready: %s", strings.TrimSpace(string(output)))
	}
	api, err := newHarborAPI(step, target)
	if err != nil {
		return err
	}
	if err := api.call(ctx, http.MethodGet, "/users/current", nil, nil, http.StatusOK); err != nil {
		return fmt.Errorf("the management credential cannot sign in to the registry: %w", err)
	}
	return target.CheckAccess(ctx)
}

func (clusterBuilder) Find(ctx context.Context, step domain.PlanStep, name, tag string) (ocibuild.Image, bool, error) {
	target, err := ocibuild.ResolveTarget(step)
	if err != nil {
		return ocibuild.Image{}, false, err
	}
	return target.Find(ctx, name, tag)
}

func (clusterBuilder) Publish(ctx context.Context, step domain.PlanStep, root string, source ocibuild.Source, name, tag string, log plugins.Logger) (ocibuild.Image, error) {
	cluster, target, err := resolveBuild(step)
	if err != nil {
		return ocibuild.Image{}, err
	}
	api, err := newHarborAPI(step, target)
	if err != nil {
		return ocibuild.Image{}, err
	}
	registry, err := registryAddress(ctx, target.URL())
	if err != nil {
		return ocibuild.Image{}, err
	}
	archive, err := contextArchive(filepath.Join(root, filepath.FromSlash(source.ContextPath)))
	if err != nil {
		return ocibuild.Image{}, err
	}
	random := make([]byte, 5)
	if _, err := rand.Read(random); err != nil {
		return ocibuild.Image{}, err
	}
	suffix := hex.EncodeToString(random)
	if err := api.ensureProject(ctx, buildProject); err != nil {
		return ocibuild.Image{}, err
	}
	builder, err := api.createRobot(ctx, buildProject, "build-"+suffix)
	if err != nil {
		return ocibuild.Image{}, err
	}
	defer func() {
		// The build may have been canceled: the robot and the staged image go anyway.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if err := api.deleteRobot(cleanup, builder.ID); err != nil {
			_ = log("warning", "The build robot of the registry was not removed: "+err.Error())
		}
		if err := api.deleteRepository(cleanup, buildProject, name); err != nil {
			_ = log("warning", "The staged image was not removed from the registry: "+err.Error())
		}
	}()
	namespace := "kubephos-build-" + suffix
	access := target.Access()
	access.Username, access.Password = builder.Name, builder.Secret
	resources, err := buildResources(namespace, access, registry)
	if err != nil {
		return ocibuild.Image{}, err
	}
	defer removeNamespace(cluster, namespace, log)
	if output, err := kubeconfigutil.RunKubectl(ctx, cluster.Spec.Kubeconfig, resources, "apply", "-f", "-"); err != nil {
		return ocibuild.Image{}, fmt.Errorf("prepare the build namespace: %s", strings.TrimSpace(string(output)))
	}
	staged := ocibuild.StagedImage{Repository: access.Host + "/" + buildProject + "/" + name, Tag: tag, Username: builder.Name, Password: builder.Secret}
	overrides, err := json.Marshal(buildPod(access, source, staged.Repository+":"+tag))
	if err != nil {
		return ocibuild.Image{}, err
	}
	_ = log("info", fmt.Sprintf("Building %s in a temporary pod of the cluster from %d KiB of code; this takes a few minutes", name+":"+tag, len(archive)>>10))
	buildContext, cancel := context.WithTimeout(ctx, buildTimeout)
	defer cancel()
	output, err := kubeconfigutil.RunKubectl(buildContext, cluster.Spec.Kubeconfig, archive, "run", "kaniko", "--namespace", namespace, "--image", kanikoImage, "--restart=Never", "--rm", "--stdin", "--quiet", "--pod-running-timeout="+podStartTimeout, "--overrides", string(overrides))
	lines := lastLines(string(output), buildLogLines)
	for _, line := range lines {
		_ = log("info", line)
	}
	if err != nil {
		reason := "see the build output above"
		if len(lines) > 0 {
			reason = lines[len(lines)-1]
		}
		return ocibuild.Image{}, fmt.Errorf("the image build failed: %s", reason)
	}
	image, err := target.Promote(ctx, staged, name, tag, log)
	if err != nil {
		return ocibuild.Image{}, fmt.Errorf("publish the built image: %w", err)
	}
	_ = log("info", "Published "+image.Reference)
	return image, nil
}

func (clusterBuilder) Verify(ctx context.Context, step domain.PlanStep, image ocibuild.Image) error {
	target, err := ocibuild.ResolveTarget(step)
	if err != nil {
		return err
	}
	return target.Verify(ctx, image)
}

func (clusterBuilder) Repository(repository gitsource.Repository) source {
	return repository
}

func resolveBuild(step domain.PlanStep) (clusterConnection, ocibuild.Target, error) {
	var cluster clusterConnection
	artifact, ok := step.ResolvedInputs["cluster-connection"]
	if !ok || json.Unmarshal(artifact.Value, &cluster) != nil || cluster.Spec.Kubeconfig == "" {
		return cluster, ocibuild.Target{}, errors.New("verified cluster-connection artifact is unavailable")
	}
	target, err := ocibuild.ResolveTarget(step)
	return cluster, target, err
}

// buildResources are the namespace of one build, the secret its pod pushes with (the
// credential of the build robot and the certificate authority of the managed registry) and
// the network policy that confines the pod.
func buildResources(namespace string, access ocibuild.Access, registry endpoint) ([]byte, error) {
	auth := base64.StdEncoding.EncodeToString([]byte(access.Username + ":" + access.Password))
	config, err := json.Marshal(map[string]any{"auths": map[string]any{access.Host: map[string]string{"auth": auth}}})
	if err != nil {
		return nil, err
	}
	labels := map[string]string{"app.kubernetes.io/managed-by": "kubephos", "app.kubernetes.io/name": "kubephos-build"}
	objects := []map[string]any{
		{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": namespace, "labels": map[string]string{
			"app.kubernetes.io/managed-by": "kubephos", "app.kubernetes.io/name": "kubephos-build",
			"pod-security.kubernetes.io/enforce": "baseline", "istio.io/dataplane-mode": "none",
		}}},
		{"apiVersion": "v1", "kind": "Secret", "type": "Opaque", "metadata": map[string]any{"name": "registry", "namespace": namespace, "labels": labels},
			"stringData": map[string]string{"config.json": string(config), "ca.crt": access.CABundle}},
		{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": map[string]any{"name": "build", "namespace": namespace, "labels": labels},
			"spec": buildNetworkPolicy(registry)},
	}
	parts := make([]string, len(objects))
	for index, object := range objects {
		value, err := json.Marshal(object)
		if err != nil {
			return nil, err
		}
		parts[index] = string(value)
	}
	return []byte(strings.Join(parts, "\n---\n")), nil
}

// buildPod is the Kaniko pod of a build. It reads the code from its standard input, runs
// on the management nodes, outside the service mesh, without privileges or a service
// account token, and pulls base images through the caches of the managed registry.
func buildPod(access ocibuild.Access, source ocibuild.Source, destination string) map[string]any {
	args := []string{
		"--context=tar://stdin",
		"--dockerfile=" + source.Dockerfile,
		"--destination=" + destination,
		"--label=io.kubephos.source=" + source.Commit,
		"--registry-certificate=" + access.Host + "=/kaniko/.docker/ca.crt",
		"--push-retry=3",
		"--verbosity=info",
	}
	for _, mirror := range access.Mirrors {
		upstream := mirror.Source
		if upstream == "docker.io" {
			upstream = "index.docker.io"
		}
		args = append(args, "--registry-map="+upstream+"="+mirror.Repository)
	}
	return map[string]any{
		"apiVersion": "v1",
		"metadata": map[string]any{
			"labels":      map[string]string{"app.kubernetes.io/managed-by": "kubephos", "app.kubernetes.io/name": "kubephos-build", "istio.io/dataplane-mode": "none"},
			"annotations": map[string]string{"sidecar.istio.io/inject": "false"},
		},
		"spec": map[string]any{
			"restartPolicy":                "Never",
			"automountServiceAccountToken": false,
			"enableServiceLinks":           false,
			"nodeSelector":                 map[string]string{"kubephos.dev/role": "management"},
			"containers": []map[string]any{{
				"name": "kaniko", "image": kanikoImage, "stdin": true, "stdinOnce": true, "args": args,
				"securityContext": map[string]any{"allowPrivilegeEscalation": false, "seccompProfile": map[string]string{"type": "RuntimeDefault"}},
				"resources": map[string]any{
					"requests": map[string]string{"cpu": "250m", "memory": "512Mi"},
					"limits":   map[string]string{"cpu": "2", "memory": "4Gi"},
				},
				"volumeMounts": []map[string]any{{"name": "registry", "mountPath": "/kaniko/.docker", "readOnly": true}},
			}},
			"volumes": []map[string]any{{"name": "registry", "secret": map[string]any{"secretName": "registry"}}},
		},
	}
}

// contextArchive packs the build context as the gzip-compressed tar Kaniko reads from its
// standard input, without the Git metadata.
func contextArchive(directory string) ([]byte, error) {
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() {
		return nil, errors.New("the build context of the descriptor is not a folder of the repository")
	}
	buffer := &bytes.Buffer{}
	compressed := gzip.NewWriter(buffer)
	archive := tar.NewWriter(compressed)
	files := 0
	err = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(directory, path)
		if err != nil || relative == "." {
			return err
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if files++; files > contextFileLimit {
			return errors.New("the build context has too many files")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(path); err != nil {
				return err
			}
		} else if !info.Mode().IsRegular() && !info.IsDir() {
			return nil
		}
		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(relative)
		header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
		if err := archive.WriteHeader(header); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			_, err = io.Copy(archive, file)
			file.Close()
			if err != nil {
				return err
			}
		}
		if buffer.Len() > contextByteLimit {
			return errors.New("the build context exceeds 512 MiB once compressed")
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("pack the build context: %w", err)
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	if err := compressed.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// removeNamespace deletes the namespace of a build, with its pod and credential, even when
// the run was canceled.
func removeNamespace(cluster clusterConnection, namespace string, log plugins.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if output, err := kubeconfigutil.RunKubectl(ctx, cluster.Spec.Kubeconfig, nil, "delete", "namespace", namespace, "--ignore-not-found", "--wait=false"); err != nil {
		_ = log("warning", "Could not remove the build namespace "+namespace+": "+strings.TrimSpace(string(output)))
	}
}

func lastLines(text string, limit int) []string {
	lines := []string{}
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if line = strings.TrimRight(line, "\r"); strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) > limit {
		lines = lines[len(lines)-limit:]
	}
	return lines
}

// privateNetworks are the address ranges a build may not reach: the cluster, the machines
// around it and the local networks. Public addresses stay reachable, for the packages a
// Dockerfile downloads.
var privateNetworks = []string{"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4"}

// endpoint is an address and port the build pod may reach.
type endpoint struct {
	IP   string
	Port int
}

// buildNetworkPolicy lets nothing reach the build pod, and the pod reach the cluster DNS,
// the managed registry and public addresses only.
func buildNetworkPolicy(registry endpoint) map[string]any {
	return map[string]any{
		"podSelector": map[string]any{}, "policyTypes": []string{"Ingress", "Egress"}, "ingress": []any{},
		"egress": []map[string]any{
			{"to": []map[string]any{{"namespaceSelector": map[string]any{"matchLabels": map[string]string{"kubernetes.io/metadata.name": "kube-system"}}}},
				"ports": []map[string]any{{"protocol": "UDP", "port": 53}, {"protocol": "TCP", "port": 53}}},
			{"to": []map[string]any{{"ipBlock": map[string]string{"cidr": registry.IP + "/32"}}},
				"ports": []map[string]any{{"protocol": "TCP", "port": registry.Port}}},
			{"to": []map[string]any{{"ipBlock": map[string]any{"cidr": "0.0.0.0/0", "except": privateNetworks}}}},
		},
	}
}

// registryAddress is the IPv4 address and port of the managed registry, from its URL.
func registryAddress(ctx context.Context, address string) (endpoint, error) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return endpoint{}, errors.New("the address of the managed registry is invalid")
	}
	port := 443
	if parsed.Port() != "" {
		if port, err = strconv.Atoi(parsed.Port()); err != nil {
			return endpoint{}, errors.New("the port of the managed registry is invalid")
		}
	}
	ip := net.ParseIP(parsed.Hostname())
	if ip == nil {
		addresses, err := net.DefaultResolver.LookupIP(ctx, "ip4", parsed.Hostname())
		if err != nil || len(addresses) == 0 {
			return endpoint{}, fmt.Errorf("the managed registry %s cannot be resolved", parsed.Hostname())
		}
		ip = addresses[0]
	}
	if ip.To4() == nil {
		return endpoint{}, errors.New("the managed registry needs an IPv4 address")
	}
	return endpoint{IP: ip.To4().String(), Port: port}, nil
}
