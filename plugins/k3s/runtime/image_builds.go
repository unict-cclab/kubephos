package k3s

// The management nodes build autoscaler images with rootless BuildKit, which creates a
// user namespace. Ubuntu 24.04 lets only programs with an AppArmor profile that allows it
// do so; this profile allows it to the build pods that ask for it, and nothing else, so
// the restriction stays in force for every other process of the node.
const (
	imageBuildProfile     = "kubephos-buildkit"
	imageBuildProfilePath = "/etc/apparmor.d/" + imageBuildProfile
	// imageBuildLabel marks the nodes prepared for these builds.
	imageBuildLabel = "kubephos.dev/image-builds"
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
