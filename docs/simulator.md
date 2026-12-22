# Simulator (beta)

The simulator tries an autoscaler of the Catalog on a simulated cluster, in seconds, before an
experiment takes a real one. Open **Experiments → Simulator**, choose up to three
autoscalers and a load, and choose **Run simulation**: every autoscaler faces the same
loads as a Kubernetes HPA, several times, and the page tells whether it beats it. That
HPA keeps CPU at 70% with 1 to 10 replicas per service, unless you change it under
**Compare with**. Only
administrators see it. It simulates autoscalers only: schedulers are not supported yet.

It is a beta version: use it to choose between autoscalers and to discard those that do
badly, and confirm with a real run. **How far to trust it** compares it with real runs.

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

## The simulated cluster

The simulator simulates Online Boutique, or invented applications, on two nodes calibrated on
real runs (`components/simulator/reference.json`): how much CPU each service uses at every
load, how long pods take to start, and how waiting for a CPU grows as nodes fill up. The
first hour is left out of the averages. **Cost** is the CPU and memory pods reserve, with
one core worth 8 GiB, as in cloud prices.

## Isolation

The code of an autoscaler runs in the `simulator` container and nowhere else. It has no
network, no credentials and no access to the data of KubePhos, a read-only file system
with 256 MiB in `/tmp`, no Linux capabilities, at most 2 GiB of memory and 256 processes,
and a low CPU priority. KubePhos talks to it through a Unix socket on a volume the two
containers share. An access token stays in KubePhos, which reads the repository itself.
