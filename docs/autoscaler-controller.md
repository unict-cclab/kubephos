# Autoscaler controllers

An autoscaler controller is your own autoscaler, packaged as a container image, that
KubePhos runs as **one process for the whole application**. It sees every microservice an
experiment selects and decides for all of them together, scaling replicas, resizing pods
in place, or both. Use it for an autoscaler that keeps a model across services, such as a
learning one; for an autoscaler that decides for each microservice on its own, use the
Custom Pod Autoscaler, and for CPU targets, the Horizontal Pod Autoscaler.

## Add one to the Catalog

An entry runs either an image you publish, or the code of a Git repository that KubePhos
builds at the start of every run.

**From a published image.**

1. Build the image of the autoscaler and publish it to a registry that KubePhos reaches
   through its Harbor proxy, such as GitHub Container Registry.
2. In **Catalog → Autoscalers**, an administrator chooses **Add autoscaler**, sets
   **Type** to **Autoscaler controller**, **Source** to **Published image**, and enters
   the image.
3. Under **Default settings**, set the interval, the parameters and, optionally, the
   replica bounds.

Clusters pull the image through the Harbor proxy, by the reference you entered: a tag
that moves changes the image the next runs use. To keep results comparable, give each
version its own tag, or a digest, and add it as another Catalog entry.

**From a Git repository.** Push a change and the next run uses it, with no image to
publish.

1. Add `kubephos-autoscaler.yaml` at the root of the repository (see below).
2. Choose **Add autoscaler**, **Type** **Autoscaler controller** and **Source** **Git
   repository, built at every run**. Enter the repository URL and the branch; for a
   private repository, add an access token.
3. Choose **Check repository**: KubePhos reads the descriptor of the latest commit and
   shows it, with the permissions it asks for. The default settings start from the
   descriptor. **Validate and save** approves those permissions.

In a configuration, under **Scheduling and scaling settings → Autoscaler**, choose the
**Autoscaler controller** type, the Catalog entry and the microservices it scales.

## Building from a repository

When a run reaches this step, it first resolves the latest commit of the branch,
reads `kubephos-autoscaler.yaml` from that commit, and builds the image in the cluster of
the run. KubePhos sends the code of the build context to a temporary Kaniko pod on the
management nodes, which builds it without privileges, pulls base images through the
Harbor caches and pushes the image to a staging project of Harbor, with a robot made for
that build alone. The pod reaches only the cluster DNS, Harbor and public Internet
addresses: not the cluster, nor private networks. KubePhos then copies the image,
unchanged, to the project clusters pull from; the pod, its namespace, the robot and the
staged copy are removed. The first build of a commit takes a few minutes, as long as
the `RUN` steps of its Dockerfile need, and they may download packages from the
Internet. A commit built once is reused by
the next runs, which then start at once. The result of the run records the commit, so
every result names the code that produced it. If the build fails, the run stops: it
never falls back to an older commit. For final results, enter a **Pinned
commit**: every run then builds that commit instead of the branch.

Harbor keeps the 3 latest images of each repository. Every Sunday it deletes older ones
at 02:00 and frees their space at 03:00; a run of an older commit builds it again.

The descriptor travels with the code, so code and instructions always match:

```yaml
apiVersion: kubephos.dev/v1alpha1
kind: Autoscaler
metadata:
  name: bandit
  description: Decides together for every microservice.
spec:
  runtime: controller
  build:
    context: autoscaler          # folder of the repository the image is built from
    dockerfile: Dockerfile       # relative to the context
  defaults:                      # initial default settings of the Catalog entry
    intervalSeconds: 30
    minReplicas: 1               # optional, like maxReplicas
    maxReplicas: 10
  parameters:                    # each becomes an environment variable
    CB_EXPLORATION: {title: Exploration, default: softmax, enum: [softmax, epsilon]}
    TARGET_SATURATION: {title: Target saturation, default: "1.00"}
  permissions: [scale-workloads, resize-pods, manage-hpas, read-metrics]
```

The paths stay inside the repository. The parameters of the descriptor are the defaults
of each run; those set in the Catalog or in a configuration override them.

`permissions` lists what the code may do, and it gets nothing else:

| Permission | Lets it |
| --- | --- |
| `scale-workloads` | read and scale the Deployments and StatefulSets, and change their container resources |
| `resize-pods` | resize pods in place |
| `manage-hpas` | create, change and delete HorizontalPodAutoscalers |
| `read-metrics` | read pod metrics |

Saving the Catalog entry approves the permissions the descriptor asks for at that
moment. A later commit that asks for more stops its run, until the entry is saved again
and the new permissions approved.

**Private repositories.** Create a token on GitHub: **Settings → Developer settings →
Personal access tokens → Fine-grained tokens → Generate new token**. Under **Repository
access** choose **Only select repositories** and the repository; under **Permissions**
give **Contents** read-only access. Paste it in **Access token**. KubePhos stores it
encrypted, uses it only for that repository and never shows it again; it never reaches
the cluster, since KubePhos fetches the code itself. Only the person
who added it can replace or remove it, or change the repository and branch of the entry;
the others see that the repository is private and can still use the entry and change its
default settings.

The image is built from the code of the repository and runs in the cluster, so connect
only repositories you trust. The build runs in its own namespace of the cluster, not on
the KubePhos server, and the controller pod runs confined as described below.

## What it receives

Every run starts one pod of the image, in the namespace of the application, with these
environment variables:

| Variable | Value |
| --- | --- |
| `KUBEPHOS_NAMESPACE` | The namespace of the application. |
| `KUBEPHOS_TARGETS` | The workloads to scale, by name, separated by commas, such as `frontend,cartservice`. They are Deployments or StatefulSets. |
| `KUBEPHOS_INTERVAL_SECONDS` | How often to decide, in seconds. |
| `KUBEPHOS_MIN_REPLICAS`, `KUBEPHOS_MAX_REPLICAS` | The replica bounds to keep, each only when it is set. |
| `KUBEPHOS_PROMETHEUS_URL` | The Prometheus of KubePhos observability, with the metrics of the cluster and of the application. |
| `HOME` | `/tmp`, the only writable folder. |

The replica bounds are optional. Leave them empty when your code keeps bounds of its own:
their variables are then not set. For a fair match against HPA, set the same bounds and
read them in the code; KubePhos passes them but does not enforce them.

The **parameters** are a JSON object of names and plain values; each becomes one more
environment variable. Strings pass as they are, numbers and booleans as written:

```json
{"EPSILON": 0.1, "CB_EXPLORATION": "softmax", "SHADOW_MODE": true}
```

gives `EPSILON=0.1`, `CB_EXPLORATION=softmax` and `SHADOW_MODE=true`. Names are made of
letters, digits and underscores; names starting with `KUBEPHOS_`, and `HOME`, are
reserved. Clone a configuration and change a parameter to try another setting without a
new image.

## What it may do

The autoscaler runs with only what an autoscaler needs, in the application namespace. A
published image may do all of the following; an image built from a repository only what
its descriptor asks for:

- read Deployments and StatefulSets, scale them, and change their container resources,
  update strategy and annotations. An admission policy rejects any other change, such as
  an image, a command or a volume, and any change to its own Deployment;
- read pods and resize them in place (Kubernetes 1.33 or later);
- create, change and delete HorizontalPodAutoscalers, for instance to learn from them;
- read pod metrics.

It cannot read secrets or reach other namespaces. Its network is closed: nothing can
connect to it, and it can connect only to the Kubernetes API, the cluster DNS and the
Prometheus of KubePhos, not to other workloads or the Internet. Install every dependency
in the image: the autoscaler cannot download anything while it runs.

The pod runs as an unprivileged user (UID and GID 65532) on a read-only file system, with
`/tmp` writable and up to 1 GiB, 100m CPU and 128 MiB of memory requested, and at most one
CPU and 512 MiB. It runs on the management nodes, outside the service mesh, so it does
not take resources from the application it measures.

## Lifecycle

- One pod at a time: an update stops the old pod before the new one starts, so two
  autoscalers never scale the same workloads.
- The run waits up to five minutes for the pod to be ready; if it is not, the run fails
  and its log shows the pod, its events and its last lines.
- During the run, **Runs** shows the log of the autoscaler live: write what it decides
  to standard output.
- At the end of the run, KubePhos stops the pod, which gets `SIGTERM` and 30 seconds to
  undo what it created, such as HorizontalPodAutoscalers, then removes the pod and its
  permissions. Anything the autoscaler keeps in `/tmp` is lost: every run starts afresh.

## A minimal image

```dockerfile
FROM python:3.12-slim
RUN pip install --no-cache-dir numpy kubernetes
COPY autoscaler/ /app/
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
CMD ["python3", "/app/main.py"]
```

```python
import os, signal, sys, time

namespace = os.environ["KUBEPHOS_NAMESPACE"]
targets = os.environ["KUBEPHOS_TARGETS"].split(",")
interval = int(os.environ["KUBEPHOS_INTERVAL_SECONDS"])
signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))  # undo what you created here

while True:
    # read metrics from KUBEPHOS_PROMETHEUS_URL, decide, scale the targets
    print(f"deciding for {len(targets)} workloads in {namespace}", flush=True)
    time.sleep(interval)
```
