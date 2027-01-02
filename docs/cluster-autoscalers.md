# Cluster autoscalers

Cluster autoscalers control the number of VMs in individual application pools.
Pod autoscalers continue to control application replicas independently.
Existing clusters keep their fixed pool sizes until an administrator enables a
policy. Control plane and management pools cannot autoscale.

## Configure a pool

1. Open a ready Kubernetes cluster and select **Edit → Node pools → Pools**.
2. Select an application pool and open **Autoscaling**.
3. Enable autoscaling and choose **Pending Pods (Default)** or a custom catalog
   policy. Set the bounds and timing, then save from **Review**.

The default policy is always available without creating a catalog entry. It does
not enable autoscaling on any pool automatically. Custom images are registered in
**Catalog → Cluster autoscalers**; the catalog creates custom policies only. Each
multi cluster member has independent pools.

The cluster detail's **Autoscaling** tab shows settings, status and activity in
read-only mode. Installed components are changed under the **Components** step of **Edit**.

The maximum must be at least the pool's existing node count. The minimum may be
higher: KubePhos brings the pool to that minimum one node at a time, even without
pending pods, before consulting a custom policy. The minimum is at least one node.
The combined pool maxima and fixed system nodes
must fit the current provider limit of 12 nodes per cluster member.

The check interval is 30–3600 seconds. The cooldown is 60–86400 seconds and limits
repeated scaling. A node must remain empty for the cooldown before removal.
KubePhos changes one node per operation, preserves existing VM identities and
uses verified lifecycle ownership. Scale-up allocates a free VMID and IPv4 address
on the member's Proxmox connection and joins the new node. Scale-down cordons and
rechecks the trailing node before the existing drain and VM cleanup workflow.
If another operation or a configuration change intervenes, the decision is
rejected and evaluated again later.

**Activity** lists the 50 most recent scaling operations. Decision records are
retained for 30 days; infrastructure operation logs and ownership follow the
normal lifecycle history. A failed infrastructure workflow requires review and
an explicit retry; the controller does not repeatedly recreate failed VMs.

## Pending-pod policy

This included policy adds a node when Kubernetes reports an unschedulable pod
whose `nodeSelector` explicitly names this pool using `kubephos.dev/pool`.
Unrelated or unassigned demand does not trigger scale-up in every pool.

It removes a trailing node only when no live non-DaemonSet pods remain on it.
Unmanaged pods, system pods and terminating pods count as workloads too.
Requests and limits on applications are not changed by this feature.

This is KubePhos's initial conservative policy, not the upstream Kubernetes
Cluster Autoscaler scheduling simulator. It does not evaluate arbitrary affinity,
volume or taint constraints to prove that a new node will fit a pending pod.

## Custom images

An administrator can register a versioned OCI image. The image's entrypoint reads
`KUBEPHOS_SCALING_INPUT` and prints exactly one JSON object on stdout:

```json
{"desiredNodes": 3, "reason": "Additional capacity is needed"}
```

A decision must stay within the pool bounds. KubePhos applies at most one node of
the requested change per operation, and its empty-node removal rule applies to
custom policies too. Return the current size to make no change.

The input contract has `apiVersion: kubephos.dev/v1alpha1` and contains:

- `cluster`, `pool`, `currentNodes`, `minNodes` and `maxNodes`;
- `nodes`, with labels, readiness, scheduling state, live workload count and
  allocatable/requested CPU and memory (millicores and bytes);
- unschedulable `pendingPods`, including namespace, name and node selectors;
- `parameters`, combining catalog defaults with the pool's overrides.

For example, the following entrypoint adds one node for pending pods explicitly
assigned to its pool and otherwise keeps the current size:

```python
import json
import os

state = json.loads(os.environ["KUBEPHOS_SCALING_INPUT"])
pending = any(
    pod["nodeSelector"].get("kubephos.dev/pool") == state["pool"]
    for pod in state["pendingPods"]
    if pod.get("nodeSelector")
)
desired = min(state["maxNodes"], state["currentNodes"] + 1) if pending else state["currentNodes"]
print(json.dumps({"desiredNodes": desired, "reason": "Pending-pod evaluation"}))
```

Decision jobs run on management nodes in a dedicated namespace. They use UID/GID
10001, a read-only root filesystem, a bounded writable `/tmp`, and no mounted
service-account token. They receive no Proxmox or Kubernetes credentials. Jobs
have a 90-second deadline, no automatic job retries and a 16 KiB output limit.
Finished jobs are deleted; Kubernetes TTL cleanup also covers worker interruption.
The custom image must support these runtime restrictions and be pullable from the
cluster. Write diagnostics to stderr and keep stdout for the decision.

Catalog policies cannot be changed while enabled on a pool. Disable the affected
pools before editing a shared policy, or create a separate policy for new behavior.

## Experiments

Enabled policies remain active during experiment initialization, manual waiting
and measured traffic, including repeated runs and suites. Pool sizes are not
silently reset between runs; each execution uses the capacity managed by its
pool policies. Benchmarks and other infrastructure maintenance still pause
scaling. Unrelated manual maintenance remains blocked during experiments.

New nodes join with a scheduling taint. KubePhos updates the active network
profiles and waits for every affected shaper to acknowledge the new topology
before releasing the node. Existing shapers are updated in place; network phases
keep the experiment's original start time. Network installation, cleanup and
node reconciliation are serialized using a renewable Kubernetes lease.
A failed reconciliation retains the new node behind its scheduling gate and
reports the failure in Activity.

Policy and pool configuration are included in instance transfers. Imported pool
policies are disabled until an administrator enables them on the destination.
User accounts, transient leases, cordons and decision history are not transferred.
