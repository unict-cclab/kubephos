package proxmoxvm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kubephos.dev/kubephos/internal/domain"
)

func TestLiveMigrationPreservesVMIdentityAndAccess(t *testing.T) {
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
	spec.ReconcileOptions = ReconcileOptions{Reconcile: true, PreviousMachineSetRef: "art_previous", MachineAccessRef: "art_access", OwnershipMarker: original.Marker, PreviousMachines: original.Machines, PlannedMachines: append([]plannedMachine{}, original.Machines...)}
	spec.PlannedMachines[0].Node = "pve-2"
	// Original plans may leave their per-machine node empty; artifact identities are explicit.
	for i := range spec.PreviousMachines {
		spec.PreviousMachines[i].Node = "pve"
	}
	for i := 1; i < len(spec.PlannedMachines); i++ {
		spec.PlannedMachines[i].Node = "pve"
	}
	spec.PlannedMachines[0].Cores = 2
	spec.PlannedMachines[0].MemoryMiB = 4096
	spec.PlannedMachines[0].DiskGiB = 32
	for i := range spec.PlannedMachines {
		spec.PlannedMachines[i].Cores = 2
		spec.PlannedMachines[i].MemoryMiB = 4096
		spec.PlannedMachines[i].DiskGiB = 32
	}
	state.lock.Lock()
	state.machines[9003] = &topologyServerMachine{}
	state.lock.Unlock()
	spec.PlannedMachines[2].VMID = 9003
	spec.PlannedMachines[2].Name = "dev-new-3"
	spec.PlannedMachines[2].Address = "10.10.0.13"
	plan, err = planTopologyReconcile(spec)
	if err != nil {
		t.Fatal(err)
	}
	machines, _ := json.Marshal(result.MachineSet)
	access, _ := json.Marshal(result.MachineAccess)
	step := plan.Steps[0]
	step.ResolvedInputs = map[string]domain.ResolvedArtifact{"previous-machines": {ID: "art_previous", Type: "MachineSet", Value: machines}, "previous-access": {ID: "art_access", Type: "MachineAccess", Sensitive: true, Value: access}}
	raw, err = plugin.Execute(ctx, step, invocation.Secrets, invocation.Connections, log)
	if err != nil {
		t.Fatal(err)
	}
	var migrated topologyResult
	_ = json.Unmarshal(raw, &migrated)
	if migrated.MachineSet.Spec.Machines[0].ID != "qemu/9000" || migrated.MachineSet.Spec.Machines[0].Node != "pve-2" || migrated.MachineAccess.Spec.PrivateKey != result.MachineAccess.Spec.PrivateKey {
		t.Fatal("migration replaced identity or access")
	}
	health, err := plugin.Verify(ctx, step, raw, invocation.Secrets, invocation.Connections, log)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("verify: %+v %v", health, err)
	}
	spec.Prune = true
	spec.MachineCount = 3
	spec.ReadyClusterRef = "art_ready"
	prunePlan, err := planTopologyReconcile(spec)
	if err != nil {
		t.Fatal(err)
	}
	pruneStep := prunePlan.Steps[0]
	pruneStep.ResolvedInputs = step.ResolvedInputs
	if _, err := plugin.Execute(ctx, pruneStep, invocation.Secrets, invocation.Connections, log); err == nil {
		t.Fatal("deleted VM before Kubernetes reconciliation was verified")
	}
	state.lock.Lock()
	present := state.machines[9002].exists
	state.lock.Unlock()
	if !present {
		t.Fatal("VM removed without verified cluster")
	}
	pruneStep.ResolvedInputs["ready-cluster"] = domain.ResolvedArtifact{ID: "art_ready", Type: "ClusterConnection"}
	raw, err = plugin.Execute(ctx, pruneStep, invocation.Secrets, invocation.Connections, log)
	if err != nil {
		t.Fatal(err)
	}
	health, err = plugin.Verify(ctx, pruneStep, raw, invocation.Secrets, invocation.Connections, log)
	if err != nil || health.Status != domain.HealthHealthy {
		t.Fatalf("prune verification: %+v %v", health, err)
	}
	state.lock.Lock()
	defer state.lock.Unlock()
	if !state.machines[9000].exists || state.machines[9000].node != "pve-2" || !state.machines[9001].exists || !state.machines[9003].exists || state.machines[9002].exists {
		t.Fatal("prune affected retained VM or left removed VM behind")
	}
}

func TestAKeptVMChangesItsCPUAndMemoryAndRebootsOnce(t *testing.T) {
	server, state := newTopologyServer(t, 0)
	defer server.Close()
	invocation, _ := topologyInvocation(server.URL, false)
	plugin := TopologyPlugin{SSH: fakeSSHAccess{}}
	ctx := context.Background()
	var logs []string
	log := func(_ string, message string) error {
		logs = append(logs, message)
		return nil
	}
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
	spec.ReconcileOptions = ReconcileOptions{Reconcile: true, PreviousMachineSetRef: "art_previous", MachineAccessRef: "art_access", OwnershipMarker: original.Marker, PreviousMachines: original.Machines, PlannedMachines: append([]plannedMachine{}, original.Machines...)}
	for i := range spec.PlannedMachines {
		spec.PreviousMachines[i].Node, spec.PlannedMachines[i].Node = "pve", "pve"
		spec.PlannedMachines[i].Cores, spec.PlannedMachines[i].MemoryMiB, spec.PlannedMachines[i].DiskGiB = 2, 4096, 32
	}
	spec.PlannedMachines[1].Cores, spec.PlannedMachines[1].MemoryMiB = 4, 8192
	plan, err = planTopologyReconcile(spec)
	if err != nil {
		t.Fatal(err)
	}
	machines, _ := json.Marshal(result.MachineSet)
	access, _ := json.Marshal(result.MachineAccess)
	step := plan.Steps[0]
	step.ResolvedInputs = map[string]domain.ResolvedArtifact{"previous-machines": {ID: "art_previous", Type: "MachineSet", Value: machines}, "previous-access": {ID: "art_access", Type: "MachineAccess", Sensitive: true, Value: access}}
	raw, err = plugin.Execute(ctx, step, invocation.Secrets, invocation.Connections, log)
	if err != nil {
		t.Fatal(err)
	}
	var changed topologyResult
	_ = json.Unmarshal(raw, &changed)
	if resized := changed.MachineSet.Spec.Machines[1]; resized.ID != "qemu/9001" || resized.Cores != 4 || resized.MemoryMiB != 8192 || changed.MachineAccess.Spec.PrivateKey != result.MachineAccess.Spec.PrivateKey {
		t.Fatalf("machine %+v", resized)
	}
	state.lock.Lock()
	defer state.lock.Unlock()
	if vm := state.machines[9001]; vm.cores != "4" || vm.memory != "8192" || vm.reboots != 1 || vm.tags == "" {
		t.Fatalf("VM 9001 %+v", vm)
	}
	// The other VMs keep their resources and keep running.
	if state.machines[9000].reboots != 0 || state.machines[9002].reboots != 0 {
		t.Fatal("an unchanged VM rebooted")
	}
	if !strings.Contains(strings.Join(logs, "\n"), "Setting "+spec.PlannedMachines[1].Name+" to 4 CPU cores and 8192 MiB of memory") {
		t.Fatalf("logs %v", logs)
	}
}
