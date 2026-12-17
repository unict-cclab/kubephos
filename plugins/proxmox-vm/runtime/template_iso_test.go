package proxmoxvm

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/domain"
)

// readSeed lists the root directory of a seed image, as a reader of ISO 9660 does.
func readSeed(t *testing.T, image []byte) (string, map[string]string) {
	t.Helper()
	primary := image[16*isoSector:]
	if primary[0] != 1 || string(primary[1:6]) != "CD001" || image[17*isoSector] != 255 {
		t.Fatal("volume descriptors are missing")
	}
	if size := int(binary.LittleEndian.Uint32(primary[80:])); size*isoSector != len(image) {
		t.Fatalf("volume size %d does not match the image", size)
	}
	root := primary[156:]
	extent, length := int(binary.LittleEndian.Uint32(root[2:])), int(binary.LittleEndian.Uint32(root[10:]))
	directory := image[extent*isoSector : extent*isoSector+length]
	files := map[string]string{}
	for at := 0; at < len(directory) && directory[at] != 0; at += int(directory[at]) {
		record := directory[at:]
		name := string(record[33 : 33+int(record[32])])
		if record[25]&2 != 0 {
			continue
		}
		start, size := int(binary.LittleEndian.Uint32(record[2:])), int(binary.LittleEndian.Uint32(record[10:]))
		if binary.BigEndian.Uint32(record[6:]) != uint32(start) || binary.BigEndian.Uint32(record[14:]) != uint32(size) {
			t.Fatalf("%s has inconsistent both-endian fields", name)
		}
		files[name] = string(image[start*isoSector : start*isoSector+size])
	}
	return strings.TrimSpace(string(primary[40:72])), files
}

func TestSeedISOHoldsTheFilesUnderTheCloudInitLabel(t *testing.T) {
	image, err := seedISO("cidata", map[string][]byte{"user-data": []byte("#cloud-config\n"), "meta-data": bytes.Repeat([]byte("x"), 3000)})
	if err != nil {
		t.Fatal(err)
	}
	label, files := readSeed(t, image)
	if label != "CIDATA" || files["USER-DATA;1"] != "#cloud-config\n" || len(files["META-DATA;1"]) != 3000 {
		t.Fatalf("seed = %q %v", label, len(files))
	}
	if _, err := seedISO("cidata", map[string][]byte{"user_data": nil}); err == nil {
		t.Fatal("a name outside ISO 9660 was accepted")
	}
}

func TestAutoinstallAnswersEverythingWithoutAPassword(t *testing.T) {
	input := templateStepInput{Name: "desktop", SSHUser: "ubuntu", Marker: "abc", Address: "10.0.0.50", PrefixLength: 24, Gateway: "10.0.0.1", DNSServer: "1.1.1.1"}
	image, err := autoinstallSeed(input, "ssh-ed25519 AAAA kubephos")
	if err != nil {
		t.Fatal(err)
	}
	_, files := readSeed(t, image)
	if !strings.HasPrefix(files["USER-DATA;1"], "#cloud-config\n") || !strings.Contains(files["META-DATA;1"], "instance-id: kubephos-abc") {
		t.Fatalf("seed files = %v", files)
	}
	var config struct {
		Autoinstall struct {
			Version  int            `yaml:"version"`
			Shutdown string         `yaml:"shutdown"`
			Identity map[string]any `yaml:"identity"`
			SSH      struct {
				AllowPassword bool     `yaml:"allow-pw"`
				Keys          []string `yaml:"authorized-keys"`
			} `yaml:"ssh"`
			Network struct {
				Ethernets map[string]struct {
					Addresses []string `yaml:"addresses"`
				} `yaml:"ethernets"`
			} `yaml:"network"`
			Packages []string `yaml:"packages"`
			UserData struct {
				Users []struct {
					Name       string `yaml:"name"`
					LockPasswd bool   `yaml:"lock_passwd"`
				} `yaml:"users"`
			} `yaml:"user-data"`
		} `yaml:"autoinstall"`
	}
	if err := yaml.Unmarshal([]byte(files["USER-DATA;1"]), &config); err != nil {
		t.Fatal(err)
	}
	answers := config.Autoinstall
	if answers.Version != 1 || answers.Shutdown != "poweroff" || answers.Identity != nil || answers.SSH.AllowPassword || len(answers.SSH.Keys) != 1 {
		t.Fatalf("answers = %+v", answers)
	}
	if answers.Network.Ethernets["primary"].Addresses[0] != "10.0.0.50/24" || len(answers.UserData.Users) != 1 || answers.UserData.Users[0].Name != "ubuntu" || !answers.UserData.Users[0].LockPasswd {
		t.Fatalf("network or user = %+v", answers)
	}
	if !strings.Contains(strings.Join(answers.Packages, " "), "qemu-guest-agent") {
		t.Fatal("the guest agent is not installed")
	}
}

func TestTemplateFromISOInstallsConfirmsAndPreparesTheGuest(t *testing.T) {
	installBootDelay, installPoll, volumePoll = time.Millisecond, time.Millisecond, time.Millisecond
	defer func() { installBootDelay, installPoll, volumePoll = 10*time.Second, 20*time.Second, time.Second }()
	state := struct {
		sync.Mutex
		created, configured, seedDeleted bool
		form                             map[string]string
		status                           string
		diskWrite                        int64
		keys                             []string
		seed                             []byte
	}{status: "stopped"}
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		state.Lock()
		defer state.Unlock()
		write := func(value any) { _ = json.NewEncoder(response).Encode(map[string]any{"data": value}) }
		switch {
		case request.URL.Path == "/api2/json/cluster/resources":
			write([]map[string]any{})
		case request.URL.Path == "/api2/json/nodes/pve/storage/local/content":
			contents := []map[string]string{{"volid": "local:iso/ubuntu-26.04.1-desktop-amd64.iso"}}
			if state.seed != nil && !state.seedDeleted {
				contents = append(contents, map[string]string{"volid": "local:iso/kubephos-8100-seed.iso"})
			}
			write(contents)
		case request.URL.Path == "/api2/json/nodes/pve/storage/local/upload":
			file, header, err := request.FormFile("filename")
			if err != nil || request.FormValue("content") != "iso" || header.Filename != "kubephos-8100-seed.iso" {
				http.Error(response, "bad upload", http.StatusBadRequest)
				return
			}
			state.seed, _ = io.ReadAll(file)
			// Some Proxmox versions answer with a task their own task API rejects.
			write("UPID:unknown")
		case request.Method == http.MethodDelete && request.URL.Path == "/api2/json/nodes/pve/storage/local/content/local:iso/kubephos-8100-seed.iso":
			state.seedDeleted = true
			write("UPID:pve:delete")
		case request.Method == http.MethodPost && request.URL.Path == "/api2/json/nodes/pve/qemu":
			_ = request.ParseForm()
			state.created, state.form = true, map[string]string{}
			for key := range request.PostForm {
				state.form[key] = request.PostForm.Get(key)
			}
			write("UPID:pve:create")
		case request.URL.Path == "/api2/json/nodes/pve/qemu/8100/status/start":
			state.status = "running"
			write("UPID:pve:start")
		case request.URL.Path == "/api2/json/nodes/pve/qemu/8100/sendkey":
			_ = request.ParseForm()
			state.keys = append(state.keys, request.PostForm.Get("key"))
			// The installer starts writing once it was told yes, then powers off.
			if strings.HasSuffix(strings.Join(state.keys, ""), "yesret") {
				state.diskWrite = 2 << 30
			}
			write(nil)
		case request.URL.Path == "/api2/json/nodes/pve/qemu/8100/status/current":
			current := map[string]any{"status": state.status, "diskwrite": state.diskWrite}
			if state.diskWrite > 0 && !state.configured {
				state.status = "stopped"
			}
			write(current)
		case request.Method == http.MethodPost && request.URL.Path == "/api2/json/nodes/pve/qemu/8100/config":
			_ = request.ParseForm()
			if request.PostForm.Get("delete") != "ide0,ide1" || request.PostForm.Get("ide2") != "local-lvm:cloudinit" || request.PostForm.Get("boot") != "order=scsi0" || request.PostForm.Get("ciuser") != "ubuntu" {
				http.Error(response, "bad config", http.StatusBadRequest)
				return
			}
			state.configured = true
			write("UPID:pve:config")
		case request.URL.Path == "/api2/json/nodes/pve/qemu/8100/agent/network-get-interfaces":
			write(map[string]any{"result": []map[string]any{{"name": "ens18", "ip-addresses": []map[string]string{{"ip-address": "10.0.0.60", "ip-address-type": "ipv4"}}}}})
		case strings.Contains(request.URL.Path, "/tasks/UPID:unknown"):
			http.Error(response, `{"errors":{"upid":"no such task"}}`, http.StatusBadRequest)
		case strings.Contains(request.URL.Path, "/tasks/"):
			write(map[string]string{"status": "stopped", "exitstatus": "OK"})
		default:
			http.Error(response, request.Method+" "+request.URL.String(), http.StatusNotFound)
		}
	}))
	defer server.Close()
	connection, err := newClient(server.URL, false, "cred", map[string]json.RawMessage{"cred": json.RawMessage(`{"tokenId":"root@pam!test","tokenSecret":"secret-value"}`)})
	if err != nil {
		t.Fatal(err)
	}
	input := templateStepInput{Node: "pve", VMID: 8100, Name: "desktop", ImageType: isoImageType, ImageFilename: "ubuntu-26.04.1-desktop-amd64.iso", Storage: "local-lvm", ImageStorage: "local", Bridge: "vmbr0", DiskGiB: 32, DNSServer: "1.1.1.1", SSHUser: "ubuntu", Marker: "abc"}
	logs := []string{}
	log := func(_ string, message string) error { logs = append(logs, message); return nil }
	volume, err := ensureTemplateImage(context.Background(), connection, input, log)
	if err != nil || volume != "local:iso/ubuntu-26.04.1-desktop-amd64.iso" {
		t.Fatalf("ISO = %q, %v", volume, err)
	}
	if err := installFromISO(context.Background(), connection, input, volume, "ssh-ed25519 AAAA kubephos", log); err != nil {
		t.Fatalf("install failed: %v (%v)", err, logs)
	}
	state.Lock()
	defer state.Unlock()
	if state.form["ide0"] != volume+",media=cdrom" || state.form["ide1"] != "local:iso/kubephos-8100-seed.iso,media=cdrom" || state.form["scsi0"] != "local-lvm:32" || state.form["boot"] != "order=ide0;scsi0" {
		t.Fatalf("VM was created with %v", state.form)
	}
	if state.keys[0] != "ret" || !state.configured || state.status != "running" || !state.seedDeleted {
		t.Fatalf("install flow: keys %v, configured %t, status %s, seed deleted %t", state.keys, state.configured, state.status, state.seedDeleted)
	}
	if _, files := readSeed(t, state.seed); !strings.Contains(files["USER-DATA;1"], "ssh-ed25519 AAAA kubephos") {
		t.Fatal("the uploaded seed does not carry the run key")
	}
}

func TestISOTemplatesNeedTheConsoleAndCDROMPrivileges(t *testing.T) {
	privileges := strings.Join(templatePrivileges(isoImageType), " ")
	if !strings.Contains(privileges, "VM.Console") || !strings.Contains(privileges, "VM.Config.CDROM") || strings.Contains(strings.Join(templatePrivileges(""), " "), "VM.Console") {
		t.Fatalf("privileges = %s", privileges)
	}
	if issue := validateTemplateValues(TemplateSpec{ConnectionRef: "c", Name: "t", Node: "pve", VMID: 8100, ImageType: "floppy", CloudImageURL: "https://example.test/x.iso", Storage: "s", ImageStorage: "s", Bridge: "vmbr0", DiskGiB: 32, DNSServer: "1.1.1.1", SSHUser: "ubuntu"}); issue == nil || issue.Path != "imageType" {
		t.Fatalf("unknown image type accepted: %+v", issue)
	}
}

func TestFailedISOInstallKeepsItsVMUntilTheTemplateIsDeleted(t *testing.T) {
	var deleted, stopped bool
	exists := true
	server := httptest.NewTLSServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		write := func(value any) { _ = json.NewEncoder(response).Encode(map[string]any{"data": value}) }
		switch {
		case request.URL.Path == "/api2/json/cluster/resources":
			items := []map[string]any{}
			if exists {
				items = append(items, map[string]any{"vmid": 126, "name": "desktop", "node": "pve", "status": "running", "type": "qemu", "template": 0})
			}
			write(items)
		case request.URL.Path == "/api2/json/nodes/pve/qemu/126/config":
			write(map[string]string{"name": "desktop", "tags": managedTag, "description": templateDescription("abc")})
		case request.URL.Path == "/api2/json/nodes/pve/qemu/126/status/current":
			status := "running"
			if stopped {
				status = "stopped"
			}
			write(map[string]any{"status": status})
		case request.URL.Path == "/api2/json/nodes/pve/qemu/126/status/stop":
			stopped = true
			write("UPID:pve:stop")
		case request.Method == http.MethodDelete && request.URL.Path == "/api2/json/nodes/pve/qemu/126":
			deleted, exists = true, false
			write("UPID:pve:delete")
		case strings.Contains(request.URL.Path, "/tasks/"):
			write(map[string]string{"status": "stopped", "exitstatus": "OK"})
		default:
			http.Error(response, request.Method+" "+request.URL.String(), http.StatusNotFound)
		}
	}))
	defer server.Close()
	configuration, _ := json.Marshal(map[string]any{"endpoint": server.URL, "credentialRef": "cred", "verifyTLS": false})
	secrets := map[string]json.RawMessage{"cred": json.RawMessage(`{"tokenId":"root@pam!test","tokenSecret":"secret-value"}`)}
	connections := map[string]json.RawMessage{"conn": configuration}
	input, _ := json.Marshal(templateStepInput{Action: "provision", ConnectionRef: "conn", Name: "desktop", Node: "pve", VMID: 126, ImageType: isoImageType, Marker: "abc"})
	log := func(string, string) error { return nil }
	err := TemplatePlugin{}.Cleanup(context.Background(), domain.PlanStep{Input: input, Mutating: true}, nil, secrets, connections, log)
	if err == nil || !strings.Contains(err.Error(), "kept running") || deleted {
		t.Fatalf("rollback of a failed install = %v, deleted %t", err, deleted)
	}
	if err := (TemplatePlugin{}).Cleanup(context.Background(), domain.PlanStep{Input: input, Mutating: true, Cleanup: true}, nil, secrets, connections, log); err != nil || !deleted {
		t.Fatalf("deleting the template = %v, deleted %t", err, deleted)
	}
}
