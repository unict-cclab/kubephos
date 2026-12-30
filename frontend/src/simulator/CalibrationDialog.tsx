import {useEffect, useState} from 'react'
import {request} from '../api'
import {ValidationMessage} from '../components/ValidationMessage'
import {Choices, type Choice} from './Choices'
import {FormDialog} from './FormDialog'
import {NumberField} from './NumberField'
import {ResourceTable} from './ResourceTable'
import {calibrationCPULimit, calibrationResources, maxRPS, type Cluster, type Entry, type LatestConfiguration, type ResourcesByService} from './model'

// Without resources, or a node pool, they are those of the latest configuration. An empty node pool
// is any; the stateful services run with the others unless they have a pool of their own.
export interface CalibrationRequest {clusterId: string; applicationId: string; low: number; high: number; runs: number; resources?: ResourcesByService; nodePool?: string; statefulNodePool?: string}

interface Props {
  cluster: Cluster; applications: Entry[]; initial: Entry; load: [number, number]; minutes: number; runsLimit: number
  start: (calibration: CalibrationRequest) => Promise<boolean>; close: () => void
}

// Asks before a real experiment takes the cluster to calibrate the simulator.
export function CalibrationDialog({cluster, applications, initial, load, minutes, runsLimit, start, close}: Props) {
  const [application, setApplication] = useState(initial)
  const [low, setLow] = useState(load[0])
  const [high, setHigh] = useState(load[1])
  const [runs, setRuns] = useState(runsLimit)
  const [pods, setPods] = useState<Pods>()
  const choose = (id: string) => {
    setApplication(applications.find(item => item.id === id)!)
    setPods(undefined)
  }
  return <FormDialog title="Calibrate the simulator" action="Start the calibration" progress="Starting…" ready={Boolean(pods)} submit={() => start({clusterId: cluster.id, applicationId: application.id, low, high, runs, ...pods})} close={close}>
    <p>Each run deploys <strong>{application.name}</strong> on <strong>{cluster.name}</strong> and loads it for {minutes} minutes{application.needsIstio && ', with Istio'}. It waits in the queue like any other run.</p>
    <label>Application<select value={application.id} onChange={event => choose(event.target.value)}>{applications.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
    <div className="simulator-fields">
      <NumberField label="Lowest load (req/s)" value={low} min={1} max={high - 1} change={setLow} />
      <NumberField label="Highest load (req/s)" value={high} min={low + 1} max={maxRPS} change={setHigh} />
      <label>Runs<select value={runs} onChange={event => setRuns(Number(event.target.value))}>{Array.from({length: runsLimit}, (_, index) => <option key={index} value={index + 1}>{index + 1} ({(index + 1) * minutes} minutes)</option>)}</select></label>
    </div>
    <PodFields key={application.id} cluster={cluster} application={application} change={setPods} />
    <p className="field-hint">Cover the loads you want to simulate, on the nodes of your experiments. The runs use these CPU requests, then half, then one and a half times.{application.needsIstio && ` Runs of ${application.name} without Istio are left out: new pods would get no requests.`}</p>
  </FormDialog>
}

type Pods = Pick<CalibrationRequest, 'resources' | 'nodePool' | 'statefulNodePool'>
type ResourceChoice = 'recommended' | 'latest' | 'custom'

// What the pods get and where they run, once the latest configuration is known.
function PodFields({cluster, application, change}: {cluster: Cluster; application: Entry; change: (pods: Pods) => void}) {
  const advised = application.recommended && calibrationResources(application.recommended)
  const stateful = application.stateful ?? []
  const [latest, setLatest] = useState<LatestConfiguration>()
  const [failed, setFailed] = useState(false)
  const [choice, setChoice] = useState<ResourceChoice>(advised ? 'recommended' : 'latest')
  const [pods, setPods] = useState<Pods>({resources: advised})
  const update = (next: Pods) => {
    setPods(next)
    change(next)
  }
  useEffect(() => {
    const controller = new AbortController()
    request<LatestConfiguration>(`/administration/simulator/calibrations/latest-configuration?${new URLSearchParams({clusterId: cluster.id, applicationId: application.id})}`, {}, undefined, controller.signal)
      .then(found => {
        if (controller.signal.aborted) return
        setLatest(found)
        update({resources: advised, nodePool: found.placed ? undefined : ''})
      })
      .catch(() => {if (!controller.signal.aborted) setFailed(true)})
    return () => controller.abort()
    // Its key is the application, and the cluster stays the same.
  }, [])
  if (failed) return <ValidationMessage message="Could not read the latest configuration. Close and try again." />
  if (!latest) return <p role="status">Reading the latest configuration…</p>
  const choices: Array<Choice<ResourceChoice>> = [
    ...(advised ? [{id: 'recommended', name: 'Recommended', description: `With a CPU limit of ${calibrationCPULimit}m, so that pods are not held back.`} as const] : []),
    latest.name ? {id: 'latest', name: 'Latest configuration', description: latest.name} : {id: 'latest', name: 'Application defaults', description: 'No configuration was saved yet.'},
    ...(advised ? [{id: 'custom', name: 'Custom', description: 'Your own, service by service.'} as const] : []),
  ]
  const pick = (id: ResourceChoice) => {
    setChoice(id)
    update({...pods, resources: id === 'latest' ? undefined : id === 'recommended' ? advised : pods.resources ?? advised})
  }
  const place = (value: string) => {
    const nodePool = value === 'latest' ? undefined : value.slice('pool:'.length)
    update({...pods, nodePool, statefulNodePool: nodePool && nodePool !== pods.statefulNodePool ? pods.statefulNodePool : undefined})
  }
  // A pool is only of the stateful services when the microservices have another one.
  const separate = (pool: string) => update({...pods, statefulNodePool: pool || undefined,
    nodePool: pool && (!pods.nodePool || pods.nodePool === pool) ? cluster.nodePools.find(name => name !== pool) : pods.nodePool})
  const alone = cluster.nodePools.length < 2
  return <>
    <section className="simulator-dialog-section"><h3>CPU and memory</h3>
      <Choices name="CPU and memory" items={choices} value={choice} change={pick} />
      {pods.resources && (choice === 'custom'
        ? <ResourceTable value={pods.resources} change={resources => update({...pods, resources})} />
        : <details className="advanced-fields recommended-resources"><summary>Values</summary><ResourceTable value={pods.resources} /></details>)}
    </section>
    <section className="simulator-dialog-section"><h3>Nodes</h3>
      <div className="simulator-fields">
        <label>Microservices<select value={pods.nodePool === undefined ? 'latest' : `pool:${pods.nodePool}`} onChange={event => place(event.target.value)}>
          {latest.placed && <option value="latest">As in {latest.name}</option>}
          <option value="pool:">Any application node</option>
          {cluster.nodePools.map(name => <option key={name} value={`pool:${name}`}>Pool {name}</option>)}
        </select></label>
        {pods.nodePool !== undefined && stateful.length > 0 && <label title={stateful.join(', ')}>Stateful services ({stateful.length})<select disabled={alone} value={pods.statefulNodePool ?? ''} onChange={event => separate(event.target.value)}>
          <option value="">With the microservices</option>
          {cluster.nodePools.map(name => <option key={name} value={name}>Pool {name}</option>)}
        </select></label>}
      </div>
      {pods.nodePool !== undefined && stateful.length > 0 && alone && <p className="details-copy">To give databases and caches a node of their own, add a second application pool to the cluster.</p>}
    </section>
  </>
}
