package autoscalerbuild

import (
	"path"
	"strconv"
	"strings"
	"time"

	ocibuild "kubephos.dev/kubephos/plugins/oci-build/runtime"
)

// The image is built by BuildKit, the maintained builder of Docker, in its rootless mode:
// the build runs as an unprivileged user, inside a user namespace RootlessKit creates, and
// in gVisor: what the code of a repository asks of the kernel is answered by the kernel
// gVisor implements, never by the kernel of the node.
const (
	// buildkitImage is pulled through the Harbor proxy, like every public image, by its
	// digest: a tag moved on Docker Hub cannot change what builds the images.
	buildkitImage = "moby/buildkit:v0.35.2-rootless@sha256:0d706fe3ed5604c894881c3c2b15a15f786f90520c3e40d3954b93c03db52585"
	// buildkitUser is the user the rootless image runs as; another one needs another image.
	buildkitUser = 1000
	// buildProfile is the AppArmor profile the K3s plugin loads on the management nodes: it
	// lets the build create its user namespace, which Ubuntu 24.04 otherwise forbids.
	buildProfile = "kubephos-buildkit"
	// buildNodeSelector chooses the management nodes prepared for these builds, with gVisor.
	buildNodeSelector = "kubephos.dev/role=management,kubephos.dev/image-builds=gvisor"
	// buildRuntimeClass runs the build pod with runsc, the runtime of gVisor.
	buildRuntimeClass = "kubephos-gvisor"
	// buildSecretPath is where the pod reads its push credential, the certificate authority
	// of the registry and the BuildKit configuration.
	buildSecretPath = "/etc/kubephos/build"
	// buildStateLimit bounds the layers and caches a build keeps on the node, and
	// buildDiskLimit everything the pod writes, the code it receives included.
	buildStateLimit = "20Gi"
	buildDiskLimit  = "24Gi"
	// buildDeadlineSeconds stops the pod even if KubePhos could not remove it: a build
	// never outlives its timeout by more than a few minutes.
	buildDeadlineSeconds = int64(buildTimeout/time.Second) + 300
)

// buildScript unpacks the code from standard input, trusts the managed registry besides
// the public authorities, and runs BuildKit with its arguments. BuildKit starts its daemon
// for this build alone and stops it when the build ends.
const buildScript = `set -eu
mkdir /tmp/context
tar -xzf - -C /tmp/context
cat /etc/ssl/certs/ca-certificates.crt ` + buildSecretPath + `/ca.crt > /tmp/certificates.pem 2>/dev/null || cp ` + buildSecretPath + `/ca.crt /tmp/certificates.pem
export SSL_CERT_FILE=/tmp/certificates.pem
exec buildctl-daemonless.sh "$@"`

// buildPod is the BuildKit pod of a build. It reads the code from its standard input, runs
// on the prepared management nodes, outside the service mesh, as an unprivileged user and
// without a service account token, and pulls base images through the caches of the
// managed registry. The RUN steps of the Dockerfile share the pod with the BuildKit daemon,
// since Kubernetes cannot give them a process sandbox of their own: the pod builds one
// image and is removed.
// nodes are the prepared nodes whose runtime offers gVisor: the pod runs on one of them.
func buildPod(source ocibuild.Source, destination string, nodes []string) map[string]any {
	dockerfile := path.Clean(source.Dockerfile)
	args := []string{
		"build", "--progress=plain", "--frontend=dockerfile.v0",
		"--local", "context=/tmp/context",
		"--local", "dockerfile=" + path.Join("/tmp/context", path.Dir(dockerfile)),
		"--opt", "filename=" + path.Base(dockerfile),
		"--opt", "label:io.kubephos.source=" + source.Commit,
		"--output", "type=image,name=" + destination + ",push=true",
	}
	return map[string]any{
		"apiVersion": "v1",
		"metadata": map[string]any{
			"labels":      map[string]string{"app.kubernetes.io/managed-by": "kubephos", "app.kubernetes.io/name": "kubephos-build", "istio.io/dataplane-mode": "none"},
			"annotations": map[string]string{"sidecar.istio.io/inject": "false"},
		},
		"spec": map[string]any{
			"restartPolicy":                "Never",
			"runtimeClassName":             buildRuntimeClass,
			"activeDeadlineSeconds":        buildDeadlineSeconds,
			"automountServiceAccountToken": false,
			"enableServiceLinks":           false,
			"nodeSelector":                 map[string]string{"kubephos.dev/role": "management", "kubephos.dev/image-builds": "gvisor"},
			"affinity": map[string]any{"nodeAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{
				"nodeSelectorTerms": []map[string]any{{"matchFields": []map[string]any{{"key": "metadata.name", "operator": "In", "values": nodes}}}},
			}}},
			"containers": []map[string]any{{
				"name": "buildkit", "image": buildkitImage, "stdin": true, "stdinOnce": true,
				"command": append([]string{"sh", "-c", buildScript, "buildkit"}, args...),
				"env": []map[string]string{
					{"name": "BUILDKITD_FLAGS", "value": "--oci-worker-no-process-sandbox --config=" + buildSecretPath + "/buildkitd.toml"},
					{"name": "DOCKER_CONFIG", "value": buildSecretPath},
				},
				// RootlessKit maps the user namespace with the setuid newuidmap, so privilege
				// escalation stays allowed; the user is never root on the node.
				"securityContext": map[string]any{
					"runAsUser": buildkitUser, "runAsGroup": buildkitUser, "runAsNonRoot": true,
					"seccompProfile":  map[string]string{"type": "Unconfined"},
					"appArmorProfile": map[string]string{"type": "Localhost", "localhostProfile": buildProfile},
				},
				"resources": map[string]any{
					"requests": map[string]string{"cpu": "250m", "memory": "512Mi", "ephemeral-storage": "1Gi"},
					"limits":   map[string]string{"cpu": "2", "memory": "4Gi", "ephemeral-storage": buildDiskLimit},
				},
				"volumeMounts": []map[string]any{
					{"name": "registry", "mountPath": buildSecretPath, "readOnly": true},
					{"name": "state", "mountPath": "/home/user/.local/share/buildkit"},
				},
			}},
			"volumes": []map[string]any{
				{"name": "registry", "secret": map[string]any{"secretName": "registry"}},
				{"name": "state", "emptyDir": map[string]string{"sizeLimit": buildStateLimit}},
			},
		},
	}
}

// buildkitConfig points BuildKit at the caches of the managed registry for the public
// registries they mirror.
func buildkitConfig(access ocibuild.Access) string {
	var config strings.Builder
	for _, mirror := range access.Mirrors {
		config.WriteString("[registry." + strconv.Quote(mirror.Source) + "]\n")
		config.WriteString("  mirrors = [" + strconv.Quote(mirror.Repository) + "]\n")
	}
	return config.String()
}
