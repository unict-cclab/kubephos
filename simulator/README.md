# Simulator (beta)

The simulator tries an autoscaler of the Catalog on a simulated cluster, in seconds, before an
experiment takes a real one. Open **Experiments → Simulator → New simulation**, choose up to
three autoscalers, a cluster and a load, and choose **Run simulation**: every autoscaler faces the same
loads as a Kubernetes HPA, several times, and the page tells whether it beats it. Only
administrators see it. It simulates autoscalers only: schedulers are not supported yet.

It is a beta version: use it to choose between autoscalers and to discard those that do
badly, and confirm with a real run. Every result says how far to trust it, and why. Against
the real runs it was built on it recognizes the versions that do much worse than the
others, but it is optimistic, a little about the latest ones and a lot about the worst run: do
not read its numbers as exact predictions.

## The HPA to beat

It keeps CPU at 70% with 1 to 10 replicas per service, unless you change its CPU target or
replicas in **HPA to beat**. From a result, **Change the HPA** runs the same simulation
against another one, for example with up to 15 replicas.

## Reading a result

The simulator shows, beside those of the HPA, the means of all the repetitions of a
simulation, without its first hour:

- **Slow requests**: the share of requests that take over half a second. Lower is better. In
  the results of a real experiment the limit is instead the SLO of its configuration, so
  compare the two only when that SLO is 500 ms.
- **Cloud cost**: the CPU and memory pods reserve, in cores, with one core worth 8 GiB.
- **Reserved CPU**: the cores the pods reserve on the nodes, most of the cost.
- **Pods** and **New pods per hour**: how many run, and how many start. Every new pod costs
  CPU and slows requests down.
- **Crowded nodes**: how long work waits for a CPU on the nodes. Above 40%, slow requests
  grow very fast.
- **Faster**: in how many repetitions the autoscaler had fewer slow requests than the HPA.

The verdict looks at speed first: faster in at least 70% of the repetitions is better, in at
most 30% is worse, in between is even. Then it looks at the cost, where less than 2% of
difference counts as the same.

In the charts, the line is the typical repetition and half of them fall within the band.

## Saved simulations

The page opens on the latest 30 simulations, with how each one ended. Older ones are deleted by
themselves, except those kept with the star. Simulations can be renamed, filtered by
autoscaler, deleted many at a time, and run again from their settings.

## Which autoscalers it can try

| Catalog entry | How it is simulated |
| --- | --- |
| Horizontal Pod Autoscaler | A model of the Kubernetes HPA, with the settings of the entry. |
| Autoscaler controller from a Git repository | The Python code of the repository, at the commit a run would use, through its `kubephos_simulation.py`. |
| Published image | Not supported: it needs the API of a real cluster. |

## Make a repository autoscaler ready

Add `kubephos_simulation.py` to the build context of the repository, beside the code of the
autoscaler. It has one function, which the simulator calls at every interval instead of the
main loop of the autoscaler:

```python
from policy import choose_replicas     # the code the autoscaler runs on a real cluster

WARMUP_SECONDS = 3600          # optional: until then an HPA scales, and decide() only learns
WAIT_FOR_PODS_SECONDS = 60     # optional: after adding pods, wait for them up to this long

def decide(services, node, seconds):
    return {name: {'replicas': choose_replicas(service)} for name, service in services.items()}
```

`services` holds, for each service: `replicas`, the pods that are ready; `cpu`, the cores
a pod uses; `cpu_waiting`, the share of time a pod waits for a CPU, from 0 to 1; `latency`, the
milliseconds the service takes for a request, without those spent waiting for the services
it calls, or `None` when Istio does not measure it; `slow_calls`, the calls it answers in over
half a second, for each second, without those slowed by the services it calls, or `None` when
Istio does not measure it;
`cpu_request` and `cpu_limit`, in cores (twice the request when a pod has no limit), `memory_request` and `memory_limit`, in MiB, of the
Deployment; `memory`, the MiB its largest pod uses. CPU metrics are late by about a
minute, as those of Prometheus are. `node` holds `free_cores`, what pods can still
reserve, and `seconds` is the time since the start.

For each service the answer may set `replicas`, and `cpu_request`, `cpu_limit` and
`memory_request` of its pods. What it leaves out stays as it is.

The code gets the environment variables of a run: `KUBEPHOS_TARGETS`,
`KUBEPHOS_INTERVAL_SECONDS`, the replica bounds and the parameters of the Catalog entry.
Every repetition starts a new process, so it may keep its state in module variables. It
runs on Python 3.13 with NumPy and Vowpal Wabbit; other packages are not available. Only
the `.py` files of the build context are read: up to 500, and 4 MiB in all.

## Clusters and calibration

Every cluster performs in its own way, so the simulator keeps a **profile** for each cluster
and application: how much CPU each service uses at every load, what a new pod costs, how
work waits as nodes fill up, and how many requests that slows down. The latency of the
services, and how much they suffer from too many requests per pod, are not learned yet: they
are those of Online Boutique on the cluster the model was built on, and other services have neither.

- **The first calibration is a run made for it.** **Calibrate**, in the **Calibration** tab, says where it runs, over which
  loads and for how long (40 minutes a run, up to three runs), and starts only if you agree. It
  deploys the application as its latest configuration does, or with its defaults, and
  scales it with an HPA of 1 to 15 replicas. You choose the CPU and memory of the pods and the nodes they run on:
  the recommended resources have a CPU limit of at least 1000m, since a pod held back teaches nothing. The
  stateful services, such as databases and caches, can have a node pool of their own. Use the nodes of your
  experiments: runs on different nodes do not add up. It adds no configuration to those of the users.
- **Its runs differ in the CPU requests of the pods:** the usual ones, half of them, and one and
  a half times as much. The same load then meets many small pods or a few big ones, which
  tells the cost of a pod from that of the load, and what changing the requests does. Limits
  never go below the usual ones.
- **Then every experiment refines it.** The metrics collector keeps, in the result of every
  run, what the simulator learns from. When a run ends on a calibrated cluster, the profile is
  renewed from the latest three calibration runs and the latest five other runs, so that
  experiments never push the calibration out. Experiments that ended before the first
  calibration are used with it. Runs from before this feature, multi-cluster runs and runs on
  nodes that have changed since are left out.
- **Online Boutique teaches only with Istio.** Its services call each other over gRPC, whose
  connections stay on the first pod they find: without Istio new pods get no requests. Its
  calibration always uses Istio, sidecar or ambient, and refuses to start on a cluster without
  it. Results are left out, and the page says why, when a service that calls others has no
  sidecar or, in ambient mode, a called one does not use the waypoint.
- **When a calibration teaches nothing**, the **Calibration** tab says why, such as a metric that
  the cluster does not have. A run that ends while the simulator is stopped is read later.
- **An update can change what a profile means.** The simulator then makes the profiles again
  from the saved runs, by itself. Where those runs no longer exist, the **Calibration** tab
  says **Out of date**: calibrate again. Meanwhile the cluster counts as one without runs.
- **A cluster without runs** can be simulated with Online Boutique only: the simulator
  adapts the cluster it was built on (`engine/reference.json`) to the size of its nodes.

**It knows what it does not know.** Each result has a confidence, with its reasons: the
cluster was never calibrated, the profile predicts its own runs badly, or the simulation met
loads, crowded nodes, new pods or CPU use that no real run showed.

Calibrating again, or an experiment with the missing load, fills the gaps.

## CPU and memory

The pods start with the requests of the real runs. **CPU and memory**, in a new simulation, changes
them, with their limits:

- **Recommended** takes the defaults of the application, `recommendedResources` in its Catalog
  descriptor: those of the upstream manifests for Online Boutique, and of the DeathStarBench
  chart for Social Network. The configurations of the experiments suggest the same ones.
- **Custom** sets each service, or all of them at once. Without a CPU limit nothing holds a pod back.

Only the services an autoscaler can scale are there: databases stay as in the real runs. A CPU
limit slows the requests down when a pod reaches it. A memory limit is only told to the
autoscaler: the model does not restart pods that run out of memory. An autoscaler may change all
of them during the simulation, except the memory limit.

## Loads

Choose a shape (wave, steps, spikes, ramp, steady or all in turn), its lowest and highest
rate, how often it repeats and, for spikes, how long they last. The page starts from the loads
seen in the real runs of the cluster.

**Cost** is the CPU and memory pods reserve, with one core worth 8 GiB, as in cloud prices.
The first hour is left out of the averages.

A simulation can last from 2 hours to 30 days, and its load may repeat every day. Beyond a day,
each point of the charts is the mean of more minutes; beyond three, the charts show the mean of
each day, or one day in detail. In simulations of a day or more, the numbers of the services are
those of the last day. A month shows whether an autoscaler keeps learning; it does not show
memory leaks, crashes or lost nodes, which the model does not have.

## Isolation

The code of an autoscaler runs in the `simulator` container and nowhere else. It has no
network, no credentials and no access to the data of KubePhos, a read-only file system
with 256 MiB in `/tmp`, no Linux capabilities, at most 2 GiB of memory and 256 processes,
and a low CPU priority. KubePhos talks to it through a Unix socket on a volume the two
containers share. An access token stays in KubePhos, which reads the repository itself.

## When it is not running

A release publishes the image of the simulator with that of KubePhos. For a version that was
not released, build it on the server, from this repository:

```sh
image=$(cd ~/.local/share/kubephos && docker compose config --images | grep -- '-simulator$')
docker build -t "$image" simulator/engine
(cd ~/.local/share/kubephos && docker compose up -d simulator)
```

Then update with `./update.sh --no-pull`, as there is nothing to download. If the container
stops, `docker compose logs simulator` says why.

## The code

All of the simulator is in this folder. Its code imports nothing of KubePhos, apart from a
helper of the tests:

| Path | What it is |
| --- | --- |
| `engine/` | The container: the model of a cluster (`cluster.py`), the nodes and the clusters told apart (`placement.py`), the schedulers (`schedulers.py`), the deschedulers (`deschedulers.py`), its calibration (`calibrate.py`) and the server on the socket (`server.py`). |
| `engine.go` | The client of the container. |
| `service.go`, `simulations.go`, `calibration.go` | The API and the automatic calibration. |
| `store.go` | Its database tables. Of those of KubePhos, it reads which runs ended. |
| `host.go` | `Host`: all it needs from KubePhos. |

KubePhos connects to it in a few places:

| Place | Why it is there |
| --- | --- |
| `internal/api/simulator.go`, `simulator_istio.go` | Implement `Host` and let administrators only reach the API. |
| `frontend/src/simulator/` | The page, built with the rest of the site. |
| `migrations/changes/069-simulations.sql`, `070-simulator-profiles.sql`, `071-simulator-calibrations.sql` | The tables, created in order with the others. |
| `plugins/metrics-collector/runtime/calibration.go` | Keeps the calibration data while a run is measured. |
| `compose.yaml` | Runs the container. |

## Schedulers, deschedulers and many clusters

The engine can already compare schedulers or deschedulers, and simulate an application spread over
many clusters, but KubePhos does not offer it: neither the API nor any page asks for it. The results of the
autoscalers on one cluster do not change.

- **Schedulers**: a request with `schedulers` instead of `autoscalers` gives every scheduler the
  same loads and the same HPA.
- **Deschedulers**: the same with `deschedulers`. All of them work beside the Kubernetes scheduler, and
  the first evicts nothing, to compare the others with it.
- **Many clusters**: a request with `clusters`, each with a name and its hardware, and `links`, the
  round trip time between two of them, as in the latency of a multi-cluster. It works with
  all the three. The profile is that of one cluster, or the reference.

In all of them, the result says where the pods were and what the network cost (`placement`).

What is ready:

- **The nodes** (`engine/placement.py`). `cluster.py` sees the nodes as one; here every pod has
  its own, and a crowded node slows down only its pods. Different clusters may have nodes of
  different sizes.
- **The network between clusters.** Users enter through the first service, evenly over its pods, and
  a call goes to any pod of the called service, as with a global service of Cilium Cluster Mesh.
  Every call to another cluster takes a round trip, and a request is slow when they pass 500 ms.
- **The Kubernetes scheduler** (`engine/schedulers.py`), with the `LeastAllocated` or
  `MostAllocated` scoring. Every cluster has its own, and the pods of a service are split evenly
  between the clusters.
- **A scheduler from a repository**, in Python. Its `kubephos_scheduling.py` has one function,
  called for every new pod:

  ```python
  def choose(pod, nodes):
      return max(nodes, key=lambda name: nodes[name]['free_cores'])
  ```

  `pod` holds `service`, `cpu_request` and `memory_request`. `nodes` holds only those with room for the
  pod, by name: `cores` and `memory`, what pods can reserve in all; `free_cores` and `free_memory`;
  `cpu_waiting`, the share of time work waits for a CPU, from 0 to 1; `services`, how many pods of each
  service are there; `cluster`, with `cluster_services`, the same for all of it, and
  `milliseconds_to`, the round trip to each cluster. Memory is in MiB. `None` leaves the pod pending.
- **The Kubernetes descheduler** (`engine/deschedulers.py`), with the `RemoveDuplicates` and
  `LowNodeUtilization` plugins (CPU and memory thresholds), at an interval. Every cluster has its own.
- **A descheduler from a repository**, in Python. Its `kubephos_descheduling.py` has one function,
  called at every interval, which returns the names of the pods to evict:

  ```python
  def evict(pods, nodes):
      return [name for name, pod in pods.items() if nodes[pod['node']]['cpu_waiting'] > 0.4][:1]
  ```

  `pods` holds, by name: `service`, `node`, `seconds` since it was born, `ready`, `cpu_request` and
  `memory_request`. `nodes` holds all the nodes, as for a scheduler. An evicted pod stops at once and
  its replacement has to start, which costs CPU and slows requests down. The last ready pod of a
  service is never evicted, as with a disruption budget.
- **The client** (`Scheduler`, `Descheduler`, `Member`, `Link` and `Placement` in `engine.go`).
- **The result page of schedulers and deschedulers** (`frontend/src/simulator/placement`), on one
  cluster or many. Nothing imports it. Its map of the nodes, `NodePlacement`, suits an autoscaler on many clusters too.

What is missing to offer them:

1. The schedulers and deschedulers of the Catalog in `host.go`, with the scoring or the policy of
   their entry or the files of their repository, and the choice between them and autoscalers in
   `simulations.go`. A policy with other plugins must be refused with a reason.
2. The multi-clusters of KubePhos in `host.go`, with their members and the latency of their links.
3. The same choices in `SimulatorForm.tsx`, and `PlacementAnswer` in `SimulatorResult.tsx`, with the
   chart over time and the confidence it already has.
4. A calibration by node, and one between clusters. The profiles know the nodes only all together, and
   KubePhos cannot run experiments on a multi-cluster yet (`multicluster_experiments.go`), so what
   a crowded node and a slow link do is an estimate. Until real runs confirm it, the confidence must
   never be high.

What the model does not have:

- who calls whom, and how many times for each request. Each service counts as called once, by the first
  one, so a slow link probably costs more than the result says;
- an HPA for each cluster: one scales the pods of all of them. The loss of a cluster or of a link,
  bandwidth, and calls that prefer their own cluster;
- the other plugins of the descheduler;
- the network between the nodes of a cluster, node pools, affinity and taints.

A scheduler or a descheduler published as an image cannot be simulated: it needs the API of a real
cluster.
