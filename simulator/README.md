# Simulator (beta)

The simulator tries an autoscaler of the Catalog on a simulated cluster, in seconds, before an
experiment takes a real one. Open **Experiments → Simulator**, choose up to three
autoscalers, a cluster and a load, and choose **Run simulation**: every autoscaler faces the same
loads as a Kubernetes HPA, several times, and the page tells whether it beats it. That
HPA keeps CPU at 70% with 1 to 10 replicas per service, unless you change it under
**Compare with**. Only
administrators see it. It simulates autoscalers only: schedulers are not supported yet.

It is a beta version: use it to choose between autoscalers and to discard those that do
badly, and confirm with a real run. Every result says how far to trust it, and why.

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
a pod uses; `cpu_waiting`, the share of time a pod waits for a CPU, from 0 to 1;
`cpu_request` and `cpu_limit`, in cores, `memory_request` and `memory_limit`, in MiB, of the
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
work waits as nodes fill up, and how many requests that slows down.

- **It learns by itself.** The metrics collector keeps, in the result of every run, what a
  calibration needs. When a run ends, the simulator renews the profile from the latest five.
  Runs from before this feature, multi-cluster runs and runs on nodes that have changed since are
  left out.
- **A cluster without runs** can be simulated with Online Boutique only: the simulator
  adapts the reference cluster (`engine/reference.json`) to the size of its nodes.

**It knows what it does not know.** Each result has a confidence, with its reasons: the
cluster was never calibrated, the profile predicts its own runs badly, or the simulation met
loads, crowded nodes, new pods or CPU use that no real run showed.

When data is missing, **Calibrate** proposes a real experiment. It says where it runs and how
long its load lasts (40 minutes), and starts only if you agree. The experiment deploys the
application as its latest configuration does, so that configuration must exist, and scales
it with the HPA of the comparison. When it ends the profile is renewed.

## Loads

Choose a shape (wave, steps, spikes, ramp, steady or all in turn), its lowest and highest
rate, how often it repeats and, for spikes, how long they last. The page starts from the loads
seen in the real runs of the cluster.

**Cost** is the CPU and memory pods reserve, with one core worth 8 GiB, as in cloud prices.
The first hour is left out of the averages.

## Isolation

The code of an autoscaler runs in the `simulator` container and nowhere else. It has no
network, no credentials and no access to the data of KubePhos, a read-only file system
with 256 MiB in `/tmp`, no Linux capabilities, at most 2 GiB of memory and 256 processes,
and a low CPU priority. KubePhos talks to it through a Unix socket on a volume the two
containers share. An access token stays in KubePhos, which reads the repository itself.

## The code

All of the simulator is in this folder. Its code imports nothing of KubePhos, apart from a
helper of the tests:

| Path | What it is |
| --- | --- |
| `engine/` | The container: the model of a cluster (`cluster.py`), its calibration (`calibrate.py`) and the server on the socket (`server.py`). |
| `engine.go` | The client of the container. |
| `service.go`, `simulations.go`, `calibration.go` | The API and the automatic calibration. |
| `store.go` | Its database tables. Of those of KubePhos, it reads which runs ended. |
| `host.go` | `Host`: all it needs from KubePhos. |

KubePhos connects to it in a few places:

| Place | Why it is there |
| --- | --- |
| `internal/api/simulator.go` | Implements `Host` and lets administrators only reach the API. |
| `frontend/src/simulator/` | The page, built with the rest of the site. |
| `migrations/changes/069-simulations.sql`, `070-simulator-profiles.sql` | The tables, created in order with the others. |
| `plugins/metrics-collector/runtime/calibration.go` | Keeps the calibration data while a run is measured. |
| `compose.yaml` | Runs the container. |
