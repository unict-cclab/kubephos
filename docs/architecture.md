# Architecture and configuration

## Alert rules

Administrators manage rules in **Administration → Alert rules**. Resource selectors
can include all current and future resources of a type or specific resources.
The first condition type is availability: selected states, at least one/all/at least
N resources, and a persistence period. Availability uses the existing monitor:
failures need two consecutive checks; checks older than three minutes are unknown.
Resources are monitored after provisioning completes. Unknown observations do not
resolve an incident unless the condition can be evaluated conclusively.

Rules, pending durations and incident sequences are stored in PostgreSQL. The
worker evaluates them every 30 seconds; transactions prevent duplicate incidents
across workers. Notifications use the existing Telegram outbox and retries. Only
enabled users who linked Telegram and enabled notifications can be recipients;
eligibility is checked both when saving and delivering. Optional resolution
notifications use the same incident lifecycle. Pausing or deleting a rule cancels
its queued notifications. Experiment notification preferences remain independent.

Condition definitions are typed under `internal/alerting`; evaluators produce a
generic observation consumed by incident reconciliation in storage. Adding a
condition requires its validation, evaluator and form fields, while persistence,
recipient handling and delivery remain shared. The built-in monitor cannot send
alerts while KubePhos itself is stopped.

## Services

| Service | Responsibility |
| --- | --- |
| App | API, web UI, authentication proxy, CLI and validation |
| Worker | Background infrastructure operations and experiments |
| PostgreSQL | Durable configuration, state, history and logs |
| SeaweedFS | Generated artifacts, datasets and figures |
| Keycloak | User credentials and browser authentication |
| Liquibase | Ordered database migrations before startup |
| Auth sync | One-shot update of managed Keycloak client settings, and of the limit on password attempts, before startup |

App, worker and the migration-files helper use the same KubePhos image. Persistent
volumes belong to the installation's Compose project. The installer generates a
unique project name; development explicitly uses `kubephos-dev`.

Plugins provide infrastructure, application, placement, load and monitoring
capabilities through versioned contracts in `contracts/` and `plugins/`.
Applications are declared in `catalog/applications/`. Managed component versions
are defined in `internal/managedcomponents/components.go`.

## Installation settings

The installer asks only for the installation path, browser URL and image version
when their defaults are unsuitable. It generates the database password, OIDC
client secrets and Keycloak bootstrap password. Internal service URLs, directories,
realm names and client IDs are fixed by the installed Compose configuration.

The `.env.example` file documents the generated settings; it is not a usable
configuration until the secret fields are populated. The updater synchronizes OIDC client secrets. Database and Keycloak
administrator passwords must also be changed in their persisted accounts; editing
`.env` alone does not rotate those passwords.

The public URL must match the browser URL because it determines authentication
callbacks. After editing it, run the installed `update.sh` to synchronize Keycloak
and restart the services. The application listens on all host interfaces;
`KUBEPHOS_PORT` controls the published port.

## Advanced execution settings

Core CLI settings remain available for non-Compose integrations in
`internal/config/config.go`. Worker concurrency and poll interval use built-in
defaults; change them only for a measured operational need, with a Compose override
setting `KUBEPHOS_WORKER_CONCURRENCY` and `KUBEPHOS_WORKER_POLL_INTERVAL`.

Remote OCI plugin execution is optional. To enable it, add
`deploy/compose.plugins.yaml` after the base Compose file and configure the remote
runtime host, CA, client certificate and private key. Mount certificate files
read-only through your own override when paths are used. The same settings must
reach both app and worker. `KUBEPHOS_PLUGIN_ALLOWED_REGISTRIES` restricts image
sources; `KUBEPHOS_BUILD_ALLOWED_GIT_HOSTS` defaults to `github.com`.

These advanced settings are intentionally absent from the basic installer.
Managed clusters, Harbor, NFS and cloud images are configured in the UI rather
than global environment variables.

Proxmox VMIDs are scoped to a connection in the infrastructure ledger. Independent
Proxmox clusters can reuse the same VMID; nodes within one Proxmox cluster share
one VMID space. Allocation checks still read the whole selected Proxmox cluster.
Existing managed ledger rows are migrated using their provisioning provenance;
plugin plans and machine artifacts retain their original local resource IDs.

New single and multi clusters use K3s `v1.36.5+k3s1`, which includes the
[cloud-controller RBAC startup guard](https://github.com/k3s-io/k3s/issues/7328).
Updating KubePhos does not upgrade running clusters. Node maintenance retains the
installed release, including existing `v1.36.0+k3s1` clusters, and requires all
nodes to run that same release. Failed bootstrap attempts collect bounded,
credential-free systemd, disk and failure-category diagnostics before cleanup.

Managed NFS storage uses `kubephos/<installation marker>/<PV name>` for each
volume directory. This isolates clusters sharing the same export and PVCs
recreated under the same namespace and name. Existing PVs retain their original
paths; changing the provisioning rule does not migrate their data.

New multi cluster provisioning and full Retry workflows overlap two to four member
setups according to the number of Proxmox servers in the saved VM placement. Explicit dependencies preserve each member's installation order, serialize
VM cloning stages, and wait for all members before connecting ClusterMesh. Retry
cleanup completes before new VM creation. On failure or cancellation, active
branches are stopped before final status or reverse-order cleanup. Existing saved
workflows remain sequential unless regenerated by a full Retry. Experiments keep
their existing sequential execution.

Pipeline coordination respects the configured worker poll interval between checks
of the same run, allowing other eligible runs to be followed without busy polling.
Bootstrap tests one small mirrored image on every node and prepares larger image
probes once on a management node. Final verification checks configuration, TLS and
access without repeating downloads. Cilium profiles skip Istio image probes and
Istio/Kiali chart downloads. The NFS mount/write/read test is retained; only its
temporary probe pod uses a one-second termination grace period.

ClusterMesh peers and their CA bundle are persisted in a managed Kubernetes Secret
referenced by `HelmChartConfig/cilium`. This keeps the K3s Helm controller's desired
configuration aligned with the Cilium CLI, including after reconciliation or agent
replacement. Existing user values remain intact. Readiness requires all expected
remote configurations before the CLI connection check; an empty, healthy `0/0`
mesh is not accepted. Disconnect persists the empty membership as well.

Cluster Retry keeps the saved settings and resource identity. It validates and
removes resources left by the previous attempt before provisioning again with
the current plugins. When a deletion or a Retry deletes a cluster's machines, it
does not remove K3s, storage, observability, platform components or the mesh from
them first: those cleanups only reach the machines about to be deleted, so the
machines do not have to be running. They still run when the machines stay, or when
the cluster runs on machines KubePhos did not create. Retry is blocked during active experiments or lifecycle
operations; previous attempts remain available in the history.
If only the final ClusterMesh stage fails, Retry reuses the completed operations
and verified outputs, and runs only the mesh stage. No VM or storage replacement
is performed in that case.

A multi cluster environment whose creation or recreation failed elsewhere resumes
from its failed stages. Retry reuses every completed stage, so healthy members and
the completed stages of the failed member stay as they are; it removes what the
failed or interrupted stages left, the last one first, then runs them and the mesh
again. Cleanups a previous attempt left unfinished run first, on what they were
removing. It starts over instead when nothing completed or when the saved workflow
no longer has the same stages and plugins. Single clusters and failed maintenance
always start over.

## Portable state archives

Administrator-only state transfer uses a password-encrypted `.kps` archive.
`internal/storage/transfer.go` explicitly lists portable tables and follows
infrastructure operation/artifact dependencies; experiment execution data and
identity tables are excluded. Database migration checksums must match before an
import. Extend this table list and the transfer integration tests when adding
new persistent configuration; incompatible archive shapes need a new format
version.

The archive contains decrypted infrastructure credentials only inside its
authenticated encryption envelope. Import re-encrypts credentials and sensitive
artifacts with the destination vault, preserves resource IDs, remaps configuration
ownership, and keeps installation secrets and Keycloak state untouched. Metadata
is committed in one transaction after object uploads; cleanup directories are
registered in the artifact deletion outbox before uploading and removed from the
outbox in the same transaction on success. Failed or interrupted imports leave
retryable object cleanup, rather than partially imported resources.

Managed node bootstrap persists minimum inotify limits (8192 instances and
1048576 watches per user) before installing Kubernetes, preserving larger
existing limits. This leaves room for Cilium and the managed monitoring agents
when their workloads restart or roll out.
