import {useId, useRef, useState, type KeyboardEvent} from 'react'
import {IsoClusterMap, type ClusterVertex} from './IsoClusterMap'
import {NetworkMap, maxMapVertices, type MapEdge, type MapVertex} from './NetworkMap'
import type {BenchmarkResult} from './performance'

type View = {id: string; title: string; label: string; edges: MapEdge[]} & ({kind: 'clusters'; vertices: ClusterVertex[]} | {kind: 'nodes'; vertices: MapVertex[]})

const mean = (values: number[]) => Math.round(values.reduce((sum, value) => sum + value, 0) / values.length)

// The views of the network: between the clusters of a multi cluster environment, then
// between the nodes of each cluster, each node towards the next one.
export function networkViews(result: BenchmarkResult): View[] {
  const members = result.members ?? []
  const groups = members.length > 1
    ? members.map((name, index) => ({name, prefix: `c${index + 1}/`}))
    : [{name: 'Nodes', prefix: ''}]
  const views: View[] = []
  if (members.length > 1 && result.links?.length) {
    views.push({
      id: 'clusters', title: 'Clusters', label: 'Network between the clusters', kind: 'clusters',
      vertices: groups.map((group, index) => {
        const nodes = result.nodes.filter(node => node.name.startsWith(group.prefix))
        return {id: group.name, label: group.name, machines: nodes.map(node => ({threads: node.machine.threads, memoryBytes: node.memoryBytes})), area: result.areas?.[index] ?? '', detail: nodes.length ? `${nodes.length} ${nodes.length === 1 ? 'node' : 'nodes'} · score ${mean(nodes.map(node => node.scores.overall))}` : undefined}
      }),
      edges: result.links.map(link => ({from: link.from, to: link.to, latencyMicroseconds: link.latencyMicroseconds, throughputMbps: link.throughputMbps, error: link.error})),
    })
  }
  for (const group of groups) {
    const nodes = result.nodes.filter(node => node.name.startsWith(group.prefix))
    if (nodes.length < 2 || nodes.length > maxMapVertices || !nodes.some(node => node.network)) continue
    views.push({
      id: `nodes-${group.prefix || 'all'}`, title: `${group.name} nodes`, label: `Network between the nodes${members.length > 1 ? ` of ${group.name}` : ''}`, kind: 'nodes',
      vertices: nodes.map(node => ({id: node.name, label: node.name.slice(group.prefix.length), detail: `score ${node.scores.overall}`})),
      edges: nodes.filter(node => node.network).map(node => ({from: node.name, to: group.prefix + node.network!.peer, latencyMicroseconds: node.network!.latencyMicroseconds, throughputMbps: node.network!.throughputMbps})),
    })
  }
  return views
}

// The network of a benchmark as schematics, one view at a time.
export function NetworkPanel({result}: {result: BenchmarkResult}) {
  const views = networkViews(result)
  const [active, setActive] = useState(views[0]?.id)
  const list = useRef<HTMLDivElement>(null)
  const id = useId()
  if (!views.length) return null
  const current = views.find(view => view.id === active) ?? views[0]
  const keyDown = (event: KeyboardEvent, index: number) => {
    const offset = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? views.length - 1 : offset ? (index + offset + views.length) % views.length : -1
    if (next < 0) return
    event.preventDefault()
    setActive(views[next].id)
    list.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')[next]?.focus()
  }
  return <section className="network-panel" aria-labelledby={`${id}-title`}>
    <div className="network-panel-header">
      <h4 id={`${id}-title`}>Network</h4>
      <span>Median round trip · TCP throughput</span>
    </div>
    {views.length > 1 && <div className="network-tabs" role="tablist" aria-label="Network views" ref={list}>{views.map((view, index) => <button key={view.id} type="button" role="tab" id={`${id}-${view.id}`} aria-controls={`${id}-panel`} aria-selected={view.id === current.id} tabIndex={view.id === current.id ? 0 : -1} onClick={() => setActive(view.id)} onKeyDown={event => keyDown(event, index)} title={view.title}>{view.title}</button>)}</div>}
    <div id={`${id}-panel`} role={views.length > 1 ? 'tabpanel' : undefined} aria-labelledby={views.length > 1 ? `${id}-${current.id}` : undefined}>
      {current.kind === 'clusters'
        ? <IsoClusterMap key={current.id} label={current.label} vertices={current.vertices} edges={current.edges} />
        : <NetworkMap key={current.id} label={current.label} vertices={current.vertices} edges={current.edges} />}
    </div>
  </section>
}
