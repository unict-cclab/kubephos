import {useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties} from 'react'
import type {LoadedDataset} from '../resultsData'
import type {PlacementHistory} from '../types'
import {paletteColor} from './results/overview'

export function usablePlacement(value: unknown): value is PlacementHistory {
  if (!value || typeof value !== 'object') return false
  const h = value as PlacementHistory
  return h.status === 'available' && Number.isFinite(h.stepSeconds) && h.stepSeconds > 0 && Array.isArray(h.nodes) && h.nodes.length <= 2000 && h.nodes.every(n => n && typeof n.name === 'string' && typeof n.cluster === 'string' && (n.zone === undefined || typeof n.zone === 'string')) && Array.isArray(h.snapshots) && h.snapshots.length > 0 && h.snapshots.length <= 2000 && h.snapshots.every((f, i) => f && Number.isFinite(Date.parse(f.timestamp)) && (i === 0 || Date.parse(f.timestamp) > Date.parse(h.snapshots[i - 1].timestamp)) && typeof f.observed === 'boolean' && Array.isArray(f.pods) && f.pods.length <= 2000 && f.pods.every(p => p && ['uid', 'name', 'service', 'node', 'cluster'].every(k => typeof p[k as keyof typeof p] === 'string')))
}

export function PlacementReplay({datasets}: {datasets: LoadedDataset[]}) {
  const [runID, setRunID] = useState('')
  const run = datasets.find(d => d.artifact.id === runID) ?? datasets[0]
  const history = useMemo(() => usablePlacement(run?.dataset.spec.placement) ? run.dataset.spec.placement : undefined, [run])
  const [elapsed, setElapsed] = useState(0)
  const playhead = useRef(0)
  const seek = (seconds: number) => {playhead.current = seconds; setElapsed(seconds)}
  const [service, setService] = useState('')
  const [playing, setPlaying] = useState(false)
  const [speed, setSpeed] = useState(1)
  useEffect(() => {seek(0); setService(''); setPlaying(false)}, [run?.artifact.id])
  const services = useMemo(() => [...new Set(history?.snapshots.flatMap(f => f.pods.map(p => p.service)) ?? [])].sort(), [history])
  // Eight hues; from the ninth service on, the same hues as rings, so no two services look alike.
  const paints = useMemo(() => new Map(services.map((name, index) => [name, {color: paletteColor(index), ring: index % 16 >= 8}])), [services])
  const clusters = useMemo(() => {
    const clusters = new Map<string, Node[]>()
    for (const node of history?.nodes ?? []) clusters.set(node.cluster, [...clusters.get(node.cluster) ?? [], node])
    return [...clusters.entries()].sort(([a], [b]) => a.localeCompare(b))
  }, [history])
  const timestamps = useMemo(() => history?.snapshots.map(frame => Date.parse(frame.timestamp)) ?? [], [history])
  const duration = timestamps.length ? (timestamps[timestamps.length - 1] - timestamps[0]) / 1000 : 0
  const position = timestamps.reduce((last, timestamp, index) => timestamp <= (timestamps[0] ?? 0) + elapsed * 1000 ? index : last, 0)
  const frame = history?.snapshots[position]
  const matching = useCallback((snapshot: Snapshot | undefined) => snapshot?.observed ? snapshot.pods.filter(pod => !service || pod.service === service) : undefined, [service])
  const pods = useMemo(() => matching(frame), [matching, frame])
  // The step into this snapshot, which the map animates.
  const before = useMemo(() => matching(history?.snapshots[position - 1]), [matching, history, position])
  useEffect(() => {
    if (!playing || !history) return
    if (playhead.current >= duration) {setPlaying(false); return}
    const from = playhead.current
    const started = Date.now()
    const timer = window.setInterval(() => {
      const next = Math.min(duration, from + (Date.now() - started) / 1000 * speed)
      seek(next)
      if (next >= duration) setPlaying(false)
    }, 100)
    return () => window.clearInterval(timer)
  }, [playing, history, speed, duration])
  const formatTime = (seconds: number) => `${String(Math.floor(seconds / 60)).padStart(2, '0')}:${String(Math.floor(seconds % 60)).padStart(2, '0')}`
  const time = formatTime(elapsed)
  return <section className="placement-replay" aria-label="Placement replay">
    <div className="placement-controls">
      {datasets.length > 1 && <label>Run<select aria-label="Placement run" value={run?.artifact.id ?? ''} onChange={e => setRunID(e.target.value)}>{datasets.map(d => <option key={d.artifact.id} value={d.artifact.id}>{d.label}</option>)}</select></label>}
      {history && <><label>Service<select value={service} onChange={e => setService(e.target.value)}><option value="">All services</option>{services.map(s => <option key={s}>{s}</option>)}</select></label><label>Playback speed<select value={speed} onChange={e => setSpeed(Number(e.target.value))}>{[1, 5, 15, 30].map(s => <option key={s} value={s}>{s}×</option>)}</select></label></>}
    </div>
    {!history ? <p className="muted">Placement history is not available for this run.</p> : <>
      <div className="placement-timeline"><button className="button secondary" onClick={() => {if (elapsed >= duration) seek(0); setPlaying(v => !v)}}>{playing ? 'Pause' : 'Play'}</button><input aria-label="Placement time" type="range" min={0} max={duration} step={1} value={Math.floor(elapsed)} aria-valuetext={time} onChange={e => {setPlaying(false); seek(Number(e.target.value))}} /><output aria-label="Elapsed placement time (minutes:seconds)" aria-live="off">{time} / {formatTime(duration)}</output><span className="muted">Resolution: {history.stepSeconds}s</span></div>
      <p className="placement-status muted" role="status">{frame?.observed ? 'Scheduled replicas' : 'No placement samples at this time.'}</p>
      <PlacementMap clusters={clusters} paints={paints} step={frame?.timestamp ?? ''} pods={pods} before={before} />
    </>}
  </section>
}

type Node = PlacementHistory['nodes'][number]
type Snapshot = PlacementHistory['snapshots'][number]
type Pod = Snapshot['pods'][number]
type Paint = {color: string; ring: boolean}
type Point = {x: number; y: number}
type Link = {from: Point; to: Point; global: boolean}
type Flight = {id: string; paint: Paint; from: Point; via: Point; to: Point; leaving: boolean; delay: number}
const flightMs = 1100
// Beyond this many pods in one step the movement would be noise; the counts still change.
const flightLimit = 40

// Every hub, node and replica row carries its place, so links and flights can find it.
const globalPlace = 'global'
const hubPlace = (cluster: string) => `hub\n${cluster}`
const nodePlace = (cluster: string, node: string) => `node\n${cluster}\n${node}`
const slotPlace = (pod: Pick<Pod, 'cluster' | 'node' | 'service'>) => `slot\n${pod.cluster}\n${pod.node}\n${pod.service}`
const paintStyle = (paint?: Paint) => ({'--service-color': paint?.color ?? paletteColor(0)}) as CSSProperties
const count = (pods: Pod[]) => {
  const counts = new Map<string, Pod[]>()
  for (const pod of pods) counts.set(pod.service, [...counts.get(pod.service) ?? [], pod])
  return [...counts.entries()].sort(([a], [b]) => a.localeCompare(b))
}

// The environment drawn as a network, on two levels when it spans several clusters: the
// global scheduler chooses the cluster of each replica, the local scheduler of that cluster
// chooses its node. Between two snapshots new pods travel down that path, global scheduler,
// local scheduler, node, and removed pods travel back up, so each decision is visible.
function PlacementMap({clusters, paints, step, pods, before}: {clusters: Array<[string, Node[]]>; paints: Map<string, Paint>; step: string; pods?: Pod[]; before?: Pod[]}) {
  const root = useRef<HTMLElement>(null)
  const [links, setLinks] = useState<Link[]>([])
  const [flights, setFlights] = useState<Flight[]>([])
  const shown = useRef(step)
  const multi = clusters.length > 1
  useLayoutEffect(() => {
    const element = root.current
    if (!element) return
    const measure = () => {
      const box = element.getBoundingClientRect()
      if (!box.width) return
      const places = new Map([...element.querySelectorAll('[data-place]')].map(item => [item.getAttribute('data-place')!, item]))
      const rect = (place: string) => places.get(place)?.getBoundingClientRect()
      const bottom = (r: DOMRect) => ({x: r.left - box.left + r.width / 2, y: r.bottom - box.top})
      const top = (r: DOMRect) => ({x: r.left - box.left + r.width / 2, y: r.top - box.top})
      const global = rect(globalPlace)
      const next: Link[] = []
      for (const [cluster, nodes] of clusters) {
        const hub = rect(hubPlace(cluster))
        if (!hub) continue
        if (global) next.push({from: bottom(global), to: top(hub), global: true})
        for (const node of nodes) {
          const target = rect(nodePlace(cluster, node.name))
          if (target) next.push({from: bottom(hub), to: top(target), global: false})
        }
      }
      setLinks(next)
    }
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    return () => observer.disconnect()
  }, [clusters])
  useLayoutEffect(() => {
    const element = root.current
    if (shown.current === step) return
    shown.current = step
    const box = element?.getBoundingClientRect()
    if (!element || !box?.width || !pods || !before || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return
    const places = new Map([...element.querySelectorAll('[data-place]')].map(item => [item.getAttribute('data-place')!, item]))
    const centre = (place: string) => {
      const rect = places.get(place)?.getBoundingClientRect()
      return rect && {x: rect.left - box.left + rect.width / 2, y: rect.top - box.top + rect.height / 2}
    }
    // A replica row that no longer exists falls back to its node.
    const at = (pod: Pod) => centre(slotPlace(pod)) ?? centre(nodePlace(pod.cluster, pod.node))
    // The scheduler that decided: the global one when a pod enters or leaves the environment.
    const origin = (pod: Pod) => centre(multi ? globalPlace : hubPlace(pod.cluster))
    const previous = new Map(before.map(pod => [pod.uid, pod]))
    const current = new Set(pods.map(pod => pod.uid))
    const queued = new Map<string, number>()
    const next: Flight[] = []
    const add = (pod: Pod, from: Point | undefined, via: Point | undefined, to: Point | undefined, leaving: boolean) => {
      const slot = slotPlace(pod)
      const delay = queued.get(slot) ?? 0
      queued.set(slot, delay + 1)
      if (from && to && next.length < flightLimit) next.push({id: `${step}\n${pod.uid}\n${leaving}`, paint: paints.get(pod.service) ?? {color: paletteColor(0), ring: false}, from, via: via ?? {x: (from.x + to.x) / 2, y: (from.y + to.y) / 2}, to, leaving, delay: delay * 140})
    }
    for (const pod of pods) {
      const old = previous.get(pod.uid)
      if (!old) add(pod, origin(pod), multi ? centre(hubPlace(pod.cluster)) : undefined, at(pod), false)
      else if (old.cluster !== pod.cluster || old.node !== pod.node) add(pod, at(old), centre(old.cluster === pod.cluster ? hubPlace(pod.cluster) : globalPlace), at(pod), false)
    }
    for (const pod of before) if (!current.has(pod.uid)) add(pod, at(pod), multi ? centre(hubPlace(pod.cluster)) : undefined, origin(pod), true)
    if (!next.length) return
    setFlights(items => [...items, ...next])
    const ids = new Set(next.map(flight => flight.id))
    window.setTimeout(() => setFlights(items => items.filter(flight => !ids.has(flight.id))), flightMs + Math.max(...next.map(flight => flight.delay)) + 100)
  }, [step, pods, before, paints, multi])
  const point = (name: string, value: Point) => ({[`--${name}-x`]: `${value.x}px`, [`--${name}-y`]: `${value.y}px`})
  return <section className="placement-map" ref={root} data-multi={multi || undefined}>
    {multi && <p className="placement-legend"><span data-level="global">Global scheduler: chooses the cluster</span><span data-level="local">Local scheduler: chooses the node</span></p>}
    <svg className="placement-links" aria-hidden="true">{links.map((link, index) => <line key={index} data-level={link.global ? 'global' : 'local'} x1={link.from.x} y1={link.from.y} x2={link.to.x} y2={link.to.y} />)}</svg>
    {multi && <div className="placement-hub" data-level="global" data-place={globalPlace}><HubGlyph /><span><strong>Global scheduler</strong><span>Chooses the cluster</span></span></div>}
    <div className="placement-clusters">{clusters.map(([cluster, nodes]) => {
      const own = (pods ?? []).filter(pod => pod.cluster === cluster)
      return <section className="placement-cluster" key={cluster} aria-label={`Cluster ${cluster}`}>
        <div className="placement-hub" data-place={hubPlace(cluster)}><HubGlyph /><span><strong>{cluster}</strong><span className="muted">{multi ? 'Local scheduler · chooses the node' : 'Scheduler'}</span></span></div>
        {multi && <div className="placement-totals" aria-label={`Replicas in ${cluster}`}>{count(own).map(([name, list]) => <span key={name} data-ring={paints.get(name)?.ring || undefined} style={paintStyle(paints.get(name))}><i />{name}<strong aria-label={`${list.length} replicas in ${cluster}`}>{list.length}</strong></span>)}</div>}
        <div className="placement-nodes">{nodes.map(node => {
          const local = own.filter(pod => pod.node === node.name)
          return <article className="placement-node" key={node.name} data-place={nodePlace(cluster, node.name)}>
            <header><NodeGlyph /><h5>{node.name}</h5>{node.zone && node.zone !== cluster && <span className="muted">{node.zone}</span>}</header>
            <div className="placement-replicas">{count(local).map(([name, list]) => <span className="placement-service" key={name} data-place={slotPlace(list[0])} data-ring={paints.get(name)?.ring || undefined} style={paintStyle(paints.get(name))} title={list.map(pod => pod.name).join('\n')}>
              <span className="placement-pods" aria-hidden="true">{list.slice(0, 6).map(pod => <i key={pod.uid} />)}</span>
              <span>{name}</span>
              <strong aria-label={`${list.length} replicas`}>{list.length}</strong>
            </span>)}{!local.length && <span className="muted">{pods ? 'No matching replicas' : 'No samples'}</span>}</div>
          </article>
        })}</div>
      </section>
    })}</div>
    {flights.map(flight => <span key={flight.id} className="placement-flight" data-leaving={flight.leaving || undefined} data-ring={flight.paint.ring || undefined} style={{...paintStyle(flight.paint), ...point('from', flight.from), ...point('via', flight.via), ...point('to', flight.to), animationDelay: `${flight.delay}ms`} as CSSProperties} />)}
  </section>
}

const HubGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="3" /><path d="M12 2v4M12 18v4M2 12h4M18 12h4M4.9 4.9l2.8 2.8M16.3 16.3l2.8 2.8M4.9 19.1l2.8-2.8M16.3 7.7l2.8-2.8" /></svg>
const NodeGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="7" rx="1.5" /><rect x="3" y="13" width="18" height="7" rx="1.5" /><path d="M7 7.5h.01M7 16.5h.01" /></svg>
