package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"kubephos.dev/kubephos/internal/artifacts"
	"kubephos.dev/kubephos/internal/domain"
	"kubephos.dev/kubephos/internal/id"
	kubeconfigutil "kubephos.dev/kubephos/internal/kubeconfig"
	"kubephos.dev/kubephos/internal/nodeautoscaling"
	"kubephos.dev/kubephos/internal/plugins"
	"kubephos.dev/kubephos/internal/provisioning"
	"kubephos.dev/kubephos/internal/secrets"
	"kubephos.dev/kubephos/internal/storage"
	"kubephos.dev/kubephos/internal/workflows"
	networkinjection "kubephos.dev/kubephos/plugins/network-injection/runtime"
)

// RunClusterAutoscaling executes in the worker, never in the HTTP request process.
// A durable lease and the existing lifecycle transaction serialize mutations.
func RunClusterAutoscaling(ctx context.Context, store *storage.Store, registry *plugins.Registry, artifacts *artifacts.Client, vault *secrets.Vault) {
	var group sync.WaitGroup
	for range 2 {
		group.Add(1)
		go func() { defer group.Done(); runClusterAutoscalingSlot(ctx, store, registry, artifacts, vault) }()
	}
	group.Wait()
}
func runClusterAutoscalingSlot(ctx context.Context, store *storage.Store, registry *plugins.Registry, artifacts *artifacts.Client, vault *secrets.Vault) {
	s := &Server{store: store, registry: registry, artifacts: artifacts, vault: vault}
	lastCleanup := time.Time{}
	for ctx.Err() == nil {
		if time.Since(lastCleanup) > time.Hour {
			if err := store.CleanupPoolScalingEvents(ctx); err != nil && ctx.Err() == nil {
				slog.Error("clean pool scaling history", "error", err)
			}
			lastCleanup = time.Now()
		}
		a, err := store.ClaimPoolAutoscaler(ctx, id.New("lease"))
		if err == nil {
			check, cancel := context.WithTimeout(ctx, 4*time.Minute)
			status, message := s.evaluatePoolAutoscaling(check, a)
			cancel()
			done, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if err = store.FinishPoolAutoscaler(done, a, status, message); err != nil {
				slog.Error("record pool autoscaling evaluation", "error", err)
			}
			stop()
			continue
		}
		if !errors.Is(err, storage.ErrNotFound) && ctx.Err() == nil {
			slog.Error("claim pool autoscaling evaluation", "error", err)
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func readPoolSnapshot(ctx context.Context, kubeconfig, cluster, pool string) (nodeautoscaling.Snapshot, error) {
	nodes, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "get", "nodes", "-o", "json")
	if err != nil {
		return nodeautoscaling.Snapshot{}, errors.New("Could not read cluster nodes.")
	}
	pods, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "get", "pods", "-A", "-o", "json")
	if err != nil {
		return nodeautoscaling.Snapshot{}, errors.New("Could not read cluster pods.")
	}
	return nodeautoscaling.SnapshotFromKubernetes(nodes, pods, cluster, pool)
}
func autoscalingMember(saved managedKubernetesClusterInput, name string) (managedKubernetesClusterInput, int, error) {
	if saved.Mode != "multi" {
		if name != "" {
			return saved, 0, errors.New("Pool cluster no longer exists.")
		}
		return saved, 0, nil
	}
	for index, m := range saved.Members {
		if m.Name == name {
			return m, index, nil
		}
	}
	return saved, 0, errors.New("Pool cluster no longer exists.")
}
func (s *Server) evaluatePoolAutoscaling(ctx context.Context, a storage.PoolAutoscaler) (string, string) {
	resource, err := s.store.GetManagedResource(ctx, a.ClusterID)
	if err != nil {
		return "blocked", "Cluster is unavailable."
	}
	if resource.Status != "ready" {
		if strings.HasSuffix(resource.Status, "failed") {
			return "blocked", "The cluster lifecycle failed. Review Activity before retrying."
		}
		return "waiting", "Waiting for the cluster lifecycle to finish."
	}
	available, err := s.store.PoolAutoscalingAvailable(ctx, resource.ID)
	if err != nil {
		return "error", "Could not verify cluster activity."
	}
	if !available {
		return "paused", "Autoscaling is paused during benchmarks and maintenance."
	}

	var saved managedKubernetesClusterInput
	if json.Unmarshal(resource.Spec, &saved) != nil {
		return "error", "Saved cluster configuration is invalid."
	}
	member, index, err := autoscalingMember(saved, a.Member)
	if err != nil {
		_ = s.store.RetirePoolAutoscaler(ctx, a)
		return "blocked", err.Error()
	}
	connections, err := s.clusterConnections(ctx, resource)
	if err != nil || index >= len(connections) {
		return "error", "Verified cluster access is unavailable."
	}
	connection := connections[index]
	if a.CordonedNode != "" {
		if err = releaseAutoscalingCordon(ctx, connection.Kubeconfig, a.CordonedNode, a.CordonedOwner); err != nil {
			return "error", "Could not recover a node reserved by an earlier scaling evaluation."
		}
		if err = s.store.ReleaseAutoscalingNode(ctx, a, a.CordonedNode); err != nil {
			return "error", "Could not release the node reservation."
		}
		return "waiting", "Recovered the previous scaling node reservation."
	}
	if !a.Enabled {
		return "disabled", ""
	}
	if a.LastScaledAt != nil && time.Since(*a.LastScaledAt) < time.Duration(a.CooldownSeconds)*time.Second {
		return "cooldown", "Waiting for the scaling cooldown."
	}
	poolIndex := slices.IndexFunc(member.ApplicationPools, func(p managedNodePoolInput) bool { return p.Name == a.Pool })
	if poolIndex < 0 {
		_ = s.store.RetirePoolAutoscaler(ctx, a)
		return "blocked", "Application pool no longer exists."
	}
	pool := member.ApplicationPools[poolIndex]
	if err = a.Settings.Validate(pool.Count); err != nil {
		return "blocked", err.Error()
	}
	policy, err := s.store.GetClusterAutoscaler(ctx, a.PolicyID)
	if err != nil {
		return "blocked", "Cluster autoscaler policy is unavailable."
	}
	snapshot, err := readPoolSnapshot(ctx, connection.Kubeconfig, member.Name, pool.Name)
	if err != nil {
		return "error", err.Error()
	}
	if snapshot.CurrentNodes != pool.Count || slices.ContainsFunc(snapshot.Nodes, func(n nodeautoscaling.Node) bool { return !n.Ready || n.Unschedulable }) {
		return "waiting", "Waiting for every pool node to be ready and schedulable."
	}
	snapshot.MinNodes, snapshot.MaxNodes = a.MinNodes, a.MaxNodes
	params := map[string]any{}
	_ = json.Unmarshal(policy.Parameters, &params)
	overrides := map[string]any{}
	_ = json.Unmarshal(a.Parameters, &overrides)
	for key, value := range overrides {
		params[key] = value
	}
	snapshot.Parameters, _ = json.Marshal(params)
	decision := nodeautoscaling.PendingDecision(snapshot)
	if policy.Kind == "custom-image" && snapshot.CurrentNodes >= snapshot.MinNodes {
		decision, err = runCustomNodePolicy(ctx, connection.Kubeconfig, policy, snapshot)
		if err != nil {
			return "error", err.Error()
		}
	}
	if decision.DesiredNodes < snapshot.MinNodes || decision.DesiredNodes > snapshot.MaxNodes {
		return "blocked", "Policy decision exceeds pool bounds."
	}
	// One VM per operation limits impact and preserves a deterministic trailing-node removal.
	if decision.DesiredNodes > pool.Count+1 {
		decision.DesiredNodes = pool.Count + 1
	}
	if decision.DesiredNodes < pool.Count-1 {
		decision.DesiredNodes = pool.Count - 1
	}
	if decision.DesiredNodes >= pool.Count {
		if _, err = s.store.ObservePoolScaleDown(ctx, a, false); err != nil {
			return "waiting", "Autoscaling settings changed."
		}
	}
	if decision.DesiredNodes == pool.Count {
		return "idle", decision.Reason
	}
	if err := networkinjection.CheckTopologySupport(ctx, func(ctx context.Context, stdin []byte, args ...string) (string, error) {
		raw, err := kubeconfigutil.RunKubectl(ctx, connection.Kubeconfig, stdin, args...)
		return string(raw), err
	}); err != nil {
		return "blocked", err.Error()
	}
	if decision.DesiredNodes < pool.Count {
		target := fmt.Sprintf("%s-%s-%d", member.Name, pool.Name, pool.Count)
		if !nodeautoscaling.CanRemove(snapshot, target) {
			_, _ = s.store.ObservePoolScaleDown(ctx, a, false)
			return "blocked", "Scale-down requires an empty trailing pool node."
		}
		stable, e := s.store.ObservePoolScaleDown(ctx, a, true)
		if e != nil {
			return "waiting", "Autoscaling settings changed."
		}
		if !stable {
			return "cooldown", "Waiting for the empty-node cooldown."
		}
		nodeIndex := slices.IndexFunc(snapshot.Nodes, func(n nodeautoscaling.Node) bool { return n.Name == target })
		patch, e := autoscalingCordonPatch(snapshot.Nodes[nodeIndex], a.LeaseID)
		if e != nil {
			return "blocked", e.Error()
		}
		if err = s.store.ReserveAutoscalingNode(ctx, a, target); err != nil {
			return "waiting", "Autoscaling settings changed."
		}
		if _, err = kubeconfigutil.RunKubectl(ctx, connection.Kubeconfig, nil, "patch", "node", target, "--type=json", "-p", string(patch)); err != nil {
			return "error", "The selected node changed before it could be cordoned."
		}
		queued := false
		defer func() {
			if !queued {
				cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if e := releaseAutoscalingCordon(cleanup, connection.Kubeconfig, target, a.LeaseID); e == nil {
					_ = s.store.ReleaseAutoscalingNode(cleanup, a, target)
				}
			}
		}()
		fresh, e := readPoolSnapshot(ctx, connection.Kubeconfig, member.Name, pool.Name)
		if e != nil {
			return "error", "Could not verify the node after cordoning."
		}
		nodeIndex = slices.IndexFunc(fresh.Nodes, func(n nodeautoscaling.Node) bool { return n.Name == target })
		if nodeIndex < 0 || fresh.CurrentNodes != snapshot.CurrentNodes || !fresh.Nodes[nodeIndex].Ready || fresh.Nodes[nodeIndex].WorkloadPods > 0 {
			return "blocked", "The selected node changed or received workloads before scale-down."
		}
		err = s.queuePoolResize(ctx, resource, saved, member, index, poolIndex, a, decision)
		if err != nil {
			return "error", err.Error()
		}
		queued = true
	} else {
		err = s.queuePoolResize(ctx, resource, saved, member, index, poolIndex, a, decision)
		if err != nil {
			return "error", err.Error()
		}
	}
	return "scaling", decision.Reason
}

func (s *Server) queuePoolResize(ctx context.Context, resource domain.ManagedResource, saved, member managedKubernetesClusterInput, index, poolIndex int, a storage.PoolAutoscaler, decision nodeautoscaling.Decision) error {
	connectionID := member.ConnectionID
	if connectionID == "" {
		connectionID = resource.ConnectionID
	}
	release, err := s.store.LockProvisioning(ctx, connectionID)
	if err != nil {
		return errors.New("Another provisioning operation is reserving capacity.")
	}
	defer release()
	pipeline, err := s.store.GetPipeline(ctx, resource.PipelineID)
	if err != nil {
		return errors.New("Cluster workflow is unavailable.")
	}
	definition := clusterProvisioningStages(pipeline.Definition)
	prefix := ""
	if saved.Mode == "multi" {
		prefix = fmt.Sprintf("c%d-", index+1)
	}
	verified, failure := s.verifiedTopology(ctx, resource, prefix+"machines")
	if failure != nil {
		return errors.New("Verified VM ownership is unavailable.")
	}
	pools := slices.Clone(member.ApplicationPools)
	previous := pools[poolIndex].Count
	pools[poolIndex].Count = decision.DesiredNodes
	change := clusterTopologyChange{ApplicationPools: pools, MachineNodes: member.MachineNodes, MachineStorages: member.MachineStorages}
	if decision.DesiredNodes > previous {
		template := member.TemplateID
		if template == "" {
			template = saved.TemplateID
		}
		inventory, _, err := s.provisioningInventory(ctx, connectionID, template, true)
		if err != nil {
			return errors.New("Could not verify free Proxmox VM IDs and addresses.")
		}
		// Reconciled machines may be outside the original consecutive allocation.
		for _, vm := range verified.machines {
			inventory.VMIDs[vm.VMID] = true
			inventory.AddNetwork(provisioning.Network{Address: vm.Address})
		}
		value, err := inventory.Suggest(1, provisioning.Network{Address: member.AddressStart, PrefixLength: member.PrefixLength, Gateway: member.Gateway, DNSServer: member.DNSServer})
		if err != nil || value.Address == "" {
			return errors.New("No free VM ID and IP address are available in the cluster subnet.")
		}
		change.NewVMIDStart, change.NewAddressStart = value.VMID, value.Address
	}
	desired, machines, err := maintenanceMachines(member, change, verified.machines, stageMachineNode(definition, prefix+"machines"))
	if err != nil {
		return err
	}
	definition, err = withTopologyMaintenance(definition, prefix, verified, member, desired, machines, decision.DesiredNodes < previous)
	if err != nil {
		return err
	}
	// Only automated pool resizing uses the live-network coordination hook.
	for i := range definition.Stages {
		if definition.Stages[i].ID == prefix+"kubernetes" {
			var spec map[string]any
			if json.Unmarshal(definition.Stages[i].Spec, &spec) != nil {
				return errors.New("Kubernetes configuration is invalid.")
			}
			spec["autoscaling"] = true
			definition.Stages[i].Spec, _ = json.Marshal(spec)
		}
	}
	next := desired
	name := "maintain-"
	if saved.Mode == "multi" {
		next = saved
		next.Members = slices.Clone(saved.Members)
		next.Members[index] = desired
		name = memberMaintenancePipelineName
	}
	previousRun, err := s.store.GetPipelineRun(ctx, resource.PipelineRunID)
	if err != nil {
		return errors.New("Cluster lifecycle is unavailable.")
	}
	definition.MaxParallelStages = 1
	planned, reused, failure := s.membershipPipelineContext(ctx, resource, previousRun, definition, name)
	if failure != nil {
		return errors.New("Could not validate the pool scaling workflow.")
	}
	reused = slices.DeleteFunc(reused, func(stage string) bool { return stage == prefix+"machines" || stage == prefix+"kubernetes" })
	// Check only changed machine effects live. Reused storage and platform stages
	// must not be preflighted as new installations against their own resources.
	for _, stage := range definition.Stages {
		if stage.ID != prefix+"machines" {
			continue
		}
		stage.DependsOn = nil
		_, failure = s.validatedManagedPipeline(ctx, resource.WorkspaceID, domain.PipelineDefinition{Stages: []domain.PipelineStage{stage}, Result: domain.PipelineOutput{Stage: stage.ID, Output: "machine-set"}})
		if failure != nil {
			return errors.New("Proxmox capacity or VM ownership validation failed.")
		}
	}
	if planned.Hash, err = workflows.Fingerprint(planned.Definition, planned.Resolution); err != nil {
		return err
	}
	run := pipelineRunForManagedPipeline(planned, "Maintain "+resource.Name+": autoscale "+a.Pool)
	raw, _ := json.Marshal(next)
	err = s.store.CreatePoolScaling(ctx, resource.ID, resource.PipelineRunID, raw, planned, run, reused, storage.PoolScaleGuard{ExpectedSpec: resource.Spec, Autoscaler: a, Previous: previous, Desired: decision.DesiredNodes, Reason: strings.TrimSpace(decision.Reason)})
	if errors.Is(err, storage.ErrConflict) {
		return errors.New("Cluster activity or autoscaling settings changed; the decision was discarded.")
	}
	if err != nil {
		return errors.New("Could not queue the pool scaling operation.")
	}
	return nil
}

const autoscalingCordonOwner = "kubephos.dev/autoscaling-owner"

func autoscalingCordonPatch(node nodeautoscaling.Node, owner string) ([]byte, error) {
	if owner == "" || node.Unschedulable || node.ResourceVersion == "" || node.Annotations[autoscalingCordonOwner] != "" {
		return nil, errors.New("The selected node is already cordoned or reserved.")
	}
	patch := []map[string]any{{"op": "test", "path": "/metadata/resourceVersion", "value": node.ResourceVersion}, {"op": "add", "path": "/spec/unschedulable", "value": true}}
	if len(node.Annotations) == 0 {
		patch = append(patch, map[string]any{"op": "add", "path": "/metadata/annotations", "value": map[string]string{autoscalingCordonOwner: owner}})
	} else {
		patch = append(patch, map[string]any{"op": "add", "path": "/metadata/annotations/kubephos.dev~1autoscaling-owner", "value": owner})
	}
	return json.Marshal(patch)
}
func releaseAutoscalingCordon(ctx context.Context, kubeconfig, node, owner string) error {
	if owner == "" {
		return errors.New("Node reservation ownership is unavailable.")
	}
	raw, err := kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "get", "node", node, "--ignore-not-found", "-o", "json")
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var n struct {
		Metadata struct {
			ResourceVersion string
			Annotations     map[string]string
		}
		Spec struct{ Unschedulable bool }
	}
	if json.Unmarshal(raw, &n) != nil {
		return errors.New("Could not read the reserved node.")
	}
	if n.Metadata.Annotations[autoscalingCordonOwner] != owner {
		return nil
	}
	patch, _ := json.Marshal([]map[string]any{{"op": "test", "path": "/metadata/resourceVersion", "value": n.Metadata.ResourceVersion}, {"op": "test", "path": "/metadata/annotations/kubephos.dev~1autoscaling-owner", "value": owner}, {"op": "add", "path": "/spec/unschedulable", "value": false}, {"op": "remove", "path": "/metadata/annotations/kubephos.dev~1autoscaling-owner"}})
	_, err = kubeconfigutil.RunKubectl(ctx, kubeconfig, nil, "patch", "node", node, "--type=json", "-p", string(patch))
	return err
}
