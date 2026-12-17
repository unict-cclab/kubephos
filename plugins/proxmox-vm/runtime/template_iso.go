package proxmoxvm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"

	"kubephos.dev/kubephos/internal/plugins"
)

// A template is built either from a cloud image, a disk ready to boot, or from an
// installer ISO: Ubuntu installs itself from it with the autoinstall answers of a
// cloud-init seed, then the guest is prepared as a cloud image would be.
const (
	cloudImageType = "cloud-image"
	isoImageType   = "iso"
)

// The installer runs in memory: it writes the disk only once the install began.
const installStartedBytes = 64 << 20

// How long the install may take, and how often it is checked; tests shorten them.
var (
	installBootDelay    = 10 * time.Second
	installPoll         = 20 * time.Second
	installStartTimeout = 20 * time.Minute
	installTimeout      = 90 * time.Minute
	volumePoll          = time.Second
	volumeTimeout       = 2 * time.Minute
)

// isoCleanup undoes what the installer leaves for its own first boot, so that the clones
// of the template take their user, keys and network from the Proxmox cloud-init drive.
const isoCleanup = `rm -f /etc/cloud/cloud.cfg.d/99-installer.cfg /etc/cloud/cloud.cfg.d/subiquity-disable-cloudinit-networking.cfg /etc/netplan/00-installer-config.yaml; printf "%s\n" "datasource_list: [ NoCloud, ConfigDrive, None ]" > /etc/cloud/cloud.cfg.d/90-kubephos-datasource.cfg; `

func imageType(value string) string {
	if value == "" {
		return cloudImageType
	}
	return value
}

func (input templateStepInput) fromISO() bool {
	return imageType(input.ImageType) == isoImageType
}

// stagingContent is the Proxmox content type the image is downloaded as.
func stagingContent(kind string) string {
	if imageType(kind) == isoImageType {
		return "iso"
	}
	return "import"
}

func templatePrivileges(kind string) []string {
	privileges := []string{"Datastore.AllocateSpace", "Datastore.AllocateTemplate", "Datastore.Audit", "VM.Allocate", "VM.Config.Cloudinit", "VM.Config.CPU", "VM.Config.Disk", "VM.Config.Memory", "VM.Config.Network", "VM.Config.Options", "VM.PowerMgmt"}
	if imageType(kind) == isoImageType {
		// The installer drives are CD-ROMs, and its confirmation is typed on the console.
		privileges = append(privileges, "VM.Config.CDROM", "VM.Console")
	}
	return privileges
}

// autoinstallSeed answers every question of the Ubuntu installer: the whole disk, the
// network of the template, an SSH server with the key of this run only, and the guest
// agent, then the machine powers off. The user has no password.
func autoinstallSeed(input templateStepInput, publicKey string) ([]byte, error) {
	ethernet := map[string]any{"match": map[string]any{"name": "en*"}, "dhcp4": true}
	if input.Address != "" {
		ethernet = map[string]any{
			"match":       map[string]any{"name": "en*"},
			"dhcp4":       false,
			"addresses":   []string{input.Address + "/" + strconv.Itoa(input.PrefixLength)},
			"routes":      []map[string]string{{"to": "default", "via": input.Gateway}},
			"nameservers": map[string]any{"addresses": []string{input.DNSServer}},
		}
	}
	config := map[string]any{"autoinstall": map[string]any{
		"version":  1,
		"network":  map[string]any{"version": 2, "ethernets": map[string]any{"primary": ethernet}},
		"storage":  map[string]any{"layout": map[string]any{"name": "direct"}},
		"ssh":      map[string]any{"install-server": true, "allow-pw": false, "authorized-keys": []string{publicKey}},
		"packages": []string{"qemu-guest-agent", "cloud-init"},
		"user-data": map[string]any{
			"hostname": input.Name,
			"users":    []map[string]any{{"name": input.SSHUser, "shell": "/bin/bash", "sudo": "ALL=(ALL) NOPASSWD:ALL", "lock_passwd": true, "ssh_authorized_keys": []string{publicKey}}},
		},
		"shutdown": "poweroff",
	}}
	userData, err := yaml.Marshal(config)
	if err != nil {
		return nil, err
	}
	metaData := fmt.Sprintf("instance-id: kubephos-%s\nlocal-hostname: %s\n", input.Marker, input.Name)
	return seedISO("CIDATA", map[string][]byte{"user-data": append([]byte("#cloud-config\n"), userData...), "meta-data": []byte(metaData)})
}

func seedFilename(vmid int) string {
	return fmt.Sprintf("kubephos-%d-seed.iso", vmid)
}

// installFromISO creates the VM on an empty disk with the installer and its seed as
// CD-ROMs, installs the system and leaves the VM running from its disk, with its
// cloud-init drive, ready to be prepared.
func installFromISO(ctx context.Context, connection *client, input templateStepInput, isoVolume, publicKey string, log plugins.Logger) error {
	resources, err := connection.resources(ctx)
	if err != nil {
		return err
	}
	if err := validateTemplateInventory(resources, input.spec()); err != nil {
		return err
	}
	seed, err := autoinstallSeed(input, publicKey)
	if err != nil {
		return err
	}
	if err := log("info", "Uploading the installer answers to Proxmox"); err != nil {
		return err
	}
	// A run that failed earlier may have left its seed: Proxmox does not overwrite files.
	contents, err := connection.storageContent(ctx, input.Node, input.ImageStorage)
	if err != nil {
		return err
	}
	for _, item := range contents {
		if item.VolumeID == input.ImageStorage+":iso/"+seedFilename(input.VMID) {
			if err := connection.deleteVolume(ctx, input.Node, input.ImageStorage, item.VolumeID); err != nil {
				return err
			}
		}
	}
	seedVolume, err := connection.uploadISO(ctx, input.Node, input.ImageStorage, seedFilename(input.VMID), seed)
	if err != nil {
		return err
	}
	defer connection.deleteVolume(context.WithoutCancel(ctx), input.Node, input.ImageStorage, seedVolume)

	if err := log("info", fmt.Sprintf("Creating Proxmox VM %d to install from the ISO", input.VMID)); err != nil {
		return err
	}
	values := url.Values{
		"vmid": {strconv.Itoa(input.VMID)}, "name": {input.Name}, "memory": {"4096"}, "cores": {"2"}, "net0": {"virtio,bridge=" + input.Bridge},
		"agent": {"enabled=1"}, "ostype": {"l26"}, "cpu": {"host"}, "scsihw": {"virtio-scsi-pci"},
		"scsi0": {fmt.Sprintf("%s:%d", input.Storage, input.DiskGiB)}, "ide0": {isoVolume + ",media=cdrom"}, "ide1": {seedVolume + ",media=cdrom"}, "boot": {"order=ide0;scsi0"},
		"tags": {managedTag}, "description": {templateDescription(input.Marker)}, "onboot": {"0"},
	}
	if err := connection.run(ctx, input.Node, http.MethodPost, fmt.Sprintf("/api2/json/nodes/%s/qemu", url.PathEscape(input.Node)), values); err != nil {
		return err
	}
	if err := connection.startVM(ctx, input.Node, input.VMID); err != nil {
		return err
	}
	if err := confirmInstall(ctx, connection, input, log); err != nil {
		return err
	}
	if err := log("info", "Ubuntu is installing; this can take up to an hour"); err != nil {
		return err
	}
	if err := connection.waitStopped(ctx, input.Node, input.VMID, installTimeout); err != nil {
		return fmt.Errorf("the installation did not finish: %w", err)
	}
	if err := log("info", "Installation finished; booting the installed system"); err != nil {
		return err
	}
	if err := connection.run(ctx, input.Node, http.MethodPost, fmt.Sprintf("/api2/json/nodes/%s/qemu/%d/config", url.PathEscape(input.Node), input.VMID), url.Values{
		"delete": {"ide0,ide1"}, "ide2": {input.Storage + ":cloudinit"}, "boot": {"order=scsi0"},
		"ciuser": {input.SSHUser}, "sshkeys": {encodeProxmoxSSHKey(publicKey)}, "ipconfig0": {templateIPConfig(input)}, "nameserver": {input.DNSServer}, "ciupgrade": {"0"},
	}); err != nil {
		return err
	}
	return connection.startVM(ctx, input.Node, input.VMID)
}

// confirmInstall boots the default entry of the ISO, then answers the installer, which
// asks before it erases a disk, until the VM starts writing its disk.
func confirmInstall(ctx context.Context, connection *client, input templateStepInput, log plugins.Logger) error {
	if err := log("info", "Booting the installer and confirming the automatic install"); err != nil {
		return err
	}
	if err := wait(ctx, installBootDelay); err != nil {
		return err
	}
	if err := connection.sendKeys(ctx, input.Node, input.VMID, "ret"); err != nil {
		return err
	}
	deadline := time.Now().Add(installStartTimeout)
	for {
		if err := wait(ctx, installPoll); err != nil {
			return err
		}
		status, err := connection.vmActivity(ctx, input.Node, input.VMID)
		if err != nil {
			return err
		}
		if status.Status != "running" {
			return fmt.Errorf("VM %d stopped before the installation started", input.VMID)
		}
		if status.DiskWrite > installStartedBytes {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the installer did not start writing the disk within %s", installStartTimeout)
		}
		if err := connection.sendKeys(ctx, input.Node, input.VMID, "y", "e", "s", "ret"); err != nil {
			return err
		}
	}
}

// keptForInspection reports whether a failed install left a VM of this run that is not a
// template yet.
func keptForInspection(ctx context.Context, connection *client, input templateStepInput) (bool, error) {
	resource, err := connection.vm(ctx, input.VMID)
	var responseError apiError
	if errors.As(err, &responseError) && responseError.Status == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	configuration, err := connection.config(ctx, input.Node, input.VMID)
	if err != nil {
		return false, err
	}
	return resource.Node == input.Node && resource.Template == 0 && ownedTemplate(configuration, input), nil
}

func wait(ctx context.Context, duration time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(duration):
		return nil
	}
}

type vmActivity struct {
	Status    string `json:"status"`
	DiskWrite int64  `json:"diskwrite"`
}

func (c *client) vmActivity(ctx context.Context, node string, vmid int) (vmActivity, error) {
	var result vmActivity
	err := c.request(ctx, http.MethodGet, fmt.Sprintf("/api2/json/nodes/%s/qemu/%d/status/current", url.PathEscape(node), vmid), nil, &result)
	return result, err
}

func (c *client) waitStopped(ctx context.Context, node string, vmid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		status, err := c.vmActivity(ctx, node, vmid)
		if err == nil && status.Status == "stopped" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("VM %d was still running after %s", vmid, timeout)
		}
		if err := wait(ctx, installPoll); err != nil {
			return err
		}
	}
}

func (c *client) sendKeys(ctx context.Context, node string, vmid int, keys ...string) error {
	for _, key := range keys {
		if err := c.request(ctx, http.MethodPut, fmt.Sprintf("/api2/json/nodes/%s/qemu/%d/sendkey", url.PathEscape(node), vmid), url.Values{"key": {key}}, nil); err != nil {
			return fmt.Errorf("type on the VM console: %w", err)
		}
	}
	return nil
}

// run calls an API that starts a task and waits for it.
func (c *client) run(ctx context.Context, node, method, requestPath string, values url.Values) error {
	upid, err := c.task(ctx, method, requestPath, values)
	if err != nil {
		return err
	}
	return c.waitTask(ctx, node, upid)
}

func (c *client) startVM(ctx context.Context, node string, vmid int) error {
	return c.run(ctx, node, http.MethodPost, fmt.Sprintf("/api2/json/nodes/%s/qemu/%d/status/start", url.PathEscape(node), vmid), nil)
}

// uploadISO stores a small ISO image in a storage and returns its volume. Proxmox copies
// the upload in a task whose identifier is not always one its task API accepts, so the
// upload is complete once the volume is listed.
func (c *client) uploadISO(ctx context.Context, node, storage, filename string, data []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("content", "iso"); err != nil {
		return "", err
	}
	part, err := form.CreateFormFile("filename", filename)
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/api2/json/nodes/%s/storage/%s/upload", c.endpoint, url.PathEscape(node), url.PathEscape(storage)), &body)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "PVEAPIToken="+c.credential.TokenID+"="+c.credential.TokenSecret)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", form.FormDataContentType())
	response, err := c.http.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return "", apiError{Status: response.StatusCode, Message: string(bytes.TrimSpace(message))}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	volume := storage + ":iso/" + filename
	if err := c.waitVolume(ctx, node, storage, volume, true); err != nil {
		return "", err
	}
	return volume, nil
}

// deleteVolume removes a volume and waits until the storage no longer lists it.
func (c *client) deleteVolume(ctx context.Context, node, storage, volume string) error {
	if volume == "" {
		return errors.New("volume is required")
	}
	if err := c.request(ctx, http.MethodDelete, fmt.Sprintf("/api2/json/nodes/%s/storage/%s/content/%s", url.PathEscape(node), url.PathEscape(storage), url.PathEscape(volume)), nil, nil); err != nil {
		return err
	}
	return c.waitVolume(ctx, node, storage, volume, false)
}

func (c *client) waitVolume(ctx context.Context, node, storage, volume string, present bool) error {
	deadline := time.Now().Add(volumeTimeout)
	for {
		contents, err := c.storageContent(ctx, node, storage)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(contents, func(item storageContent) bool { return item.VolumeID == volume }) == present {
			return nil
		}
		if time.Now().After(deadline) {
			if present {
				return fmt.Errorf("%s did not appear in storage %s", volume, storage)
			}
			return fmt.Errorf("%s is still in storage %s", volume, storage)
		}
		if err := wait(ctx, volumePoll); err != nil {
			return err
		}
	}
}
