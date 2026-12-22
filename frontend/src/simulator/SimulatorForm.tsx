import {useState, type FormEvent} from 'react'
import {ClusterFields} from './ClusterFields'
import {HPAFields} from './HPAFields'
import {LoadFields} from './LoadFields'
import {defaultHPA, describeLoad, maxAutoscalers, profileOf, shortHPA, type Conditions, type SimulationRequest, type SimulatorState} from './model'

const durations = [2, 3, 6, 10]
const precisions = [{trials: 4, name: 'Fast'}, {trials: 8, name: 'Normal'}, {trials: 20, name: 'Precise'}]
const difficulties: Array<{key: 'appChanges' | 'sharedNodes' | 'otherApps'; name: string; description: string}> = [
  {key: 'appChanges', name: 'The application changes halfway', description: 'Four services start using 60% more CPU.'},
  {key: 'sharedNodes', name: 'Shared nodes', description: 'Other workloads take 2 cores now and then.'},
  {key: 'otherApps', name: 'Other applications', description: 'Every repetition invents a different one.'},
]

// loadsSeen is the range of the real runs behind a cluster, a safe start for a simulation.
function loadsSeen(state: SimulatorState, clusterId: string, applicationId: string) {
  const [low, high] = (profileOf(state, clusterId, applicationId)?.profile ?? state.reference)?.coverage.load ?? [100, 270]
  return {low: Math.max(1, Math.round(low)), high: Math.round(high)}
}

// firstRequest starts from a calibrated cluster.
function firstRequest(state: SimulatorState): SimulationRequest {
  const known = state.profiles.find(item => item.profile)
  const clusterId = known?.clusterId ?? '', applicationId = known?.applicationId ?? state.referenceApplication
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
  const [simulation, setSimulation] = useState(() => initial ?? firstRequest(state))
  const [pending, setPending] = useState(false)
  const change = (patch: Partial<SimulationRequest>) => setSimulation(value => ({...value, ...patch}))
  const {clusterId, applicationId, load, hpa} = simulation
  const usable = state.autoscalers.filter(item => !item.unavailable)
  const chosen = usable.filter(item => simulation.autoscalerIds.includes(item.id))
  const cluster = state.clusters.find(item => item.id === clusterId)
  const application = state.applications.find(item => item.id === applicationId)
  const profile = profileOf(state, clusterId, applicationId)
  const known = applicationId === state.referenceApplication || Boolean(profile?.profile)
  const toggle = (id: string) => change({autoscalerIds: chosen.some(item => item.id === id) ? chosen.filter(item => item.id !== id).map(item => item.id) : [...chosen.map(item => item.id), id]})
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setPending(true)
    await start({...simulation, autoscalerIds: chosen.map(item => item.id)})
    setPending(false)
  }
  return <form className="simulator-form" onSubmit={event => void submit(event)} aria-label="New simulation">
    <section className="performance-card">
      <h3>Who competes</h3>
      <div className="simulator-match">
        <fieldset className="simulator-side">
          <legend>Your autoscalers <small>Up to {maxAutoscalers}, from the Catalog</small></legend>
          {!state.autoscalers.length && <p className="field-hint">The Catalog has no autoscalers yet. <a href="#catalog">Add one</a>.</p>}
          <div className="simulator-autoscalers">{state.autoscalers.map(item => {
            const checked = chosen.includes(item)
            return <label key={item.id}>
              <input type="checkbox" checked={checked} disabled={Boolean(item.unavailable) || !checked && chosen.length === maxAutoscalers} onChange={() => toggle(item.id)} />
              <span>{item.name}<small>{item.type}{item.unavailable && `. ${item.unavailable}`}</small></span>
            </label>
          })}</div>
        </fieldset>
        <span className="simulator-versus" aria-hidden="true">vs</span>
        <fieldset className="simulator-side">
          <legend>Kubernetes HPA <small>The one to beat, for every service</small></legend>
          <HPAFields hpa={hpa} change={value => change({hpa: value})} />
        </fieldset>
      </div>
    </section>
    <section className="performance-card">
      <h3>Where</h3>
      <ClusterFields state={state} cluster={cluster} application={application} profile={profile} calibrate={() => calibrate(simulation)}
        choose={(clusterId, applicationId) => change({clusterId, applicationId, load: {...load, ...loadsSeen(state, clusterId, applicationId)}})} />
    </section>
    <section className="performance-card">
      <h3>Load</h3>
      <LoadFields load={load} hours={simulation.hours} change={patch => change({load: {...load, ...patch}})} />
      <details className="advanced-fields">
        <summary>More options</summary>
        <div className="simulator-options">
          <div className="simulator-fields">
            <label>Simulated time<select value={simulation.hours} onChange={event => change({hours: Number(event.target.value)})}>{durations.map(hours => <option key={hours} value={hours}>{hours} hours</option>)}</select></label>
            <label>Precision<select value={simulation.trials} onChange={event => change({trials: Number(event.target.value)})}>{precisions.map(item => <option key={item.trials} value={item.trials}>{item.name} ({item.trials} repetitions)</option>)}</select></label>
          </div>
          {difficulties.map(item => <label className="checkbox-field" key={item.key}>
            <input type="checkbox" checked={simulation[item.key]} onChange={event => change({[item.key]: event.target.checked} as Partial<Conditions>)} />
            <span>{item.name}<small>{item.description}</small></span>
          </label>)}
        </div>
      </details>
    </section>
    <footer className="performance-card simulator-start">
      <p>{!chosen.length ? 'Choose an autoscaler.' : !known ? `Calibrate ${cluster?.name} for ${application?.name} first.`
        : <><strong>{chosen.map(item => item.name).join(', ')}</strong> vs <strong>{shortHPA(hpa)}</strong> on {cluster?.name ?? 'the reference cluster'}. {describeLoad(load)}.</>}</p>
      <button className="button primary" disabled={busy || pending || !state.available || !chosen.length || !known}>{busy ? 'A simulation is running' : pending ? 'Starting…' : 'Run simulation'}</button>
    </footer>
  </form>
}
