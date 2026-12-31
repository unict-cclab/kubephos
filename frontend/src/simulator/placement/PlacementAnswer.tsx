import {useState} from 'react'
import {FormTabs} from '../../components/FormTabs'
import {compare, percent} from '../model'
import {clustersOf, descheduler, placementVerdict, scheduler, servicesOf, type Kind, type PlacementOutcome, type PlacementResult} from './model'
import {NodePlacement} from './NodePlacement'
import '../../clusterPerformance/clusterPerformance.css'
import '../../components/results/results.css'
import '../simulator.css'
import './placement.css'

const marks = {better: '✓', even: '≈', worse: '✕'}

// PlacementAnswer is the result of a simulation of schedulers or deschedulers, on one cluster or many.
// No page shows it yet: see "Schedulers, deschedulers and many clusters" in simulator/README.md.
export function PlacementAnswer({result, hours}: {result: PlacementResult; hours: number}) {
  const [kind, [base, ...tried]] = 'schedulers' in result ? [scheduler, result.schedulers] : [descheduler, result.deschedulers]
  const [focus, setFocus] = useState(0)
  const chosen = tried[focus]
  const services = servicesOf(base.placement)
  const [highlight, setHighlight] = useState(services[0])
  const {outcome, title, text} = placementVerdict(kind, chosen, base)
  const last = hours < 24 ? 'hour' : 'day'
  return <div className="simulator-result">
    {tried.length > 1 && <div className="resource-tabs" role="group" aria-label={kind.name}>{tried.map((item, index) => <button type="button" key={item.name} className={index === focus ? 'active' : ''} aria-pressed={index === focus} onClick={() => setFocus(index)}>{item.name}</button>)}</div>}
    <div className={`performance-card simulator-answer is-${outcome}`}>
      <div className="simulator-verdict"><span aria-hidden="true">{marks[outcome]}</span><div><h3>{title}</h3><p>{text}</p></div></div>
      <Figures kind={kind} chosen={chosen} base={base} />
    </div>
    <div className="performance-card results-page"><FormTabs label="Details" items={[
      {id: 'nodes', title: 'Nodes', content: <div className="scheduler-nodes">
        <label>Highlight<select value={highlight} onChange={event => setHighlight(event.target.value)}>{services.map(service => <option key={service}>{service}</option>)}</select></label>
        <div className="scheduler-compared">
          <NodePlacement name={chosen.name} placement={chosen.placement} highlight={highlight} />
          <NodePlacement name={base.name} placement={base.placement} highlight={highlight} />
        </div>
        <p className="field-hint">Each square is a pod, on average in the last {last}. The bar is the CPU used, the mark the CPU reserved.</p>
      </div>},
      {id: 'pods', title: 'Pods by node', content: <PodsByNode outcome={chosen} last={last} />},
    ]} /></div>
  </div>
}

function Figures({kind, chosen, base}: {kind: Kind; chosen: PlacementOutcome; base: PlacementOutcome}) {
  const {autoscaler: tried, hpa: usual} = compare(chosen, base)
  const figure = (name: string, hint: string, value: number, other: number, show: (value: number) => string) => {
    const same = show(value) === show(other)
    return <div title={hint}><dt>{name}</dt><dd><strong>{show(value)}</strong>
      <span className={same ? undefined : value < other ? 'is-better' : 'is-worse'}>{same ? 'The same' : value < other ? '▼ Lower' : '▲ Higher'}</span><small>{kind.usual}: {show(other)}</small></dd></div>
  }
  const {placement} = chosen
  return <dl className="simulator-figures">
    {figure('Slow requests', 'Requests that take over half a second', tried.slow, usual.slow, percent)}
    {clustersOf(placement).length > 1 && <>
      {figure('Time between clusters', 'What a request spends on the network from a cluster to another', placement.milliseconds, base.placement.milliseconds, value => `${value.toFixed(0)} ms`)}
      {figure('Calls between clusters', 'Calls answered by a pod of another cluster', placement.crossing, base.placement.crossing, value => percent(value, 0))}
    </>}
    {figure('Node imbalance', 'CPU of the busiest node minus that of the least busy one', placement.imbalance, base.placement.imbalance, value => percent(value, 0))}
    {figure('Services on one node', 'Services with more than one pod, all on the same node: they stop with it', placement.together, base.placement.together, value => percent(value, 0))}
    {figure('Pending pods', 'Pods that found no node, on average', placement.pending, base.placement.pending, value => value.toFixed(1))}
    {kind === descheduler && <div title="Pods moved to another node. Each one has to start again"><dt>Evictions per hour</dt><dd><strong>{placement.evictions.toFixed(0)}</strong></dd></div>}
  </dl>
}

function PodsByNode({outcome: {name, placement}, last}: {outcome: PlacementOutcome; last: string}) {
  return <><div className="performance-table-wrap"><table className="performance-table" aria-label="Pods by node">
    <thead><tr><th scope="col">Service</th>{placement.nodes.map(node => <th scope="col" key={node.name}>{node.name}</th>)}</tr></thead>
    <tbody>{servicesOf(placement).map(service => <tr key={service}><th scope="row">{service}</th>{placement.nodes.map(node => <td key={node.name}>{node.pods[service].toFixed(1)}</td>)}</tr>)}</tbody></table></div>
    <p className="field-hint">With {name}, averages of the last {last}.</p></>
}
