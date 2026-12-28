import {useState, type ReactNode} from 'react'
import {ActionIcon} from '../components/ActionIcon'
import {FormTabs} from '../components/FormTabs'
import {TimeChart, type ChartPanel} from '../components/results/TimeChart'
import '../components/results/results.css'
import {formatDate} from '../lib'
import {confidence, describeCalibration, type Confidence} from './confidence'
import {compare, describeHours, describeHPA, describeLoad, describePlace, percent, simulationTitle, verdict, type Comparison, type Measure, type Outcome, type ProfileSummary, type Reference, type SavedSettings, type Simulation, type SimulationResult} from './model'

const measures: Array<{id: Measure; name: string; unit: string; factor: number; description: string}> = [
  {id: 'slow', name: 'Slow requests', unit: 'percent', factor: 100, description: 'Requests that take over half a second. Lower is better.'},
  {id: 'pods', name: 'Pods', unit: 'count', factor: 1, description: 'Pods running in all.'},
  {id: 'cores', name: 'Reserved CPU', unit: 'cores', factor: 1, description: 'Cores the pods reserve on the nodes: most of the cost.'},
  {id: 'nodeWaiting', name: 'Crowded nodes', unit: 'percent', factor: 100, description: 'How long work waits for a CPU on the nodes. Above 40%, slow requests explode.'},
]
const minute = 60_000
const marks = {better: '✓', even: '≈', worse: '✕'}

// The HPA keeps its color whatever it is compared with.
const color = (index: number) => `var(--chart-${index === 0 ? 2 : index === 1 ? 1 : index + 1})`

function Empty({title, children}: {title: string; children: ReactNode}) {
  return <div className="performance-empty"><strong>{title}</strong><p>{children}</p></div>
}

const trust = {high: 'High confidence', medium: 'Medium confidence', low: 'Low confidence'}

// The missing actions are not possible: calibrate needs the cluster of the simulation, changeHPA
// and reuse settings that still exist.
export interface ResultActions {
  calibrate?: () => void
  changeHPA?: () => void
  reuse?: () => void
  keep: () => void
  rename: () => void
  remove: () => void
  stop: () => void
}

export function SimulatorResult({simulation, reference, actions}: {simulation: Simulation; reference?: Reference; actions: ResultActions}) {
  const {settings, status, kept} = simulation
  const facts = [describePlace(settings), describeLoad(settings.load), `${describeHours(settings.hours)} after the first hour`, `${settings.trials} repetitions`, settings.appChanges && 'application changes halfway', settings.sharedNodes && 'shared nodes', settings.otherApps && 'other applications'].filter(Boolean)
  return <section className="simulator-result" aria-label="Result">
    <header className="simulator-heading">
      <div><h2>{simulationTitle(simulation)}</h2><p>{formatDate(simulation.startedAt)} · {facts.join(' · ')}{settings.autoscalers.filter(item => item.commit).map(item => <span key={item.id}> · {item.name} at <code>{item.commit!.slice(0, 7)}</code></span>)}</p></div>
      <div className="simulator-actions">
        {actions.reuse && status !== 'running' && <button type="button" className="button secondary compact" onClick={actions.reuse}>Edit and run again</button>}
        <button type="button" className="icon-button simulator-keep" aria-pressed={kept} aria-label="Keep" title={kept ? 'Kept' : 'Keep'} onClick={actions.keep}><ActionIcon name="star" /></button>
        <button type="button" className="icon-button" aria-label="Rename" title="Rename" onClick={actions.rename}><ActionIcon name="edit" /></button>
        {status !== 'running' && <button type="button" className="icon-button" aria-label="Delete" title="Delete" onClick={actions.remove}><ActionIcon name="delete" /></button>}
      </div>
    </header>
    {status === 'running' && <Progress percent={simulation.percent} stop={actions.stop} />}
    {status === 'stopped' && <Empty title="Simulation stopped">It has no result.</Empty>}
    {status === 'failed' && <p className="performance-error" role="alert">{simulation.error}</p>}
    {simulation.result && <Answer key={simulation.id} result={simulation.result} settings={settings} reference={reference} actions={actions} />}
  </section>
}

function Progress({percent: done, stop}: {percent: number; stop: () => void}) {
  return <div className="performance-card benchmark-progress" role="status">
    <div className="benchmark-progress-label"><span>{done ? 'Simulating' : 'Reading the autoscalers'}</span><strong>{done}%</strong></div>
    <div className="benchmark-progress-bar" role="progressbar" aria-label="Simulation progress" aria-valuemin={0} aria-valuemax={100} aria-valuenow={done}><div style={{width: `${Math.max(2, done)}%`}} /></div>
    <button type="button" className="button secondary compact" onClick={stop}>Stop</button>
  </div>
}

function Answer({result, settings, reference, actions: {calibrate, changeHPA}}: {result: SimulationResult; settings: SavedSettings; reference?: Reference; actions: ResultActions}) {
  const comparedWith = describeHPA(settings.hpa)
  const [hpa, ...tried] = result.autoscalers
  const [focus, setFocus] = useState(0)
  const [measure, setMeasure] = useState<Measure>('slow')
  const autoscaler = tried[focus]
  const comparison = compare(autoscaler, hpa)
  const {outcome, title, text} = verdict(comparison)
  const trusted = confidence(settings, [hpa, autoscaler])
  const shown = measures.find(item => item.id === measure)!
  const pointMinutes = result.pointMinutes ?? 1
  const every = pointMinutes * minute
  const panels: ChartPanel[] = [
    {id: 'load', title: 'Load (requests per second)', unit: 'requests_per_second', series: [{id: 'load', label: 'Load', color: 'var(--muted-foreground)', points: result.load.map((v, index) => ({t: index * every, v}))}]},
    {id: measure, title: shown.name, unit: shown.unit, series: result.autoscalers.map((item, index) => {
      const {middle, low, high} = item.series[measure]
      return {id: String(index), label: item.name, short: index ? item.name : 'HPA', color: color(index), points: middle.map((v, at) => ({t: at * every, v: v * shown.factor})), band: low.map((value, at): [number, number] => [value * shown.factor, high[at] * shown.factor])}
    })},
  ]
  return <>
    {tried.length > 1 && <div className="resource-tabs" role="group" aria-label="Autoscaler">{tried.map((item, index) => <button type="button" key={item.name} className={index === focus ? 'active' : ''} aria-pressed={index === focus} onClick={() => setFocus(index)}>{item.name}</button>)}</div>}
    <div className={`performance-card simulator-answer is-${outcome}`}>
      <div className="simulator-verdict"><span aria-hidden="true">{marks[outcome]}</span><div><h3>{title}</h3><p>{text}</p></div></div>
      <Figures comparison={comparison} />
      <div className="simulator-note"><p><strong>Compared with:</strong> {comparedWith}.</p>
        {changeHPA && <button type="button" className="button secondary compact" onClick={changeHPA}>Change the HPA</button>}</div>
      {trusted && <Trusted confidence={trusted} calibrate={calibrate} />}
    </div>
    <div className="performance-card results-page"><FormTabs label="Details" items={[
      {id: 'time', title: 'Over time', content: <div className="simulator-time">
        <label className="simulator-measure"><span className="visually-hidden">Measure</span><select value={measure} onChange={event => setMeasure(event.target.value as Measure)}>{measures.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
        <TimeChart panels={panels} ariaLabel={`${shown.name} and load over time`} axisLabel="Time from the start; the averages leave out the first hour" />
        <p className="field-hint">{shown.description} The line is the typical repetition; half of them fall within the band.{pointMinutes > 1 && ` Each point is the mean of ${pointMinutes} minutes.`}</p>
      </div>},
      {id: 'numbers', title: 'All numbers', content: <Numbers hpa={hpa} tried={tried} comparedWith={comparedWith} />},
      {id: 'services', title: 'Services', content: <Services autoscaler={autoscaler} hpa={hpa} last={settings.hours < 24 ? 'hour' : 'day'} />},
      ...(settings.calibration ? [{id: 'trust', title: 'How far to trust it', content: <ClusterCheck name={settings.cluster!.name} summary={settings.calibration} />}] : reference ? [{id: 'trust', title: 'How far to trust it', content: <Trust reference={reference} />}] : []),
    ]} /></div>
  </>
}

function Trusted({confidence: {level, reasons}, calibrate}: {confidence: Confidence; calibrate?: () => void}) {
  return <div className={`simulator-note simulator-trust is-${level}`}>
    <div><h3>{trust[level]}</h3>{reasons.length > 1 ? <ul>{reasons.map(reason => <li key={reason}>{reason}</li>)}</ul> : <p>{reasons[0]}</p>}</div>
    {level !== 'high' && calibrate && <button type="button" className="button secondary compact" onClick={calibrate}>Run a calibration</button>}
  </div>
}

function Figures({comparison: {autoscaler, hpa, cost}}: {comparison: Comparison}) {
  // better: whether less is better; undefined when neither is.
  const figure = (name: string, value: string, other: string, change: number, better?: boolean, hint?: string) => {
    const same = Math.abs(change) < .02
    const amount = change > 1 ? `${(1 + change).toFixed(1)} times` : `${percent(Math.abs(change), 0)} ${change < 0 ? 'less' : 'more'}`
    return <div title={hint}><dt>{name}</dt><dd><strong>{value}</strong>
      <span className={same || !better ? undefined : change < 0 ? 'is-better' : 'is-worse'}>{same ? 'As the HPA' : `${change < 0 ? '▼' : '▲'} ${amount}`}</span><small>HPA: {other}</small></dd></div>
  }
  const ratio = (value: number, base: number) => value / Math.max(base, 1e-9) - 1
  return <dl className="simulator-figures">
    {figure('Slow requests', percent(autoscaler.slow), percent(hpa.slow), ratio(autoscaler.slow, hpa.slow), true, 'Requests that take over half a second')}
    {figure('Cloud cost', `${autoscaler.cost.toFixed(1)} cores`, `${hpa.cost.toFixed(1)} cores`, cost, true, 'Reserved CPU and memory: 1 core is worth 8 GiB')}
    {figure('Pods', autoscaler.pods.toFixed(0), hpa.pods.toFixed(0), ratio(autoscaler.pods, hpa.pods))}
    {figure('New pods per hour', autoscaler.born.toFixed(0), hpa.born.toFixed(0), ratio(autoscaler.born, hpa.born), true, 'Every new pod costs CPU and slows requests down')}
  </dl>
}

function Numbers({hpa, tried, comparedWith}: {hpa: Outcome; tried: Outcome[]; comparedWith: string}) {
  return <><div className="performance-table-wrap"><table className="performance-table" aria-label="All numbers">
    <thead><tr><th scope="col">Autoscaler</th><th scope="col">Slow requests</th><th scope="col">Cost</th><th scope="col">CPU</th><th scope="col">Memory</th><th scope="col">Pods</th><th scope="col">New pods/h</th><th scope="col">Faster</th></tr></thead>
    <tbody>{[hpa, ...tried].map((item, index) => {
      const {autoscaler, cost, faster, trials} = compare(item, hpa)
      return <tr key={index}><th scope="row">{item.name}</th><td>{percent(autoscaler.slow)}</td><td>{index ? `${cost < 0 ? '−' : '+'}${percent(Math.abs(cost), 0)}` : '—'}</td><td>{autoscaler.cores.toFixed(1)} <small>cores</small></td><td>{autoscaler.memory.toFixed(1)} <small>GiB</small></td><td>{autoscaler.pods.toFixed(0)}</td><td>{autoscaler.born.toFixed(0)}</td><td>{index ? `${faster} of ${trials}` : '—'}</td></tr>
    })}</tbody></table></div>
    <p className="field-hint">Averages after the first hour. The Kubernetes HPA is the {comparedWith}. Cost is the difference from it; Faster, in how many repetitions it had fewer slow requests.</p></>
}

function Services({autoscaler, hpa, last}: {autoscaler: Outcome; hpa: Outcome; last: string}) {
  return <><div className="performance-table-wrap"><table className="performance-table" aria-label="Services">
    <thead><tr><th scope="col">Service</th><th scope="col">Pods</th><th scope="col">HPA pods</th><th scope="col">CPU request</th><th scope="col">HPA CPU request</th><th scope="col">CPU used</th><th scope="col">HPA CPU used</th></tr></thead>
    <tbody>{autoscaler.services.map((service, index) => {
      const other = hpa.services[index]
      return <tr key={service.name}><th scope="row">{service.name}</th><td>{service.pods.toFixed(1)}</td><td>{other.pods.toFixed(1)}</td><td>{(1000 * service.cpuRequest).toFixed(0)} <small>m</small></td><td>{(1000 * other.cpuRequest).toFixed(0)} <small>m</small></td><td>{percent(service.utilization, 0)}</td><td>{percent(other.utilization, 0)}</td></tr>
    })}</tbody></table></div>
    <p className="field-hint">Averages of the last {last}. CPU used is relative to the request of a pod.</p></>
}

function ClusterCheck({name, summary: {hardware, coverage, calibration}}: {name: string; summary: ProfileSummary}) {
  const {slow, slowError, nodeUse} = calibration.check
  return <><div className="performance-table-wrap"><table className="performance-table" aria-label="Real and simulated runs">
    <thead><tr><th scope="col">{name}</th><th scope="col">Real</th><th scope="col">Simulated</th></tr></thead>
    <tbody>
      <tr><th scope="row">Slow requests</th><td>{percent(slow[0], 1)}</td><td>{percent(slow[1], 1)}</td></tr>
      <tr><th scope="row">CPU used on the nodes</th><td>{percent(nodeUse[0], 0)}</td><td>{percent(nodeUse[1], 0)}</td></tr>
    </tbody></table></div>
    <p className="field-hint">From {describeCalibration(calibration)} on {hardware.nodes} nodes with {hardware.cores} cores and {Math.round(hardware.memoryGiB)} GiB in all, at {Math.round(coverage.load[0])} to {Math.round(coverage.load[1])} requests per second. Each part of the runs is predicted without having seen it. Over five minutes, slow requests are off by {percent(slowError, 1)} on average.</p></>
}

function Trust({reference: {description, hardware, validation}}: {reference: Reference}) {
  return <><div className="performance-table-wrap"><table className="performance-table" aria-label="Real and simulated runs">
    <thead><tr><th scope="col">Real run</th><th scope="col">Slow requests</th><th scope="col">Simulated</th><th scope="col">Pods</th><th scope="col">Simulated</th><th scope="col">New pods per hour</th><th scope="col">Simulated</th></tr></thead>
    <tbody>{validation.map(run => <tr key={run.name}><th scope="row">{run.name}</th><td>{percent(run.slow[0], 1)}</td><td>{percent(run.slow[1], 1)} <small>({percent(run.slowRange[0], 0)}–{percent(run.slowRange[1], 0)})</small></td><td>{run.pods[0]}</td><td>{run.pods[1]}</td><td>{run.born[0]}</td><td>{run.born[1]}</td></tr>)}</tbody></table></div>
    <p className="field-hint">The simulated cluster copies {hardware.nodes} nodes with {hardware.cores} cores and {hardware.memoryGiB} GiB in all ({hardware.cpu}). {description}</p>
    <p className="field-hint">The simulator recognizes the versions that do much worse than the others, but is optimistic: a little about the latest ones, a lot about the worst run. Use it to choose between autoscalers, not to predict exact values.</p></>
}
