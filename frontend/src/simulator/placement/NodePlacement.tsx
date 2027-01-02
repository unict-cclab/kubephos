import {percent} from '../model'
import {clustersOf, servicesOf, type Placement, type PlacedNode} from './model'

// NodePlacement draws the nodes, with the CPU they use and reserve and a square for each pod. The
// pods of the highlighted service stand out. Many clusters have a group each.
export function NodePlacement({name, placement, highlight}: {name: string; placement: Placement; highlight: string}) {
  const services = servicesOf(placement), clusters = clustersOf(placement)
  return <section className="scheduler-placement" aria-label={`Nodes with ${name}`}>
    <h3>{name}</h3>
    {clusters.length === 1 ? <Nodes nodes={placement.nodes} services={services} highlight={highlight} />
      : <div className="scheduler-clusters">{clusters.map(cluster => <div key={cluster} role="group" aria-label={cluster}>
        <h4>{cluster}</h4>
        <Nodes nodes={placement.nodes.filter(node => node.cluster === cluster)} services={services} highlight={highlight} />
      </div>)}</div>}
  </section>
}

function Nodes({nodes, services, highlight}: {nodes: PlacedNode[]; services: string[]; highlight: string}) {
  return <ul>{nodes.map(node => {
    const total = Object.values(node.pods).reduce((sum, pods) => sum + pods, 0)
    return <li key={node.name}>
      <header><strong>{node.name}</strong><span>{total.toFixed(0)} pods</span></header>
      <div className="scheduler-cpu" role="img" aria-label={`CPU: ${percent(node.use, 0)} used, ${percent(node.reserved, 0)} reserved`}>
        <span style={{width: percent(Math.min(1, node.use), 1)}} /><i style={{left: percent(Math.min(1, node.reserved), 1)}} />
      </div>
      <p><strong>{percent(node.use, 0)}</strong> used · {percent(node.reserved, 0)} reserved</p>
      <div className="scheduler-pods" role="img" aria-label={`${node.pods[highlight].toFixed(1)} pods of ${highlight}`}>{services.flatMap(service =>
        Array.from({length: Math.round(node.pods[service])}, (_, index) => <span key={`${service}-${index}`} className={service === highlight ? 'is-highlighted' : undefined} title={service} />))}</div>
    </li>
  })}</ul>
}
