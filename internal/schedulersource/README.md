# Schedulers from a Git repository

Prepared, not offered yet. A scheduler kept in a repository goes through the same plugin as
an autoscaler, `plugins/strategy-build`: the kind of the Catalog entry says which descriptor
to read. Schedulers have `kubephos-scheduler.yaml`, at the root of each commit:

```yaml
apiVersion: kubephos.dev/v1alpha1
kind: Scheduler
metadata: {name: network-scheduler}
spec:
  build: {context: ., dockerfile: Dockerfile}
  configuration: |  # optional
    apiVersion: kubescheduler.config.k8s.io/v1
    kind: KubeSchedulerConfiguration
```

## Before offering them

`plugins/secondary-scheduler` runs its image as **cluster-admin**. With code that changes at
every commit, whoever can push to the repository would control the cluster. First give the
scheduler a role with only what it needs, as the autoscaler controller does.

## What is missing

1. `plugins/strategy-build`: add `schedulersource.Kind` to `kinds`, and `scheduler` and
   `SchedulerImage` to `plugin.yaml` and to the schema of the manifest.
2. `plugins/secondary-scheduler`: accept a `buildRef` to a `SchedulerImage` besides `image`.
3. `internal/api`: `connectStrategySource` and `importCatalogStrategy` read only the
   descriptor of an autoscaler. Read the one the repository has, and add the entry to the
   Catalog under its kind.
4. Frontend: the same form for both kinds (`StrategyCatalog.tsx`,
   `StrategySourceFields.tsx`, `RepositoryPreparationGuide.tsx`).
5. The user guide in `docs/`.
