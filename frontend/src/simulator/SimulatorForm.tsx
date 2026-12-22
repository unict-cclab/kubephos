import {useState, type FormEvent} from 'react'
import {loads, maxAutoscalers, type Conditions, type SimulatorState, type Simulation} from './model'

const durations = [2, 3, 6, 10]
const precisions = [{trials: 4, name: 'Fast'}, {trials: 8, name: 'Normal'}, {trials: 20, name: 'Precise'}]
const difficulties: Array<{key: 'appChanges' | 'sharedNodes' | 'otherApps'; name: string; description: string}> = [
  {key: 'appChanges', name: 'The application changes halfway', description: 'Four services start using 60% more CPU.'},
  {key: 'sharedNodes', name: 'Shared nodes', description: 'Other workloads take 2 cores now and then.'},
  {key: 'otherApps', name: 'Other applications', description: 'Every repetition invents a different one instead of Online Boutique.'},
]

function LoadShape({shape}: {shape: (x: number) => number}) {
  const points = Array.from({length: 121}, (_, index) => `${(index * .8).toFixed(1)},${(26 - 22 * shape(index / 120)).toFixed(1)}`)
  return <svg viewBox="0 0 96 28" preserveAspectRatio="none" aria-hidden="true"><polyline points={points.join(' ')} vectorEffect="non-scaling-stroke" /></svg>
}

export function SimulatorForm({state, running, start, stop}: {state: SimulatorState; running?: Simulation; start: (conditions: Conditions, autoscalerIds: string[]) => Promise<void>; stop: () => Promise<void>}) {
  const [chosen, setChosen] = useState<string[]>(() => state.autoscalers.filter(item => !item.unavailable).slice(0, 1).map(item => item.id))
  const [conditions, setConditions] = useState<Conditions>({load: 'wave', hours: 3, trials: 8, appChanges: false, sharedNodes: false, otherApps: false, hpa: {cpuUtilization: 70, minReplicas: 1, maxReplicas: 10}})
  const [pending, setPending] = useState(false)
  const change = (patch: Partial<Conditions>) => setConditions(value => ({...value, ...patch}))
  const act = async (action: () => Promise<void>) => {
    setPending(true)
    await action()
    setPending(false)
  }
  const submit = (event: FormEvent) => {
    event.preventDefault()
    void act(() => start(conditions, chosen))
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
      <legend>Load</legend>
      <div className="simulator-loads">{loads.map(load => <label key={load.id} title={load.description}>
        <input className="visually-hidden" type="radio" name="load" checked={conditions.load === load.id} onChange={() => change({load: load.id})} />
        <LoadShape shape={load.shape} /><span>{load.name}</span>
      </label>)}</div>
      <p className="field-hint">{loads.find(load => load.id === conditions.load)?.description}</p>
    </fieldset>
    <fieldset disabled={Boolean(running)} className="simulator-length">
      <legend className="visually-hidden">Duration</legend>
      <label>Simulated time<select value={conditions.hours} onChange={event => change({hours: Number(event.target.value)})}>{durations.map(hours => <option key={hours} value={hours}>{hours} hours</option>)}</select></label>
      <label>Precision<select value={conditions.trials} onChange={event => change({trials: Number(event.target.value)})}>{precisions.map(item => <option key={item.trials} value={item.trials}>{item.name} ({item.trials}×)</option>)}</select></label>
    </fieldset>
    <fieldset disabled={Boolean(running)}>
      <legend>Compare with</legend>
      <p className="field-hint">A Kubernetes HPA with these settings.</p>
      <div className="simulator-length">
        <label>CPU target (%)<input type="number" min={1} max={500} required value={conditions.hpa.cpuUtilization || ''} onChange={event => change({hpa: {...conditions.hpa, cpuUtilization: Number(event.target.value)}})} /></label>
        <label>Max replicas<input type="number" min={1} max={1000} required value={conditions.hpa.maxReplicas || ''} onChange={event => change({hpa: {...conditions.hpa, maxReplicas: Number(event.target.value)}})} /></label>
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
    </div> : <button className="button primary" disabled={pending || !state.available || !chosen.length}>{pending ? 'Starting…' : 'Run simulation'}</button>}
  </form>
}
