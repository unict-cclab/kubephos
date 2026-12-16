import {useId} from 'react'
import {ClusterGlyph, NodeGlyph} from '../components/ClusterMark'
import {latencyText, whole} from './performance'

export type MapVertex = {id: string; label: string; detail?: string}
export type MapEdge = {from: string; to: string; latencyMicroseconds?: number; throughputMbps?: number; error?: string}
// A map draws either the clusters of a multi cluster environment or the nodes of a cluster.
export type MapKind = 'cluster' | 'node'

type Size = {width: number; height: number}
const width = 640, height = 300
const boxes: Record<MapKind, Size> = {cluster: {width: 176, height: 62}, node: {width: 152, height: 52}}
// The characters a name fits in its box; a longer one loses its middle, since names of
// the same environment tend to differ at their end (app-1, app-2).
const nameLength: Record<MapKind, number> = {cluster: 15, node: 12}
export const shortName = (name: string, length: number) => name.length <= length
  ? name
  : `${name.slice(0, Math.ceil((length - 1) / 2))}…${name.slice(name.length - Math.floor((length - 1) / 2))}`
// Beyond this many machines the drawing gets crowded; the table below still lists them.
export const maxMapVertices = 8

type Point = {x: number; y: number}

// Two vertices face each other; more sit on an ellipse, the first at the top.
function layout(count: number): Point[] {
  if (count === 1) return [{x: width / 2, y: height / 2}]
  if (count === 2) return [{x: 120, y: height / 2}, {x: width - 120, y: height / 2}]
  const points = Array.from({length: count}, (_, index) => {
    const angle = -Math.PI / 2 + index * 2 * Math.PI / count
    return {x: width / 2 + 215 * Math.cos(angle), y: height / 2 + 105 * Math.sin(angle)}
  })
  // An odd count leaves more room below than above: centre the drawing.
  const ys = points.map(point => point.y)
  const shift = height / 2 - (Math.min(...ys) + Math.max(...ys)) / 2
  return points.map(point => ({x: point.x, y: point.y + shift}))
}

// Where a line from a to b leaves the box around a.
function boxEdge(a: Point, b: Point, box: Size): Point {
  const dx = b.x - a.x, dy = b.y - a.y
  const scale = 1 / Math.max(Math.abs(dx) / (box.width / 2 + 6), Math.abs(dy) / (box.height / 2 + 6))
  return {x: a.x + dx * scale, y: a.y + dy * scale}
}

const edgeTitle = (edge: MapEdge, from: string, to: string) => edge.error
  ? `${from} → ${to}: ${edge.error}`
  : `${from} → ${to}: ${latencyText(edge.latencyMicroseconds ?? 0)} median round trip, ${whole(edge.throughputMbps ?? 0)} Mbit/s`

// The mark of a vertex: a cluster wears the KubePhos cluster glyph on a tile in the brand
// color; a node is one of its nodes.
function VertexMark({kind}: {kind: MapKind}) {
  if (kind === 'node') return <><rect className="network-map-tile network-map-tile-node" width={30} height={30} rx={7} /><g className="network-map-node-glyph" transform="translate(3 3)"><NodeGlyph /></g></>
  return <><rect className="network-map-tile" width={30} height={30} rx={7} />
    <g className="network-map-glyph" transform="translate(3 3)"><ClusterGlyph /></g></>
}

// A schematic of the network between the nodes of a cluster or between clusters: each
// measured link carries its median round trip and throughput; one that could not be
// measured is dashed.
export function NetworkMap({label, kind, vertices, edges, directed = false}: {label: string; kind: MapKind; vertices: MapVertex[]; edges: MapEdge[]; directed?: boolean}) {
  const box = boxes[kind]
  const points = new Map(vertices.map((vertex, index) => [vertex.id, layout(vertices.length)[index]]))
  const names = new Map(vertices.map(vertex => [vertex.id, vertex.label]))
  const drawn = edges.filter(edge => points.has(edge.from) && points.has(edge.to) && edge.from !== edge.to)
  const order = new Map(vertices.map((vertex, index) => [vertex.id, index]))
  const arrow = `network-map-arrow-${useId().replace(/[^a-zA-Z0-9]/g, '')}`
  return <figure className="network-map">
    <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={label}>
      <defs><marker id={arrow} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0 0L8 4L0 8z" className="network-map-arrowhead" /></marker></defs>
      {drawn.map(edge => {
        const a = points.get(edge.from)!, b = points.get(edge.to)!
        // A link measured both ways bends to its own side, enough that the two labels stay apart.
        const bend = drawn.some(other => other.from === edge.to && other.to === edge.from) ? 48 : 0
        const length = Math.hypot(b.x - a.x, b.y - a.y)
        const normal = {x: -(b.y - a.y) / length, y: (b.x - a.x) / length}
        const control = {x: (a.x + b.x) / 2 + normal.x * bend, y: (a.y + b.y) / 2 + normal.y * bend}
        const start = boxEdge(a, bend ? control : b, box), end = boxEdge(b, bend ? control : a, box)
        // Labels of links between neighbours sit midway; across the drawing, nearer their start.
        const steps = Math.abs(order.get(edge.from)! - order.get(edge.to)!)
        const across = vertices.length > 3 && steps !== 1 && steps !== vertices.length - 1
        const t = across ? .32 : .5
        const at = bend
          ? {x: (1 - t) ** 2 * start.x + 2 * (1 - t) * t * control.x + t * t * end.x, y: (1 - t) ** 2 * start.y + 2 * (1 - t) * t * control.y + t * t * end.y}
          : {x: start.x + (end.x - start.x) * t, y: start.y + (end.y - start.y) * t}
        const title = edgeTitle(edge, names.get(edge.from)!, names.get(edge.to)!)
        return <g key={`${edge.from}>${edge.to}`} className={edge.error ? 'network-map-link network-map-down' : 'network-map-link'}>
          <title>{title}</title>
          <path d={bend ? `M${start.x} ${start.y}Q${control.x} ${control.y} ${end.x} ${end.y}` : `M${start.x} ${start.y}L${end.x} ${end.y}`} markerEnd={directed ? `url(#${arrow})` : undefined} />
          <path className="network-map-hit" d={bend ? `M${start.x} ${start.y}Q${control.x} ${control.y} ${end.x} ${end.y}` : `M${start.x} ${start.y}L${end.x} ${end.y}`} />
          <g transform={`translate(${at.x} ${at.y})`}>
            <rect x={-48} y={-17} width={96} height={34} rx={9} />
            {edge.error
              ? <><text className="network-map-value" y={-1}>× Unreachable</text><text className="network-map-detail" y={11}>no route</text></>
              : <><text className="network-map-value" y={-1}>{latencyText(edge.latencyMicroseconds ?? 0)}</text><text className="network-map-detail" y={11}>{whole(edge.throughputMbps ?? 0)} Mbit/s</text></>}
          </g>
        </g>
      })}
      {vertices.map(vertex => {
        const point = points.get(vertex.id)!
        const top = kind === 'cluster' ? 19 : 17
        return <g key={vertex.id} className={`network-map-vertex network-map-${kind}`} transform={`translate(${point.x - box.width / 2} ${point.y - box.height / 2})`}>
          <title>{vertex.label}</title>
          <rect className="network-map-card" width={box.width} height={box.height} rx={10} />
          <g transform={`translate(10 ${(box.height - 30) / 2})`}><VertexMark kind={kind} /></g>
          <text className="network-map-kind" x={50} y={top}>{kind === 'cluster' ? 'CLUSTER' : 'NODE'}</text>
          <text className="network-map-name" x={50} y={top + 15}>{shortName(vertex.label, nameLength[kind])}</text>
          {vertex.detail && <text className="network-map-detail" x={50} y={top + 29}>{vertex.detail}</text>}
        </g>
      })}
    </svg>
    <table className="visually-hidden"><caption>{label}</caption><thead><tr><th scope="col">From</th><th scope="col">To</th><th scope="col">Round trip</th><th scope="col">Throughput</th></tr></thead>
      <tbody>{drawn.map(edge => <tr key={`${edge.from}>${edge.to}`}><td>{names.get(edge.from)}</td><td>{names.get(edge.to)}</td><td>{edge.error ? 'Unreachable' : latencyText(edge.latencyMicroseconds ?? 0)}</td><td>{edge.error ? '—' : `${whole(edge.throughputMbps ?? 0)} Mbit/s`}</td></tr>)}</tbody>
    </table>
  </figure>
}
