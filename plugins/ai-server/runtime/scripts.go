package aiserver

import (
	"fmt"
	"strings"

	"kubephos.dev/kubephos/internal/modelai"
)

// Every script runs as root through sudo. KUBEPHOS_CLIENT carries the address KubePhos
// connects from, as the machine sees it, for the firewall.
func asRoot(script string) string {
	return `client="${SSH_CONNECTION%% *}"; sudo -n env KUBEPHOS_CLIENT="$client" bash -c ` + shellQuote("set -euo pipefail\n"+script)
}

// installPrecheckCommand checks, as the SSH user, that the machine is clean and has the
// CPU, memory and disk the model needs, and that both downloads are reachable.
func installPrecheckCommand(model modelai.Model) string {
	memoryKiB := model.Minimum.MemoryMiB * 1024 * 9 / 10 // the kernel keeps part of the assigned memory
	diskKiB := model.SizeBytes/1024 + 4<<20              // the model, the server and its backend
	checks := []struct{ failure, command string }{
		{"non-interactive sudo is unavailable", "sudo -n true"},
		{"the machine is not x86_64", `test "$(uname -m)" = x86_64`},
		{"systemd is unavailable", "command -v systemctl >/dev/null"},
		{"apt-get is unavailable", "command -v apt-get >/dev/null"},
		{"curl is unavailable", "command -v curl >/dev/null"},
		{"sha256sum is unavailable", "command -v sha256sum >/dev/null"},
		{"the AI server is already installed on this machine", "test ! -e " + configDir + " && test ! -e " + dataDir + " && test ! -e " + binary},
		{fmt.Sprintf("TCP port %d is already in use", port), fmt.Sprintf("! sudo ss -ltn 'sport = :%d' | grep -q LISTEN", port)},
		{fmt.Sprintf("%s needs at least %d CPU cores", model.Name, model.Minimum.Cores), fmt.Sprintf(`test "$(nproc)" -ge %d`, model.Minimum.Cores)},
		{fmt.Sprintf("%s needs at least %d GiB of memory", model.Name, model.Minimum.MemoryMiB/1024), fmt.Sprintf("awk '/MemTotal:/ {exit !($2 >= %d)}' /proc/meminfo", memoryKiB)},
		{fmt.Sprintf("%s needs %d GiB of free disk", model.Name, diskKiB>>20), fmt.Sprintf("df -Pk /var/lib | awk 'NR == 2 {exit !($4 >= %d)}'", diskKiB)},
		{"the model server release is unreachable", "curl --proto '=https' -fsSIL --max-time 20 " + shellQuote(serverURL) + " >/dev/null"},
		{"the model file is unreachable", "curl --proto '=https' -fsSIL --max-time 20 " + shellQuote(model.URL) + " >/dev/null"},
	}
	commands := make([]string, 0, len(checks))
	for _, check := range checks {
		commands = append(commands, "{ "+check.command+"; } || { printf '%s\\n' "+shellQuote(check.failure)+"; exit 1; }")
	}
	return strings.Join(commands, "; ")
}

// progressFunctions report how far the setup got. progress prints a marker with a percentage
// and what is happening; watch reports a download every few seconds while process $1 writes
// file $2 of $3 bytes, mapped onto the part of the bar from $4 to $5 percent, labelled $6.
var progressFunctions = strings.Join([]string{
	`progress() { printf '` + progressMarker + ` %s %s\n' "$1" "$2" >&2; }`,
	`watch() { local last=-1 size percent; while kill -0 "$1" 2>/dev/null; do size="$(stat -c %s "$2" 2>/dev/null || echo 0)"; (( size > $3 )) && size=$3; percent=$(( $4 + ($5 - $4) * size / $3 )); if [ "$percent" != "$last" ]; then progress "$percent" "$6: $(( size / 1000000 )) of $(( $3 / 1000000 )) MB"; last="$percent"; fi; sleep 3; done; }`,
}, "\n")

// installCommand sets the server up and prints, as its last line, the certificate
// fingerprint and the API key it generated. Downloads are verified before use, files are
// written privately and moved into place, and the key never appears on a command line.
func installCommand(marker, address string, model modelai.Model) string {
	return asRoot(strings.Join([]string{
		`umask 077`,
		`client="${KUBEPHOS_CLIENT:-}"`,
		`[[ "$client" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || { echo "the KubePhos address could not be determined" >&2; exit 1; }`,
		`put() { cat > "$3.kubephos"; chown "$2" "$3.kubephos"; chmod "$1" "$3.kubephos"; mv -f "$3.kubephos" "$3"; }`,
		progressFunctions,
		// fetch downloads $1 to $2 and checks it against the SHA-256 $3; with a size and a
		// range of the bar ($5 to $7), it reports its progress meanwhile.
		`fetch() { curl --proto '=https' --tlsv1.2 -fsSL --retry 5 --retry-delay 3 --connect-timeout 20 -o "$2" "$1" & local pid=$!; if [ -n "${5:-}" ]; then watch "$pid" "$2" "$5" "$6" "$7" "Downloading ${4,}"; fi; wait "$pid" || { echo "$4 could not be downloaded" >&2; exit 1; }; printf '%s  %s\n' "$3" "$2" | sha256sum -c --quiet - || { echo "$4 failed its SHA-256 check" >&2; exit 1; }; }`,
		`progress 2 "Installing system packages"`,
		`export DEBIAN_FRONTEND=noninteractive`,
		`apt-get update -q >&2`,
		`apt-get install -y -q ca-certificates curl openssl nftables >&2`,
		`id -u kubephos-ai >/dev/null 2>&1 || useradd --system --home-dir ` + dataDir + ` --no-create-home --shell /usr/sbin/nologin kubephos-ai`,
		// The server owns only its data directory; models, backends and configuration are root's.
		`install -d -m 0750 -o root -g kubephos-ai ` + configDir,
		`install -d -m 0750 -o kubephos-ai -g kubephos-ai ` + dataDir,
		`install -d -m 0750 -o root -g kubephos-ai ` + modelsDir,
		`install -d -m 0750 -o kubephos-ai -g kubephos-ai ` + backendsDir,
		`printf '%s\n' ` + shellQuote(marker) + ` | put 0600 root:root ` + markerFile,
		`work="$(mktemp -d -p ` + dataDir + `)"; trap 'rm -rf "$work"' EXIT`,
		`progress 8 "Downloading the model server"`,
		`fetch ` + shellQuote(serverURL) + ` "$work/server" ` + serverSHA256 + ` "The model server"`,
		`chown root:root "$work/server"; chmod 0755 "$work/server"; mv -f "$work/server" ` + binary,
		// The model is most of the wait: it fills the bar from 12% to 85%.
		fmt.Sprintf(`fetch %s "$work/model" %s "The model" %d 12 85`, shellQuote(model.URL), model.SHA256, model.SizeBytes),
		`chown root:kubephos-ai "$work/model"; chmod 0640 "$work/model"; mv -f "$work/model" ` + modelsDir + `/` + model.File,
		`put 0640 root:kubephos-ai ` + modelsDir + `/` + model.ID + `.yaml <<'KUBEPHOS'`, modelConfig(model) + `KUBEPHOS`,
		`progress 86 "Installing the inference backend"`,
		`runuser -u kubephos-ai -- env HOME=` + dataDir + ` LOCALAI_BACKENDS_PATH=` + backendsDir + ` ` + binary + ` backends install ` + llamaBackend + ` >&2`,
		// Once installed, the backend is root's too: the server can run it but not change it.
		// It was written under umask 077, so the group gets read, and execute where the owner
		// has it, explicitly.
		`chown -R root:kubephos-ai ` + backendsDir + `; chmod -R ` + backendPermissions + ` ` + backendsDir,
		`key="$(openssl rand -hex 32)"`,
		`printf 'LOCALAI_API_KEY=%s\n' "$key" | put 0640 root:kubephos-ai ` + environment,
		`openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -sha256 -days 3650 -nodes -subj /CN=kubephos-ai-server -addext ` + shellQuote("subjectAltName=IP:"+address+",IP:127.0.0.1") + ` -keyout ` + privateKey + ` -out ` + certificate + ` 2>/dev/null`,
		`chown root:kubephos-ai ` + privateKey + ` ` + certificate + `; chmod 0640 ` + privateKey + `; chmod 0644 ` + certificate,
		`put 0600 root:root ` + rulesFile + ` <<KUBEPHOS`, firewallRules() + `KUBEPHOS`,
		`put 0644 root:root ` + firewallSvc + ` <<'KUBEPHOS'`, firewallFile() + `KUBEPHOS`,
		`put 0644 root:root ` + serviceUnit + ` <<'KUBEPHOS'`, serviceFile() + `KUBEPHOS`,
		`progress 94 "Starting the AI server"`,
		`systemctl daemon-reload`,
		`systemctl enable --now kubephos-ai-firewall.service kubephos-ai.service >&2`,
		`printf 'Authorization: Bearer %s\n' "$key" > "$work/auth"`,
		fmt.Sprintf(`for attempt in $(seq 1 60); do curl -fsS --cacert %s -H @"$work/auth" https://127.0.0.1:%d/v1/models >/dev/null 2>&1 && break; if [ "$attempt" = 60 ]; then echo "the model server did not start" >&2; journalctl -u kubephos-ai -n 20 --no-pager >&2; exit 1; fi; sleep 5; done`, certificate, port),
		`printf 'KUBEPHOS-AI-SERVER %s %s\n' "$(openssl x509 -in ` + certificate + ` -outform DER | sha256sum | cut -d' ' -f1)" "$key"`,
	}, "\n"))
}

// verifyCommand proves the server works and is locked: the marker and certificate are the
// ones installed, the services and firewall are active, the model answers a question with
// the key, and a request without the key is refused.
func verifyCommand(marker, model, fingerprint string) string {
	api := fmt.Sprintf("https://127.0.0.1:%d/v1", port)
	question := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"Reply with the word ready."}],"max_tokens":16}`, model)
	return asRoot(strings.Join([]string{
		`test "$(cat ` + markerFile + `)" = ` + shellQuote(marker),
		`systemctl is-active --quiet kubephos-ai-firewall.service kubephos-ai.service`,
		`nft list table ` + nftTable + ` >/dev/null`,
		`test "$(openssl x509 -in ` + certificate + ` -outform DER | sha256sum | cut -d' ' -f1)" = ` + fingerprint,
		`work="$(mktemp -d)"; trap 'rm -rf "$work"' EXIT`,
		`sed -n 's/^LOCALAI_API_KEY=/Authorization: Bearer /p' ` + environment + ` > "$work/auth"`,
		`api() { curl -fsS --cacert ` + certificate + ` -H @"$work/auth" "$@"; }`,
		// The server hides error details from clients: on a failure, its own log says why.
		`why() { echo "$1; the model server logged:" >&2; journalctl -u kubephos-ai -n 12 --no-pager -o cat >&2; exit 1; }`,
		// grep reads everything: with pipefail, grep -q could stop curl mid-answer and fail.
		`{ api ` + api + `/models | grep -F ` + shellQuote(`"`+model+`"`) + ` >/dev/null; } || why "the model server does not list the model"`,
		`{ api --max-time 900 -H 'Content-Type: application/json' -d ` + shellQuote(question) + ` ` + api + `/chat/completions | grep -F '"choices"' >/dev/null; } || why "the model did not answer"`,
		`test "$(curl -s -o /dev/null -w '%{http_code}' --cacert ` + certificate + ` ` + api + `/models)" = 401`,
	}, "\n"))
}

func cleanupPrecheckCommand(marker string) string {
	return "sudo -n true && if sudo test -e " + markerFile + "; then sudo test \"$(sudo cat " + markerFile + ")\" = " + shellQuote(marker) + "; else test ! -e " + dataDir + " && test ! -e " + binary + "; fi"
}

// cleanupCommand removes only an installation carrying this step's marker.
func cleanupCommand(marker string) string {
	return asRoot(strings.Join([]string{
		`if test ! -e ` + markerFile + ` && test ! -e ` + dataDir + ` && test ! -e ` + binary + `; then exit 0; fi`,
		`test "$(cat ` + markerFile + `)" = ` + shellQuote(marker),
		`systemctl disable --now kubephos-ai.service kubephos-ai-firewall.service >/dev/null 2>&1 || true`,
		`rm -f ` + serviceUnit + ` ` + firewallSvc,
		`systemctl daemon-reload`,
		`nft delete table ` + nftTable + ` 2>/dev/null || true`,
		`rm -rf -- ` + configDir + ` ` + dataDir + ` ` + binary,
		`userdel kubephos-ai 2>/dev/null || true`,
	}, "\n"))
}

func removedCommand() string {
	return "test ! -e " + configDir + " && test ! -e " + dataDir + " && test ! -e " + binary + " && ! sudo nft list table " + nftTable + " >/dev/null 2>&1"
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
