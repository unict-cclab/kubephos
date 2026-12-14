import {CodeBlock} from './CodeBlock'
import {FormDisclosure} from './FormDisclosure'
import {FormTabs} from './FormTabs'
import './RepositoryPreparationGuide.css'

// The three files that adapt an autoscaler; the entrypoint only when names differ.
const steps: Array<{file: string; text: string; optional?: boolean}> = [
  {file: 'kubephos-autoscaler.yaml', text: 'At the root: where the code is, its parameters and the permissions it needs.'},
  {file: 'Dockerfile', text: 'Installs every dependency: nothing can be downloaded while it runs. It and the code folder must be real files and folders, not symbolic links.'},
  {file: 'kubephos-entrypoint.sh', text: 'Maps the KubePhos variables to the names your code reads, then starts it.', optional: true},
]

// The settings KubePhos passes to every autoscaler controller, as environment variables.
const contractVariables: Array<[name: string, meaning: string]> = [
  ['KUBEPHOS_NAMESPACE', 'Namespace of the application.'],
  ['KUBEPHOS_TARGETS', 'Workloads to scale, by name, separated by commas.'],
  ['KUBEPHOS_INTERVAL_SECONDS', 'How often to decide.'],
  ['KUBEPHOS_MIN_REPLICAS · KUBEPHOS_MAX_REPLICAS', 'Replica bounds, only when the Catalog entry sets them.'],
  ['KUBEPHOS_PROMETHEUS_URL', 'Metrics of the cluster and of the application.'],
]

// How KubePhos builds the image, at the start of a run.
const buildFacts: Array<[label: string, value: string]> = [
  ['Builder', 'BuildKit, rootless and pinned by digest, in gVisor: the code never talks to the kernel of the node'],
  ['Where', 'A management node of the cluster of the run'],
  ['Isolation', 'Its own Harbor project and robot, removed after the build: no build sees another'],
  ['Network', 'Base images through the Harbor caches; packages from public addresses over HTTP and HTTPS only; no cluster or private networks'],
  ['Limits', '2 CPUs, 4 GiB of memory, 24 GiB of disk, 4096 processes; at most 10 GiB pushed to Harbor'],
  ['Time', 'A few minutes for a new commit, at most 45; a commit already built starts at once'],
  ['Kept', 'The 3 latest images of each repository; older ones are deleted on Sundays'],
  ['Cluster', 'Created by this KubePhos version or later: older clusters need to be recreated'],
]

// Where the autoscaler runs and what it may reach.
const runtimeFacts: Array<[label: string, value: string]> = [
  ['User', 'UID and GID 65532 in its own user namespace, never root on the node'],
  ['Files', 'Read-only; /tmp and /data writable up to 1 GiB each, emptied after each run'],
  ['Resources', 'Up to 1 CPU and 512 MiB, on the management nodes'],
  ['Network', 'Kubernetes API, cluster DNS and Prometheus only'],
  ['Limits', 'Changes only replicas and resources, up to 100 replicas a workload; never its own controller'],
  ['Logs', 'Standard output, shown live in Runs: the last 200 lines, each up to 4 KiB'],
  ['Stop', 'SIGTERM, then 30 seconds to remove what it created'],
]

const descriptorTemplate = `apiVersion: kubephos.dev/v1alpha1
kind: Autoscaler
metadata:
  name: my-autoscaler
  description: What it decides and how.
spec:
  runtime: controller
  build:
    context: .            # code folder, from the repository root, no symlinks
    dockerfile: Dockerfile
  defaults:
    intervalSeconds: 30   # min/maxReplicas are optional
  parameters:             # each becomes a variable
    TARGET_CPU: {title: Target CPU, default: "0.7"}
  permissions:            # only what the code needs
    - scale-workloads     # scale Deployments, StatefulSets
    - resize-pods         # resize pods in place
    - manage-hpas         # create and delete HPAs
    - read-metrics        # read pod metrics
`

const dockerfileTemplate = `FROM python:3.12-slim
RUN pip install --no-cache-dir numpy kubernetes   # every dependency, at build time
WORKDIR /app
COPY . /app/
ENV PYTHONUNBUFFERED=1
USER 65532:65532
ENTRYPOINT ["sh", "/app/kubephos-entrypoint.sh"]
`

const entrypointTemplate = `#!/bin/sh
# Maps the KubePhos settings to the names your code already reads.
export NAMESPACE="\${KUBEPHOS_NAMESPACE:-$NAMESPACE}"
export SERVICES="\${KUBEPHOS_TARGETS:-$SERVICES}"
export LOOP_SECONDS="\${KUBEPHOS_INTERVAL_SECONDS:-$LOOP_SECONDS}"
export PROMETHEUS_URL="\${KUBEPHOS_PROMETHEUS_URL:-$PROMETHEUS_URL}"
exec python3 -u /app/main.py
`

// RepositoryPreparationGuide explains what a repository needs before KubePhos can build
// and run the autoscaler it holds. docs/autoscaler-controller.md has the whole contract.
export function RepositoryPreparationGuide() {
  return <FormDisclosure title="How to prepare your repository">
    <div className="repository-guide">
      <p className="repository-guide-intro">KubePhos builds your repository into an image at the start of each run and runs it as one pod for the whole application. Your autoscaler stays as it is: a few files adapt it.</p>
      <ol className="repository-guide-steps">{steps.map((step, index) => <li key={step.file}>
        <span className="repository-guide-step-number" aria-hidden="true">{index + 1}</span>
        <strong>{step.file}{step.optional && <span className="repository-guide-optional">optional</span>}</strong>
        <small>{step.text}</small>
      </li>)}</ol>
      <section className="repository-guide-section" aria-label="Templates">
        <h4>Templates</h4>
        <FormTabs label="Repository file templates" items={[
          {id: 'descriptor', title: 'kubephos-autoscaler.yaml', content: <CodeBlock label="descriptor template">{descriptorTemplate}</CodeBlock>},
          {id: 'dockerfile', title: 'Dockerfile', content: <CodeBlock label="Dockerfile template">{dockerfileTemplate}</CodeBlock>},
          {id: 'entrypoint', title: 'kubephos-entrypoint.sh', content: <CodeBlock label="entrypoint template">{entrypointTemplate}</CodeBlock>},
        ]} />
      </section>
      <div className="repository-guide-panels">
        <section className="repository-guide-panel" aria-label="What the autoscaler receives">
          <h4>What it receives</h4>
          <dl className="repository-guide-facts repository-guide-variables">{contractVariables.map(([name, meaning]) => <div key={name}><dt><code>{name}</code></dt><dd>{meaning}</dd></div>)}</dl>
          <p className="repository-guide-intro">Every parameter becomes a variable with the same name.</p>
        </section>
        <section className="repository-guide-panel" aria-label="How the image is built">
          <h4>How it is built</h4>
          <dl className="repository-guide-facts">{buildFacts.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
        </section>
        <section className="repository-guide-panel" aria-label="Where the autoscaler runs">
          <h4>Where it runs</h4>
          <dl className="repository-guide-facts">{runtimeFacts.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
        </section>
      </div>
      <div className="repository-guide-next">
        <strong>Next</strong>
        <span>Push the files, then choose <strong>Check repository</strong>: KubePhos reads the descriptor and shows what it found or what is wrong. Angelo can help you adapt your code.</span>
      </div>
    </div>
  </FormDisclosure>
}
