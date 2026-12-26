package proxmoxvm

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"kubephos.dev/kubephos/internal/plugins"
)

// checkMachineStorages verifies that each machine's own storage, when it has one, is active
// on its server and holds VM disks. It warns when the full disks would not fit: disks are
// usually thin, so this alone does not prevent creating them.
func (c *client) checkMachineStorages(ctx context.Context, machines []plannedMachine) ([]string, error) {
	storages := map[string][]proxmoxStorage{}
	needed := map[string]int64{}
	available := map[string]int64{}
	places := []string{}
	for _, machine := range machines {
		if machine.Storage == "" {
			continue
		}
		if _, read := storages[machine.Node]; !read {
			items, err := c.storages(ctx, machine.Node)
			if err != nil {
				return nil, fmt.Errorf("storages of Proxmox server %s cannot be read: %w", machine.Node, err)
			}
			storages[machine.Node] = items
		}
		index := slices.IndexFunc(storages[machine.Node], func(item proxmoxStorage) bool { return item.Storage == machine.Storage })
		if index < 0 {
			return nil, fmt.Errorf("Proxmox server %s has no storage %s", machine.Node, machine.Storage)
		}
		storage := storages[machine.Node][index]
		if storage.Active != 1 || storage.Enabled != 1 || !slices.Contains(strings.Split(storage.Content, ","), "images") {
			return nil, fmt.Errorf("storage %s on Proxmox server %s must be active and accept VM disks", machine.Storage, machine.Node)
		}
		place := machine.Storage + " on " + machine.Node
		if storage.Shared == 1 {
			place = machine.Storage
		}
		if !slices.Contains(places, place) {
			places = append(places, place)
		}
		needed[place] += int64(machine.DiskGiB) << 30
		available[place] = storage.Available
	}
	warnings := []string{}
	for _, place := range places {
		if needed[place] > available[place] {
			warnings = append(warnings, fmt.Sprintf("The full disks need %d GiB of storage %s, which has %d GiB free.", needed[place]>>30, place, available[place]>>30))
		}
	}
	return warnings, nil
}

// moveTopologyDisk puts a VM's root disk on its planned storage and returns the resulting
// configuration. A disk already there, or a machine without its own storage, stays as it is.
func moveTopologyDisk(ctx context.Context, connection *client, input topologyStepInput, planned plannedMachine, configuration vmConfig, log plugins.Logger) (vmConfig, error) {
	disk, err := topologyRootDisk(configuration)
	if err != nil || planned.Storage == "" || diskStorage(configuration, disk) == planned.Storage {
		return configuration, err
	}
	node := plannedMachineNode(input, planned)
	if err := log("info", fmt.Sprintf("Moving VM %d disk to storage %s", planned.VMID, planned.Storage)); err != nil {
		return configuration, err
	}
	if err := connection.run(ctx, node, http.MethodPost, fmt.Sprintf("/api2/json/nodes/%s/qemu/%d/move_disk", url.PathEscape(node), planned.VMID), url.Values{"disk": {disk}, "storage": {planned.Storage}, "delete": {"1"}}); err != nil {
		return configuration, fmt.Errorf("move VM %d disk to storage %s: %w", planned.VMID, planned.Storage, err)
	}
	return connection.config(ctx, node, planned.VMID)
}

func diskStorage(configuration vmConfig, disk string) string {
	storage, _, _ := strings.Cut(diskConfiguration(configuration, disk), ":")
	return storage
}
