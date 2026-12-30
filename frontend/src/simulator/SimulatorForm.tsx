import {useId, useState, type FormEvent, type ReactNode} from 'react'
import {ClusterFields} from './ClusterFields'
import {HPAFields} from './HPAFields'
import {LoadFields} from './LoadFields'
import {ResourceFields} from './ResourceFields'
import {defaultHPA, describeHours, describeLoad, describeResources, maxAutoscalers, profileOf, shortHPA, type Conditions, type SimulationRequest, type SimulatorState} from './model'

const durations = [2, 3, 6, 10, 24, 3 * 24, 7 * 24, 30 * 24]
const precisions = [{trials: 4, name: 'Fast'}, {trials: 8, name: 'Normal'}, {trials: 20, name: 'Precise'}]
const difficulties: Array<{key: 'appChanges' | 'sharedNodes' | 'otherApps'; name: string; description: string}> = [
  {key: 'appChanges', name: 'The application changes halfway', description: 'Four services start using 60% more CPU.'},
  {key: 'sharedNodes', name: 'Shared nodes', description: 'Other workloads take 2 cores now and then.'},
  {key: 'otherApps', name: 'Other applications', description: 'Every repetition invents a different one, with its own CPU and memory.'},
]

// loadsSeen is the range of the real runs behind a cluster, a safe start for a simulation.
function loadsSeen(state: SimulatorState, clusterId: string, applicationId: string) {
  const [low, high] = (profileOf(state, clusterId, applicationId)?.profile ?? state.reference)?.coverage.load ?? [100, 270]
  return {low: Math.max(1, Math.round(low)), high: Math.round(high)}
}

const exists = (state: SimulatorState, clusterId: string) => state.clusters.some(item => item.id === clusterId)

// firstRequest starts from a calibrated cluster.
function firstRequest(state: SimulatorState): SimulationRequest {
  const known = state.profiles.find(item => item.profile && exists(state, item.clusterId))
  const clusterId = known?.clusterId ?? state.clusters[0]?.id ?? '', applicationId = known?.applicationId ?? state.referenceApplication
  return {
    clusterId, applicationId, autoscalerIds: state.autoscalers.filter(item => !item.unavailable).slice(0, 1).map(item => item.id),
    load: {shape: 'wave', ...loadsSeen(state, clusterId, applicationId), period: 20, spike: 5},
    hours: 3, trials: 8, appChanges: false, sharedNodes: false, otherApps: false, hpa: defaultHPA,
  }
}

// initial are the settings of an earlier simulation to start from.
export function SimulatorForm({state, initial, busy, start, calibrate}: {
  state: SimulatorState; initial?: SimulationRequest; busy: boolean
  start: (simulation: SimulationRequest) => Promise<boolean>; calibrate: (simulation: SimulationRequest) => void
}) {
  const [simulation, setSimulation] = useState(() => {
    const first = firstRequest(state)
    return !initial ? first : exists(state, initial.clusterId) ? initial : {...initial, clusterId: first.clusterId}
  })
  const [pending, setPending] = useState(false)
  const change = (patch: Partial<SimulationRequest>) => setSimulation(value => ({...value, ...patch}))
  const {clusterId, applicationId, load, hpa, otherApps} = simulation
  const resources = otherApps ? undefined : simulation.resources
  const usable = state.autoscalers.filter(item => !item.unavailable)
  const chosen = usable.filter(item => simulation.autoscalerIds.includes(item.id))
  const cluster = state.clusters.find(item => item.id === clusterId)
  const application = state.applications.find(item => item.id === applicationId)
  const profile = profileOf(state, clusterId, applicationId)
  const services = profile?.services ?? (applicationId === state.referenceApplication ? state.reference?.services : undefined)
  const known = applicationId === state.referenceApplication || Boolean(profile?.profile)
  const toggle = (id: string) => change({autoscalerIds: chosen.some(item => item.id === id) ? chosen.filter(item => item.id !== id).map(item => item.id) : [...chosen.map(item => item.id), id]})
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setPending(true)
    await start({...simulation, resources, autoscalerIds: chosen.map(item => item.id)})
    setPending(false)
  }
  const autoscalers = <div className="simulator-choices">{usable.map(item => {
    const checked = chosen.includes(item)
    return <label key={item.id}>
      <input type="checkbox" checked={checked} disabled={!checked && chosen.length === maxAutoscalers} onChange={() => toggle(item.id)} />
      <span>{item.name}<small>{item.type}</small></span>
    </label>
  })}</div>
  const unusable = state.autoscalers.filter(item => item.unavailable)
  const problem = !chosen.length ? 'Choose at least one autoscaler.' : !cluster ? 'Add a cluster first.' : !application ? 'Choose an application.' : !known ? `Calibrate ${cluster.name} for ${application.name} first.` : !state.available ? 'The simulator is not running.' : ''
  return <form className="simulator-form" onSubmit={event => void submit(event)} aria-label="New simulation">
    <div className="simulator-steps">
      <Step number={1} title="Autoscalers" hint={`Up to ${maxAutoscalers}, from the Catalog.`}>
        {usable.length ? autoscalers : <p className="field-hint">The Catalog has no autoscaler to simulate. <a href="#catalog">Add one</a>.</p>}
        {unusable.length > 0 && <details className="advanced-fields">
          <summary>{unusable.length} cannot be simulated</summary>
          <ul className="simulator-unusable">{unusable.map(item => <li key={item.id}><strong>{item.name}</strong> {item.unavailable}</li>)}</ul>
        </details>}
      </Step>
      <Step number={2} title="HPA to beat" hint="The Kubernetes autoscaler they are compared with, the same for every service.">
        <HPAFields hpa={hpa} change={value => change({hpa: value})} />
      </Step>
      <Step number={3} title="Cluster and application" hint="What to imitate.">
        <ClusterFields state={state} cluster={cluster} application={application} profile={profile} calibrate={() => calibrate(simulation)}
          choose={(clusterId, applicationId) => change({clusterId, applicationId, resources: undefined, load: {...load, ...loadsSeen(state, clusterId, applicationId)}})} />
      </Step>
      <Step number={4} title="CPU and memory" hint="What each pod requests, and its limits.">
        {otherApps ? <p className="field-hint">Invented applications have their own.</p>
          : services ? <ResourceFields key={`${clusterId} ${applicationId}`} services={services} recommended={application?.recommended} value={resources} change={resources => change({resources})} />
            : <p className="field-hint">Known after a calibration.</p>}
      </Step>
      <Step number={5} title="Load" hint="The requests that users send.">
        <LoadFields load={load} hours={simulation.hours} change={patch => change({load: {...load, ...patch}})} />
        <details className="advanced-fields">
          <summary>Make it harder</summary>
          <div className="simulator-options">{difficulties.map(item => <label className="checkbox-field" key={item.key}>
            <input type="checkbox" checked={simulation[item.key]} onChange={event => change({[item.key]: event.target.checked} as Partial<Conditions>)} />
            <span>{item.name}<small>{item.description}</small></span>
          </label>)}</div>
        </details>
      </Step>
    </div>
    <aside className="performance-card simulator-summary" aria-label="Summary">
      <h3>Summary</h3>
      <dl>
        <div><dt>Autoscalers</dt><dd>{chosen.map(item => item.name).join(', ') || '—'}</dd></div>
        <div><dt>Against</dt><dd>{shortHPA(hpa)}</dd></div>
        <div><dt>Where</dt><dd>{cluster ? `${application?.name} on ${cluster.name}` : '—'}</dd></div>
        <div><dt>CPU and memory</dt><dd>{otherApps ? 'Of the invented applications' : describeResources(resources)}</dd></div>
        <div><dt>Load</dt><dd>{describeLoad(load)}</dd></div>
      </dl>
      <label>Simulated time<select value={simulation.hours} onChange={event => change({hours: Number(event.target.value)})}>{durations.map(hours => <option key={hours} value={hours}>{describeHours(hours)}</option>)}</select></label>
      <label>Precision<select value={simulation.trials} onChange={event => change({trials: Number(event.target.value)})}>{precisions.map(item => <option key={item.trials} value={item.trials}>{item.name} ({item.trials} repetitions)</option>)}</select></label>
      <button className="button primary" disabled={busy || pending || Boolean(problem)}>{busy ? 'A simulation is running' : pending ? 'Starting…' : 'Run simulation'}</button>
      {problem && <p className="field-hint">{problem}</p>}
    </aside>
  </form>
}

function Step({number, title, hint, children}: {number: number; title: string; hint: string; children: ReactNode}) {
  const id = useId()
  return <section className="performance-card simulator-step" aria-labelledby={id}>
    <header><span aria-hidden="true">{number}</span><div><h3 id={id}>{title}</h3><p>{hint}</p></div></header>
    {children}
  </section>
}
