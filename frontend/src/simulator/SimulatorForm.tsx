import {useState, type FormEvent} from 'react'
import {ClusterFields} from './ClusterFields'
import {LoadFields} from './LoadFields'
import {NumberField} from './NumberField'
import {maxAutoscalers, profileOf, type Conditions, type SimulatorState, type Simulation} from './model'

export type SimulationRequest = Conditions & {clusterId: string; applicationId: string; autoscalerIds: string[]}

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

export function SimulatorForm({state, running, start, stop, calibrate}: {
  state: SimulatorState; running?: Simulation; start: (simulation: SimulationRequest) => Promise<void>; stop: () => Promise<void>
  calibrate: (simulation: SimulationRequest) => void
}) {
  // A calibrated cluster comes first.
  const [target, setTarget] = useState(() => {
    const known = state.profiles.find(item => item.profile)
    return {clusterId: known?.clusterId ?? '', applicationId: known?.applicationId ?? state.referenceApplication}
  })
  const [chosen, setChosen] = useState<string[]>(() => state.autoscalers.filter(item => !item.unavailable).slice(0, 1).map(item => item.id))
  const [conditions, setConditions] = useState<Conditions>(() => ({load: {shape: 'wave', ...loadsSeen(state, target.clusterId, target.applicationId), period: 20, spike: 5}, hours: 3, trials: 8, appChanges: false, sharedNodes: false, otherApps: false, hpa: {cpuUtilization: 70, minReplicas: 1, maxReplicas: 10}}))
  const [pending, setPending] = useState(false)
  const change = (patch: Partial<Conditions>) => setConditions(value => ({...value, ...patch}))
  const cluster = state.clusters.find(item => item.id === target.clusterId)
  const application = state.applications.find(item => item.id === target.applicationId)
  const profile = profileOf(state, target.clusterId, target.applicationId)
  const known = target.applicationId === state.referenceApplication || Boolean(profile?.profile)
  const simulation: SimulationRequest = {...conditions, ...target, autoscalerIds: chosen}
  const choose = (clusterId: string, applicationId: string) => {
    setTarget({clusterId, applicationId})
    setConditions(value => ({...value, load: {...value.load, ...loadsSeen(state, clusterId, applicationId)}}))
  }
  const act = async (action: () => Promise<void>) => {
    setPending(true)
    await action()
    setPending(false)
  }
  const submit = (event: FormEvent) => {
    event.preventDefault()
    void act(() => start(simulation))
  }
  return <form className="performance-card simulator-form" onSubmit={submit} aria-label="New simulation">
    <fieldset disabled={Boolean(running)}>
      <legend>Autoscalers</legend>
      <p className="field-hint">Up to {maxAutoscalers}, from the Catalog, with their default settings.</p>
      {!state.autoscalers.length && <p className="field-hint">The Catalog has no autoscalers yet. <a href="#catalog">Add one</a>.</p>}
      <div className="simulator-autoscalers">{state.autoscalers.map(item => <label className="checkbox-field" key={item.id}>
        <input type="checkbox" checked={chosen.includes(item.id)} disabled={Boolean(item.unavailable) || !chosen.includes(item.id) && chosen.length === maxAutoscalers} onChange={event => setChosen(ids => event.target.checked ? [...ids, item.id] : ids.filter(id => id !== item.id))} />
        <span>{item.name}<small>{item.type}{item.unavailable && `. ${item.unavailable}`}</small></span>
      </label>)}</div>
    </fieldset>
    <fieldset disabled={Boolean(running)}>
      <legend>Where</legend>
      <ClusterFields state={state} cluster={cluster} application={application} profile={profile} choose={choose} calibrate={() => calibrate(simulation)} />
    </fieldset>
    <fieldset disabled={Boolean(running)}>
      <legend>Load</legend>
      <LoadFields load={conditions.load} change={patch => change({load: {...conditions.load, ...patch}})} />
    </fieldset>
    <fieldset disabled={Boolean(running)} className="simulator-fields">
      <legend className="visually-hidden">Duration</legend>
      <label>Simulated time<select value={conditions.hours} onChange={event => change({hours: Number(event.target.value)})}>{durations.map(hours => <option key={hours} value={hours}>{hours} hours</option>)}</select></label>
      <label>Precision<select value={conditions.trials} onChange={event => change({trials: Number(event.target.value)})}>{precisions.map(item => <option key={item.trials} value={item.trials}>{item.name} ({item.trials}×)</option>)}</select></label>
    </fieldset>
    <fieldset disabled={Boolean(running)}>
      <legend>Compare with</legend>
      <p className="field-hint">A Kubernetes HPA with these settings.</p>
      <div className="simulator-fields">
        <NumberField label="CPU target (%)" value={conditions.hpa.cpuUtilization} min={1} max={500} change={value => change({hpa: {...conditions.hpa, cpuUtilization: value}})} />
        <NumberField label="Max replicas" value={conditions.hpa.maxReplicas} min={1} max={1000} change={value => change({hpa: {...conditions.hpa, maxReplicas: value}})} />
      </div>
    </fieldset>
    <details className="advanced-fields">
      <summary>Harder conditions</summary>
      <fieldset disabled={Boolean(running)}>
        {difficulties.map(item => <label className="checkbox-field" key={item.key}>
          <input type="checkbox" checked={conditions[item.key]} onChange={event => change({[item.key]: event.target.checked})} />
          <span>{item.name}<small>{item.description}</small></span>
        </label>)}
      </fieldset>
    </details>
    {running ? <div className="benchmark-progress" role="status">
      <div className="benchmark-progress-label"><span>{running.percent ? 'Simulating' : 'Reading the autoscalers'}</span><strong>{running.percent}%</strong></div>
      <div className="benchmark-progress-bar" role="progressbar" aria-label="Simulation progress" aria-valuemin={0} aria-valuemax={100} aria-valuenow={running.percent}><div style={{width: `${Math.max(2, running.percent)}%`}} /></div>
      <button type="button" className="button secondary compact" disabled={pending} onClick={() => void act(stop)}>Stop</button>
    </div> : <button className="button primary" disabled={pending || !state.available || !chosen.length || !known}>{pending ? 'Starting…' : 'Run simulation'}</button>}
  </form>
}
