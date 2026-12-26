package k3s

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runUpdatesCommand runs the node command with a systemctl whose update service reports the
// given states, one per check and then the last one forever. It returns the log of calls.
func runUpdatesCommand(t *testing.T, waitSeconds int, states ...string) []string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	scripts := map[string]string{
		"sudo":  "#!/bin/sh\n[ \"$1\" = -n ] && shift\nexec \"$@\"\n",
		"sleep": "#!/bin/sh\necho sleep >> " + log + "\n",
		"systemctl": `#!/bin/sh
echo "$@" >> ` + log + `
if [ "$1" = disable ]; then exit 1; fi
checks=$(grep -c "^is-active" ` + log + `)
set -- ` + strings.Join(states, " ") + `
[ "$checks" -le "$#" ] || checks=$#
eval "echo inactive; echo \$$checks"
exit 3
`,
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command("sh", "-ec", automaticUpdatesOffCommand(waitSeconds)+" && echo next")
	command.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	output, err := command.CombinedOutput()
	if err != nil || string(output) != "next\n" {
		t.Fatalf("the node preparation stopped: %v %q", err, output)
	}
	raw, _ := os.ReadFile(log)
	return strings.Split(strings.TrimSpace(string(raw)), "\n")
}

func count(calls []string, prefix string) int {
	total := 0
	for _, call := range calls {
		if strings.HasPrefix(call, prefix) {
			total++
		}
	}
	return total
}

func TestAutomaticUpdatesStopWithoutInterruptingARunningOne(t *testing.T) {
	calls := runUpdatesCommand(t, 600, "activating", "activating", "inactive")
	if calls[0] != "disable --now apt-daily.timer apt-daily-upgrade.timer" || count(calls, "sleep") != 2 || count(calls, "stop") != 0 {
		t.Fatalf("calls %q", calls)
	}
	// "inactive" contains "active": it must not look like a running update.
	if calls := runUpdatesCommand(t, 600, "inactive"); count(calls, "sleep") != 0 {
		t.Fatalf("waited for no update: %q", calls)
	}
}

func TestANodeDoesNotWaitForeverForAnUpdate(t *testing.T) {
	if calls := runUpdatesCommand(t, 20, "activating"); count(calls, "sleep") != 4 {
		t.Fatalf("calls %q", calls)
	}
}

func TestEveryNodeStopsItsUpdatesBeforeKubernetes(t *testing.T) {
	for _, role := range []string{"server", "agent"} {
		command := installCommand(role, "node", "https://192.0.2.1:6443", "test-token", false)
		if !strings.Contains(command, "apt-daily-upgrade.timer") || strings.Index(command, "apt-daily-upgrade.timer") > strings.Index(command, "https://get.k3s.io") {
			t.Fatalf("%s: %s", role, command)
		}
	}
}
