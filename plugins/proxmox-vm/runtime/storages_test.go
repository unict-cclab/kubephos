package proxmoxvm

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

// storageSpec returns an invocation for three VMs with their own servers and storages.
func storageInvocation(t *testing.T, endpoint string, nodes, storages []string) Invocation {
	t.Helper()
	invocation, _ := topologyInvocation(endpoint, false)
	var spec map[string]any
	if err := json.Unmarshal(invocation.Input, &spec); err != nil {
		t.Fatal(err)
	}
	spec["machineNodes"], spec["machineStorages"] = nodes, storages
	invocation.Input, _ = json.Marshal(spec)
	return invocation
}

func TestEachVMKeepsItsDiskOnItsOwnStorage(t *testing.T) {
	server, state := newTopologyServer(t, 0)
	defer server.Close()
	invocation := storageInvocation(t, server.URL, []string{"pve", "pve-2", "pve"}, []string{"", "host-disk", "local-lvm"})
	plugin := TopologyPlugin{SSH: fakeSSHAccess{}}
	ctx := context.Background()
	log := func(string, string) error { return nil }
	if report := plugin.Validate(ctx, invocation); !report.Valid {
		t.Fatalf("validation: %+v", report.Issues)
	}
	plan, err := plugin.Plan(ctx, invocation)
	if err != nil {
		t.Fatal(err)
	}
	step := plan.Steps[0]
	if health, err := plugin.Precheck(ctx, step, invocation.Secrets, invocation.Connections, log); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("precheck: %+v %v", health, err)
	}
	raw, err := plugin.Execute(ctx, step, invocation.Secrets, invocation.Connections, log)
	if err != nil {
		t.Fatal(err)
	}
	if health, err := plugin.Verify(ctx, step, raw, invocation.Secrets, invocation.Connections, log); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify: %+v %v", health, err)
	}
	state.lock.Lock()
	for id, want := range map[int]string{9000: "local-lvm:vm-disk,size=32G", 9001: "host-disk:vm-disk,size=32G", 9002: "local-lvm:vm-disk,size=32G"} {
		if state.machines[id].disk != want {
			t.Errorf("VM %d disk %q, want %q", id, state.machines[id].disk, want)
		}
	}
	// Only the VM with another storage moves, before its disk grows and before it starts.
	order := []string{}
	for _, write := range state.writes {
		if strings.Contains(write, "/qemu/9001/") {
			order = append(order, write[strings.LastIndex(write, "/")+1:])
		}
		if strings.HasSuffix(write, "/move_disk") && !strings.Contains(write, "/pve-2/qemu/9001/") {
			t.Errorf("unexpected move %s", write)
		}
	}
	if !slices.Equal(order[:4], []string{"config", "move_disk", "resize", "start"}) {
		t.Errorf("order of the changes: %v", order)
	}
	// A disk that is not where the plan put it is reported.
	state.machines[9001].disk = "local-lvm:vm-disk,size=32G"
	state.lock.Unlock()
	if health, err := plugin.Verify(ctx, step, raw, invocation.Secrets, invocation.Connections, log); err != nil || health.Status == domain.HealthHealthy {
		t.Fatalf("a disk on another storage was accepted: %+v %v", health, err)
	}
}

func TestStoragesThatCannotHoldTheDisksAreRejected(t *testing.T) {
	server, _ := newTopologyServer(t, 0)
	defer server.Close()
	for name, test := range map[string]struct {
		nodes, storages []string
		message         string
	}{
		"missing on that server":   {[]string{"pve", "pve", "pve-3"}, []string{"", "", "host-disk"}, "has no storage host-disk"},
		"without VM disks":         {[]string{"pve", "pve", "pve"}, []string{"backups", "", ""}, "must be active and accept VM disks"},
		"invalid name":             {[]string{"pve", "pve", "pve"}, []string{"../x", "", ""}, "storage name is invalid"},
		"one for every VM or none": {[]string{"pve", "pve", "pve"}, []string{"host-disk"}, "must match the requested machine count"},
	} {
		t.Run(name, func(t *testing.T) {
			report := TopologyPlugin{}.Validate(context.Background(), storageInvocation(t, server.URL, test.nodes, test.storages))
			if report.Valid || !strings.Contains(report.Issues[len(report.Issues)-1].Message, test.message) {
				t.Fatalf("report %+v", report)
			}
		})
	}
	// Thin disks may exceed the free space: this is a warning, not an error.
	report := TopologyPlugin{}.Validate(context.Background(), storageInvocation(t, server.URL, []string{"pve", "pve", "pve"}, []string{"host-disk", "host-disk", ""}))
	if !report.Valid || !slices.ContainsFunc(report.Issues, func(issue domain.ValidationIssue) bool {
		return issue.Level == "warning" && issue.Message == "The full disks need 64 GiB of storage host-disk on pve, which has 40 GiB free."
	}) {
		t.Fatalf("report %+v", report)
	}
}

func TestAKeptVMGrowsItsDiskAndMovesItToAnotherStorage(t *testing.T) {
	server, state := newTopologyServer(t, 0)
	defer server.Close()
	invocation, _ := topologyInvocation(server.URL, false)
	plugin := TopologyPlugin{SSH: fakeSSHAccess{}}
	ctx := context.Background()
	log := func(string, string) error { return nil }
	plan, err := plugin.Plan(ctx, invocation)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := plugin.Execute(ctx, plan.Steps[0], invocation.Secrets, invocation.Connections, log)
	if err != nil {
		t.Fatal(err)
	}
	var result topologyResult
	_ = json.Unmarshal(raw, &result)
	var original topologyStepInput
	_ = json.Unmarshal(plan.Steps[0].Input, &original)
	var spec TopologySpec
	_ = json.Unmarshal(invocation.Input, &spec)
	for i := range original.Machines {
		m := &original.Machines[i]
		m.Node, m.Cores, m.MemoryMiB, m.DiskGiB = "pve", 2, 4096, 32
	}
	spec.ReconcileOptions = ReconcileOptions{Reconcile: true, PreviousMachineSetRef: "art_previous", MachineAccessRef: "art_access", OwnershipMarker: original.Marker, PreviousMachines: original.Machines, PlannedMachines: slices.Clone(original.Machines)}
	// The first VM moves to another server and to that server's own disk, and grows.
	spec.PlannedMachines[0].Node, spec.PlannedMachines[0].Storage, spec.PlannedMachines[0].DiskGiB = "pve-2", "host-disk", 40
	run := func() (domain.PlanStep, json.RawMessage, error) {
		plan, err := planTopologyReconcile(spec)
		if err != nil {
			t.Fatal(err)
		}
		machines, _ := json.Marshal(result.MachineSet)
		access, _ := json.Marshal(result.MachineAccess)
		step := plan.Steps[0]
		step.ResolvedInputs = map[string]domain.ResolvedArtifact{"previous-machines": {ID: "art_previous", Type: "MachineSet", Value: machines}, "previous-access": {ID: "art_access", Type: "MachineAccess", Sensitive: true, Value: access}}
		raw, err := plugin.Execute(ctx, step, invocation.Secrets, invocation.Connections, log)
		return step, raw, err
	}
	step, raw, err := run()
	if err != nil {
		t.Fatal(err)
	}
	if health, err := plugin.Verify(ctx, step, raw, invocation.Secrets, invocation.Connections, log); err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify: %+v %v", health, err)
	}
	// Running it again, as after an interruption, leaves the VMs as they are.
	if _, _, err := run(); err != nil {
		t.Fatalf("repeated reconcile: %v", err)
	}
	state.lock.Lock()
	if vm := state.machines[9000]; vm.node != "pve-2" || vm.disk != "host-disk:vm-disk,size=40G" {
		t.Fatalf("VM 9000 %+v", vm)
	}
	moves := 0
	for _, write := range state.writes {
		if strings.HasSuffix(write, "/move_disk") || strings.HasSuffix(write, "/migrate") {
			moves++
		}
	}
	if moves != 2 || state.machines[9001].reboots != 0 || state.machines[9001].disk != "local-lvm:vm-disk,size=32G" {
		t.Fatalf("moves %d, VM 9001 %+v", moves, state.machines[9001])
	}
	state.lock.Unlock()
	// A smaller disk is refused before anything changes.
	spec.PlannedMachines[1].DiskGiB = 16
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), "cannot shrink") {
		t.Fatalf("a smaller disk was accepted: %v", err)
	}
}
