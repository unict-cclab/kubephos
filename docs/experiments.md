# Experiments

## Configure and run

1. Add a Proxmox connection in **Infrastructure**.
2. Create a VM template, Harbor registry and NFS server.
3. Create a single Kubernetes cluster and wait until it is ready.
4. In **Configurations**, choose an application or external destination, then
   configure monitoring, load, network conditions and optional placement strategies.
5. Run the configuration, or combine two to eight compatible configurations in a suite.
6. Follow execution in **Runs** and inspect **Statistics**, **Plots** and **Export**.

### Compare autoscalers, schedulers or deschedulers

To compare two strategies, for example two autoscalers, measure each one with the
same application, cluster and load, then compare the results:

1. In **Catalog**, open **Autoscalers** (or **Schedulers**, **Deschedulers**) and check
   that both strategies are there and ready. Administrators add one with **Add
   autoscaler**, setting its interval, minimum and maximum replicas and configuration.
   To run your own autoscaler, see [Autoscaler controllers](autoscaler-controller.md).
2. In **Configurations**, create a **Single experiment** for the first strategy:
   choose the application, cluster, monitoring and load profile, then, under
   **Scheduling and scaling settings → Autoscaler**, choose **Add autoscaler**, pick
   the strategy and the services it scales.
3. Clone that configuration and change only the autoscaler, so both measure the same
   load. A configuration without an autoscaler gives a baseline.
4. Create a **Comparison** configuration that combines them (two to eight), set the
   repetitions, labels and colors, and run it. Its runs execute one after the other.
5. Follow the runs in **Runs**. **All executions** shows one mean curve per strategy
   with its spread; **Statistics** compares throughput, response-time percentiles,
   failures, replicas and resource use.
6. To compare experiments that have already run, open **Comparisons** and choose
   **Add experiments**: no new run is needed.

Use several repetitions per strategy: differences within the spread between runs are
not meaningful.

Run names are suggested as `configuration-DD/MM/YYYY-HH:mm` and remain editable.

In run details, **Configuration** opens the associated configuration.
**ClusterLens** is available while the experiment is running and opens the cluster
with the selected execution’s namespace; from
**All executions**, it uses the active execution or the most recently started one.

A suite saves configuration order, repetitions, plot labels and colors. Runs execute
sequentially. Starting an experiment freezes its complete configuration: later edits
do not change recorded settings or results. Single configurations referenced by a
suite cannot be deleted until that reference is removed.

**Namespace** is optional: leaving it empty keeps the generated namespace behavior.
A named application namespace is deleted and recreated before every run, then
removed during cleanup. System and platform namespaces are protected. Concurrent
runs cannot share a named namespace on the same cluster.

**Start mode** defaults to **Automatic**. Choose **Manual**
to deploy the application and configured components first. The run becomes
**Initialized** and waits while you prepare any external orchestration tooling.
Select **Start** in the experiment detail or use the play button in the list to begin the load and measurement
window. **Wait for my Start** (`manualStartScope`) chooses which repetitions wait:
`first` (default, also for configurations saved before the setting existed) pauses
only the first run of each configuration (the pilot run when enabled, otherwise
run 1); later repetitions start by themselves after the rest interval. `every`
pauses every repetition separately, including runs inside a suite. The choice is
saved with the configuration and can be overridden when starting an execution
(`/experiments/start`, `/experiment-instances`, `/experiment-suites`); it is
frozen on each run when the experiment is queued. You can
stop a waiting experiment to clean up its resources. Editing the configuration
changes future executions; existing experiments keep their saved settings.

**Rest between runs** (`restSecondsBetweenTrials`, 0–3600 s, default 0) delays
each run after the previous one, including its cleanup, has finished. The next run
is scheduled for later instead of occupying a worker. **Pilot run**
(`firstTrialPilot`) adds a warm-up run before each configuration's runs, at
position 0: it absorbs image pulls and cold caches and is excluded from
statistics and comparisons.

When cleanup fails after a run has produced its verified results, the run stays
completed with its data and shows a cleanup warning. Because the environment may
not be clean, later runs of the experiment are not started and the experiment
is marked failed. Queued experiments targeting the same cluster wait until the
failed cleanup is resolved. Temporary Kubernetes connectivity failures and worker
interruptions trigger up to three cleanup-only retries, at least 30 seconds apart; measurement is never
repeated automatically. Ownership and authorization errors require intervention.

**Application → Istio** enables injection by default for HTTP applications, with
per-service overrides. Native TCP applications retain their default opt-out.
Cilium multi cluster groups do not use Istio.

**Application → Istio → Data plane → Ambient** enrolls the whole application
namespace in Istio ambient mode instead of injecting sidecars: ztunnel carries the
traffic and one waypoint per namespace reports request metrics, so request rate and
P95 statistics stay available. Per-service injection and proxy resources do not apply.
The first ambient run on a cluster installs istio-cni, ztunnel and the ambient
control plane profile, which then stay installed; sidecar experiments are unaffected.
Clusters must pull `registry.istio.io/release/install-cni` and `ztunnel` through the
managed Harbor, which copies the Istio images from `docker.io/istio` since Istio retired
its Google Cloud registries: Harbors created before ambient support need
`kubephos release harbor-profile-sync <harbor-resource-id>` once.

Monitoring follows Load profile. Network conditions can remain static
or use phases with individual latency, jitter, bandwidth, packet loss and directed
link overrides. Phase durations must sum to the load profile duration. A phase
without effects restores the unshaped channel. Network and load profiles share
the same start time; setup and readiness checks do not consume phase time.
New zone and cluster links are bidirectional by default; disable **Bidirectional**
to configure one direction. Existing links retain their saved direction. Latency
is added per direction, so a symmetric link with X ms adds approximately 2X ms
to the round-trip time. Bandwidth limits are entered in Mbps (megabits per second),
including decimal values. Existing limits keep their original effective bandwidth.
Workload, traffic distribution and network phases can be cloned independently.
Sinusoidal workload phases use minimum and maximum requests per second, with
minimum >= 0 and maximum > minimum. Period and phase offset retain their meaning.
Existing baseline/amplitude profiles keep their original curve until their range
is edited.

Autoscalers and deschedulers start once the application is ready, before the load.
When an application loads its own data first, as Social Network does with its social
graph, KubePhos also waits one minute after the loading, so that an autoscaler does not
scale on it.

While a run waits for its workloads, a pod the scheduler rejects on every node
ends the wait early instead of after the ten-minute readiness timeout. Placement
constraints that no node satisfies (node selector, affinity, taints) fail the run
after 30 seconds; a shortage of CPU or memory fails it after two minutes, because
terminating pods can still free capacity. The error names the pod and the
scheduler's reason.

To delete several runs at once, choose **Select** in **Runs**, tick the completed
runs (or click their rows) and delete them together. Active runs and runs you do
not manage cannot be selected; **Cancel** or Escape leaves the selection.

To follow a run live, choose **Live dashboard** in the header of a run in progress.
KubePhos installs or updates the dashboard in the cluster's managed Grafana, in the
KubePhos folder, then opens it on the run's namespace from its start, refreshing
every ten seconds: load generator throughput, failures, response-time percentiles
and SLO compliance, per-service Istio metrics, ready replicas and scaling events,
pod phases (including Pending and unschedulable pods), and CPU, memory and node
usage. This works on clusters created before the dashboard existed. **Live
experiment** in the cluster details opens the same dashboard on the namespace
currently receiving load. Single clusters only; the KubePhos host must reach the
cluster's Grafana port, as for the other cluster dashboards.

Multi cluster provisioning uses Cilium ClusterMesh. Running experiments on a
multi cluster group awaits the multicluster deployment integration.

## Access and sharing

Configurations and experiments are private by default. Owners and administrators
can share read access with selected users or all signed-in users. Sharing an
experiment also grants access to its configuration and comparative source
configurations. Revocation removes inherited access unless another share grants it.

Sharing a configuration does not share its experiments or grant cluster access.
Recipients cannot edit, delete, execute or reshare another user's resources.
Sensitive artifacts are not available through ordinary result downloads.

Each person runs one experiment at a time on a cluster: a second one on the same
cluster waits in the queue. Experiments on different clusters run at the same time.
The same experiment configuration runs once at a time on a cluster, whoever starts
it: a second start waits until the first run ends.

## Applications and resources

CPU and memory requests/limits are optional across the catalog. Empty fields omit
these settings from application containers, init containers and auxiliary jobs.
Service overrides inherit the shared values. Kubernetes admission policies may
supply namespace defaults; a limit without a request becomes the request.

Online Boutique also offers **Use upstream requests and limits**. When enabled, every
container keeps the CPU and memory requests and limits of the pinned upstream
manifests, and explicit values replace only the fields they set. A request above the
upstream limit of the same resource is rejected; set the limit as well.

**Application → Placement** shows the generated manifest's default node selector
and tolerations, alongside the shared custom settings. Defaults remain read-only
and are never copied into the saved overrides. Application pool forms and cluster
details also show the managed labels and taints: `kubephos.dev/pool` identifies the
pool, `kubephos.dev/role` its role, and placement uses a zone or cluster label.

Configuration details follow the same sections and tabs as the editor, with read-only tables for saved values.

**Application → Placement** defines a shared node selector and tolerations.
Service overrides can inherit these values, replace them with custom values, or
select **Defaults only** to omit the shared custom settings for that service. Existing
KubePhos placement constraints remain in force; conflicting selectors are rejected.
These settings also apply to standalone application deployments. CPU and memory fields separate the numeric value from its unit; empty fields initially select Millicores and Mebibytes, without assigning a resource value. Existing quantities retain their units.

**Istio → Proxy resources** configures optional CPU and memory requests and limits
for Envoy independently from the application's containers. Service overrides use
the same resource editor as application resources. Empty fields do not produce
resource annotations. **Defaults** reads the installed cluster injector's CPU and memory requests and limits. The injector's own defaults remain applicable. See
[Istio's proxy resource annotations](https://istio.io/latest/docs/reference/config/annotations/).

Application pools support **Labels** and **Taints** in single and multi cluster
creation. Master and Management retain their managed settings.
**Edit** can update application pool labels and taints while experiments or
independent deployments are active. Topology maintenance still requires no queued
or running experiments.
A toleration permits placement on a tainted node; use a matching node selector when
placement on that pool is required.

Catalog deployment manifests and Locust scripts are examples. Experiment manifests
and load scripts are generated from the saved configuration.

### LocalAI

Add model services and choose GGUF models from **Catalog → AI models**. Service order
defines aliases `m1`, `m2`, and so on; a model can be used by multiple services.
Configure replicas, prompt and output-token limit in application settings and
traffic in the load profile. Each replica defaults to one CPU thread.

Register a model using its download URL. Hugging Face metadata pins the file to a
repository commit; other hosts can defer checksums to the download Job. A run's
Job verifies the GGUF header, SHA-256 and size before inference starts. Models and
checksums are snapshotted, so catalog changes do not affect existing experiments.
The managed ReadWriteMany storage class supplies each run's model cache.

### Redis Cluster

Redis uses native TCP without Envoy sidecars. The Locust driver handles cluster
routing and MOVED/ASK redirects. It supports GET, SET, HSET, LPUSH, LPOP, LRANGE and
a GET/SET mix. Bootstrap initializes data and waits for replication before load.
LPOP can exhaust lists; LPUSH grows them while the workload runs.

Network injection remains available. Geographic HTTP proxy distribution does not
apply to native Redis traffic. Locust provides end-to-end measurements. The profile
uses duration/RPS controls; it does not reproduce the Diktyo paper's fixed-request
redis-benchmark execution.

### External destinations

Choose **External destination**, then add one or more HTTP(S) endpoints with optional
labels, a Locust image, script and optional string parameters. **Load profile →
Traffic distribution** assigns fixed or time-varying weights to the endpoint labels.
Traffic phases must cover the workload duration. Existing single-URL configurations
continue to work. Parameters are available in
`KUBEPHOS_PARAMETERS` and `KUBEPHOS_PARAM_<NAME>` environment variables.
KubePhos creates only the isolated load-driver namespace and leaves the remote
application unchanged. Per-service application metrics are unavailable without a
verified Kubernetes topology.

Nginx traffic entrypoints receive shared HTTP failover defaults: at most two
upstream attempts, including the first, for connection errors, timeouts, invalid
headers and HTTP 502/503/504. The retry window is five seconds; it is not a total
request deadline. Existing server/location policies take precedence. Keepalive
remains enabled where configured, and retries of already-sent non-idempotent
requests are not enabled. Upstream failure accounting uses nginx's server-level
settings; with its defaults, an eligible failure temporarily excludes that peer
for ten seconds. A healthy alternative must be available for failover to succeed.

## Metrics and comparisons

| Measurement | Meaning |
| --- | --- |
| End-to-end throughput, failures and response-time P95 | Locust request/operation events, including timeouts and script result decisions |
| Response-time P95 | Histogram estimate over rolling one-minute windows, sampled at Data resolution |
| Slow requests | Share of requests slower than the SLO of the configuration. In the simulator the limit is always half a second |
| SLO compliance | Share of time windows, not of requests, whose P95 meets the SLO |
| Per-service metrics | Istio telemetry; unavailable where sidecar telemetry is absent |
| Scheduling cycle duration | Native scheduler algorithm cycle, excluding binding and Pod startup |
| Descheduling cycle duration | Complete native descheduler loop |
| Descheduler evictions | Successful API evictions for the application's namespace |
| Pod scheduling latency | Pod creation to its first `PodScheduled=True` transition, including queueing and retries |

Scheduling and descheduling durations are event-weighted means: observed duration
sums divided by cycle counts, handling process resets. They appear as aggregates
in Statistics; temporal samples remain in the complete dataset export. Default
scheduler counters have cluster scope, while dedicated strategy counters have
experiment scope. Missing counters remain unavailable, not zero.

The scheduling observer is read-only and tracks application Pods by UID, including
replacements. Kubernetes condition timestamps have one-second resolution: zero
latency means scheduling completed within that same timestamp second. Short-lived
counter events or resets wholly between scrapes cannot be reconstructed.

**All executions** shows one mean curve per approach and a shaded band of one sample
standard deviation between runs. Windows align to workload start at Data resolution
(the coarsest grid when resolutions differ). Each run contributes equally; only
windows present in every included run are shown. Warmup is excluded, missing windows
are not interpolated, and a single run has no deviation band. Averaged window P95
values are not a pooled request percentile. Individual-run statistics remain available.
Suite labels and colors apply to aggregate plots and exports.

**Comparisons** combine completed experiments without launching new runs. Each
experiment contributes all its successful runs, even when repetition counts differ.
Choose **Add experiments** to search by name and filter by creator; the initial
filter is your account. Each selected experiment has an optional plot label and
a color. Labels do not rename the source experiments. Already selected items
cannot be added twice. Comparative configurations use the same selection flow
with **Add configurations**.

Saving a comparison freezes exactly which runs and results it shows, with their
labels, colors and recorded configurations. Later re-runs, deletions or new runs
in the source experiments do not change it: the page reports that the sources
changed, and **Refresh** (`POST /api/v1/comparisons/{id}/refresh`) re-reads
them. Comparisons saved before this version have no snapshot and follow their
sources until edited or refreshed. Results of your own experiments stay
available in your frozen comparisons after you delete the experiment, and are
removed with the last comparison that uses them. A source deleted by someone
else, or no longer shared with you, makes the comparison unavailable; the list
marks it, and **Edit comparison** removes it.

A comparison also reports whether its sources were measured alike. It compares
the load scenario, steps, duration, warmup, workers, users, spawn rate, network
phases, data resolution, rate window and SLO, and lists every difference as a
warning. It never blocks the comparison.

Existing datasets retain their original measurement definitions. New end-to-end
measurements record `endToEndSource: locust`. Cluster Lens uses the same Locust
counters and histogram for its application statistics.

## Cluster maintenance

Administrators can use **Edit** to migrate VMs, scale application pools,
and add/remove application pools. Master and management pools and their node
counts remain fixed. Maintenance requires a ready cluster with no queued or
running experiments; experiment admission is blocked during maintenance.
Existing VMIDs, addresses and keys are preserved. New nodes require unused
VMID/IP allocations; removed nodes are drained before their VMs are deleted.

## Cluster performance

The **Performance** tab of a ready cluster tells how fast its application nodes are
before an experiment.

**Benchmark** (administrators) measures the application nodes with `node-bench`, a
KubePhos component without third-party tools. In a temporary namespace with the
restricted Pod Security level and a network policy that allows only its own pods, an
unprivileged pod on each node measures:

- processor: SHA-256 on one thread and on all threads;
- memory: copy bandwidth over a 256 MiB buffer;
- disk: a 256 MiB synced sequential write and synced 4 KiB random writes;
- network: TCP throughput and median round trip to the next node.

Each measure scores `50 + 25 × log2(value / reference)`, between 1 and 100. The
reference, which scores 50, is a VM with 4 vCPUs of a recent server, an SSD and a
10 GbE network: each doubling of speed adds 25 points. A node scores processor 40%,
memory, disk and network 20% each; the cluster scores the mean of its nodes. A
benchmark takes about two minutes and shows its progress; it needs a cluster without
queued or running experiments, operations or another benchmark, and blocks
maintenance while it runs. Before measuring, KubePhos publishes `node-bench` to the Harbor
of every member that lacks it, as creating a cluster does: a cluster created before
`node-bench`, or before its current version, needs no recreation. Clusters are
measured one at a time, so that clusters sharing a Proxmox server do not slow each
other down; a benchmark may take 20 minutes per member, and 20 more. The
namespace is removed afterwards. On shared Proxmox
servers results vary with the load of other VMs: compare several runs.

The **Network** view uses an isometric map for both single and multi cluster
benchmarks. Hover or focus a node to see the median round trip and throughput of its
measured links. Controls rotate, zoom and reset the view; dragging pans the map.
Labels avoid buildings and each other, and selecting a node keeps the framing stable.
In a multi cluster environment it first draws the clusters from
above, at an angle: the clusters of one connection share an area, an island in its own
color, and each node is a building, taller with more vCPUs and wider with more memory.
Arcs between the areas carry the median round trip of their pairs, green under 1 ms,
amber up to 10 ms, orange beyond; over a cluster, its own links replace them. Then come
the nodes of each cluster. Between two clusters, a pod on the first application node of
one sends to a pod on the first application node of the other through the cluster
mesh, the way experiments go; their namespaces exchange the benchmark port only,
neither DNS nor anything else. Pairs are measured one at a time; a pair that cannot
reach each other is shown without a route, and the rest of the benchmark still
completes. The network between clusters is shown, not scored.

## Independent application deployments

In **Deployments**, select **Deploy application**, a ready cluster, a catalog
application and a namespace. The Application step uses the same parameters,
initial replicas, resources, topology and Istio settings as experiment
configurations. No load generator or experiment is started.

A multi cluster group receives a complete copy on every member, using the same
namespace. Cilium groups keep Istio disabled. Activity records each member's
installation and readiness checks. Deployments stay installed until removed;
removal deletes only the namespaces owned by their saved deployment lifecycle.
If installation fails on a member, Activity retains the details and removal can
clean up the members that were already deployed.

Namespaces must be new. A namespace used by an active experiment, including an
initialized run or a run undergoing cleanup, cannot be used for an independent
deployment. Conversely, experiments cannot use a namespace reserved by an
independent deployment until its cleanup succeeds. Owners and administrators
can view and remove deployments; users can target only their assigned clusters.

In a deployment's list or detail, **Edit placement** updates node selectors and
tolerations while provisioning or after it finishes. Managed defaults remain
protected. Edits saved during provisioning are followed by the active deployment,
including changes submitted before its namespace exists. A failed deployment
retains its settings and namespace reservation; **Retry** performs ownership-checked
cleanup before deploying again, on every member of a multi cluster group.

### Placement replay

Open an individual execution to see its Placement tab, with nodes grouped by
cluster and zone. Placement is not aggregated under All executions. Use the timeline or playback controls to follow scheduled replicas;
select a service to isolate its placement.

The Plots tab also includes a placement heatmap: each row is a zone, each sample
counts scheduled replicas across all application services. Under All executions,
the heatmap averages counts across runs aligned to workload start, using their
shared duration and coarsest resolution. A window needs observations in every run.
The discrete color scale shows replica-count bands in the legend. Gray means
missing samples, rather than zero replicas. PDF and PNG exports are available.

New metric datasets retain sampled pod placement from kube-state-metrics at the
configured data resolution (at most 1,441 snapshots per execution). The replay
shows gaps when no matching samples are available; it does not infer movements
between observations. Runs collected before this feature remain readable but
have no placement replay. Placement collection is optional: unavailable evidence
does not discard the execution's other metrics.

## Standalone VM benchmarks

Open a ready standalone VM under **Infrastructure → VM**, then select **Performance**.
Administrators can start a benchmark; the results and progress are visible to users
who can view the VM. CPU, memory and disk use the same `node-bench` measurements and
reference scores as cluster nodes. With no network peer, the overall score weights
CPU at 50%, memory at 25% and disk at 25%; it does not include a network measurement.

The executable is transferred over the VM's verified SSH connection. No Docker or
package installation is required in the VM. Linux amd64 and arm64 are supported.
Temporary benchmark files are removed after execution, and the remote process has
a time limit. Results and history are stored in PostgreSQL. A running benchmark
blocks another benchmark, deletion and recreation of the same VM.
