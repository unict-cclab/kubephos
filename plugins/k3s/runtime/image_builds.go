package k3s

// The management nodes build autoscaler images with rootless BuildKit inside gVisor: the
// code of a repository talks to the kernel gVisor implements, never to the kernel of the
// node. BuildKit creates a user namespace; Ubuntu 24.04 lets only programs with an
// AppArmor profile that allows it do so, and this profile allows it to the build pods that
// ask for it, and nothing else, so the restriction stays in force for every other process.
const (
	imageBuildProfile     = "kubephos-buildkit"
	imageBuildProfilePath = "/etc/apparmor.d/" + imageBuildProfile
	// imageBuildLabel marks the nodes prepared for these builds.
	imageBuildLabel = "kubephos.dev/image-builds"
	// gVisor is installed from its GitHub release, verified by its SHA-256.
	gvisorRelease = "release-20261207.4"
	gvisorSHA256  = "f157f9b3e4d3697e66fa94fec803355471de95640a7588a4657b300a8bd89556"
	// containerdTemplate adds the runsc runtime to the containerd of K3s.
	containerdTemplate = "/var/lib/rancher/k3s/agent/etc/containerd/config-v3.toml.tmpl"
	// managementPodProcesses bounds the processes of each pod of a management node: code
	// built from a repository cannot exhaust the node with a fork bomb.
	managementPodProcesses = 4096
)

// imageBuildProfileCommand loads the profile now and at every boot. AppArmor before 4.0,
// as on Ubuntu 22.04, does not restrict user namespaces and has no rule for them.
func imageBuildProfileCommand() string {
	script := `set -eu
if [ -e /etc/apparmor.d/abi/4.0 ]; then
  printf '%s\n' 'abi <abi/4.0>,' 'include <tunables/global>' '' 'profile ` + imageBuildProfile + ` flags=(unconfined) {' '  userns,' '}' > ` + imageBuildProfilePath + `
else
  printf '%s\n' 'include <tunables/global>' '' 'profile ` + imageBuildProfile + ` flags=(unconfined) {' '}' > ` + imageBuildProfilePath + `
fi
apparmor_parser -r ` + imageBuildProfilePath
	return "sudo -n sh -c " + shellQuote(script)
}

// gvisorCommand installs runsc and its containerd shim, and adds them to the containerd of
// K3s as the runsc runtime, before K3s starts.
func gvisorCommand() string {
	script := `set -eu
if [ "$(uname -m)" != x86_64 ]; then echo "image builds in gVisor need an x86_64 node" >&2; exit 1; fi
command -v bzip2 >/dev/null || { apt-get update -q >/dev/null && DEBIAN_FRONTEND=noninteractive apt-get install -y -q bzip2 >/dev/null; }
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
curl -fsSL --retry 3 -o "$work/gvisor.tar.bz2" https://github.com/gvisor/gvisor/releases/download/` + gvisorRelease + `/gvisor-x86_64.tar.bz2
echo "` + gvisorSHA256 + `  $work/gvisor.tar.bz2" | sha256sum -c - >/dev/null
tar -xjf "$work/gvisor.tar.bz2" -C "$work" --no-same-owner
install -m 0755 "$work/runsc" "$work/containerd-shim-runsc-v1" /usr/local/bin/
rm -rf /usr/local/bin/gvisor-bin
cp -R "$work/gvisor-bin" /usr/local/bin/gvisor-bin
install -d -m 0755 "$(dirname ` + containerdTemplate + `)"
printf '%s\n' '{{ template "base" . }}' '' "[plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.runsc]" '  runtime_type = "io.containerd.runsc.v1"' > ` + containerdTemplate
	return "sudo -n sh -c " + shellQuote(script)
}

// gvisorFiles are what gvisorCommand installs, removed with K3s.
const gvisorFiles = "/usr/local/bin/runsc /usr/local/bin/containerd-shim-runsc-v1 /usr/local/bin/gvisor-bin " + containerdTemplate
