package aiserver

import (
	"fmt"
	"strings"

	"kubephos.dev/kubephos/internal/modelai"
)

// The model server is the LocalAI project (MIT license, github.com/mudler/LocalAI),
// downloaded from its official release onto the AI server: KubePhos does not ship it, and
// names everything it installs after itself. The release is pinned, and the binary is
// checked against the SHA-256 the release publishes in its checksums file.
const (
	serverVersion = "v5.1.1"
	serverURL     = "https://github.com/mudler/LocalAI/releases/download/v5.1.1/local-ai-v5.1.1-linux-amd64"
	serverSHA256  = "c3a4ef9ca69054e545a3dabfff464a2cf3c9752052ee88b369435318ca98c1ba"
	// The llama.cpp backend for x86_64 CPUs, installed once during setup. The server then
	// refuses to install backends at runtime.
	llamaBackend = "cpu-llama-cpp"
	// backendPermissions let the server read and run the backend, and nobody else touch it.
	backendPermissions = "g+rX,g-w,o-rwx"
	// progressMarker starts the lines in which the install script reports how far it got.
	progressMarker = "KUBEPHOS-PROGRESS"
)

const (
	configDir   = "/etc/kubephos-ai"
	dataDir     = "/var/lib/kubephos-ai"
	modelsDir   = dataDir + "/models"
	backendsDir = dataDir + "/backends"
	binary      = "/usr/local/bin/kubephos-model-server"
	markerFile  = configDir + "/kubephos.marker"
	environment = configDir + "/server.env"
	certificate = configDir + "/tls.crt"
	privateKey  = configDir + "/tls.key"
	rulesFile   = configDir + "/firewall.nft"
	serviceUnit = "/etc/systemd/system/kubephos-ai.service"
	firewallSvc = "/etc/systemd/system/kubephos-ai-firewall.service"
	nftTable    = "inet kubephos_ai"
)

// serviceFile runs the model server as its own unprivileged user, over TLS, with every endpoint
// behind the API key and everything it does not need switched off: the web interface,
// the gallery and model downloads, backend installs, runtime settings and metrics.
// systemd confines it to its data directory, without privileges or new capabilities.
func serviceFile() string {
	return strings.Join([]string{
		"[Unit]",
		"Description=Model server for the KubePhos assistant",
		"After=network-online.target kubephos-ai-firewall.service",
		"Wants=network-online.target",
		"Requires=kubephos-ai-firewall.service",
		"",
		"[Service]",
		"Type=simple",
		"User=kubephos-ai",
		"Group=kubephos-ai",
		"WorkingDirectory=" + dataDir,
		"Environment=HOME=" + dataDir,
		"EnvironmentFile=" + environment,
		fmt.Sprintf("ExecStart=%s run --address :%d --tls-cert %s --tls-key %s --models-path %s --backends-path %s --disable-web-ui --disable-gallery-endpoint --disable-backend-install --disable-runtime-settings --disable-metrics-endpoint --use-subtle-key-comparison --opaque-errors", binary, port, certificate, privateKey, modelsDir, backendsDir),
		"Restart=on-failure",
		"RestartSec=5",
		"UMask=0077",
		"NoNewPrivileges=yes",
		"CapabilityBoundingSet=",
		"AmbientCapabilities=",
		"PrivateTmp=yes",
		"PrivateDevices=yes",
		"ProtectSystem=strict",
		"ProtectHome=yes",
		"ReadWritePaths=" + dataDir,
		"ProtectKernelTunables=yes",
		"ProtectKernelModules=yes",
		"ProtectKernelLogs=yes",
		"ProtectControlGroups=yes",
		"ProtectClock=yes",
		"ProtectHostname=yes",
		"RestrictSUIDSGID=yes",
		"RestrictNamespaces=yes",
		"RestrictRealtime=yes",
		"RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX",
		"LockPersonality=yes",
		"SystemCallArchitectures=native",
		"",
		"[Install]",
		"WantedBy=multi-user.target",
		"",
	}, "\n")
}

// firewallFile loads the rules before the model server starts and removes them when stopped.
func firewallFile() string {
	return strings.Join([]string{
		"[Unit]",
		"Description=Firewall for the KubePhos AI server",
		"Before=kubephos-ai.service",
		"",
		"[Service]",
		"Type=oneshot",
		"RemainAfterExit=yes",
		"ExecStart=/usr/sbin/nft -f " + rulesFile,
		"ExecStop=/usr/sbin/nft delete table " + nftTable,
		"",
		"[Install]",
		"WantedBy=multi-user.target",
		"",
	}, "\n")
}

// firewallRules lets only KubePhos, and the machine itself, reach the model server. $client is
// the KubePhos address the install script read and validated. The first two lines make
// loading the file idempotent.
func firewallRules() string {
	return strings.Join([]string{
		"table " + nftTable,
		"delete table " + nftTable,
		"table " + nftTable + " {",
		"  chain input {",
		"    type filter hook input priority filter; policy accept;",
		fmt.Sprintf("    tcp dport %d iifname \"lo\" accept", port),
		fmt.Sprintf("    tcp dport %d ip saddr $client accept", port),
		fmt.Sprintf("    tcp dport %d drop", port),
		"  }",
		"}",
		"",
	}, "\n")
}

// modelConfig follows the model server's own configuration for Qwen 3 (gallery/qwen3.yaml at
// v5.1.1), pointed at the verified local file.
func modelConfig(model modelai.Model) string {
	return strings.Join([]string{
		"name: " + model.ID,
		// The backend is named exactly as installed: with installs disabled, the server cannot
		// resolve the generic "llama-cpp" to it.
		"backend: " + llamaBackend,
		"known_usecases:",
		"  - chat",
		"context_size: 8192",
		"f16: true",
		"mmap: true",
		"parameters:",
		"  model: " + model.File,
		"stopwords:",
		"  - <|im_end|>",
		"  - <dummy32000>",
		"  - </s>",
		"  - <|endoftext|>",
		"options:",
		"  - use_jinja:true",
		"function:",
		"  grammar:",
		"    disable: true",
		"template:",
		"  use_tokenizer_template: true",
		"",
	}, "\n")
}
