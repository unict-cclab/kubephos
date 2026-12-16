import {useState} from 'react'
import {shortName, type MapEdge, type MapVertex} from './NetworkMap'
import {latencyText, whole} from './performance'

// A machine of a cluster: its vCPUs and the memory its pods may use, when known.
export type ClusterMachine = {threads: number; memoryBytes?: number}
// A cluster of the drawing: its machines, and its area, the connection it runs on, which
// the clusters of one site share.
export type ClusterVertex = MapVertex & {machines: ClusterMachine[]; area: string}

type Point = [number, number]
type Area = {name: string; hue: string; from: Point; to: Point}
type Speed = 'fast' | 'medium' | 'slow' | 'none'

// Each cluster takes a cell of its area, on a pad, its machines standing on it.
const cell = 120, pad = 34, gap = 110, thickness = 14
// Up to four machines are drawn; the detail of the cluster tells how many it has.
const machineSpots: Point[][] = [[[0, 0]], [[-11, 9], [11, -9]], [[-1, -14], [-15, 10], [13, 11]], [[-13, -13], [13, -13], [-13, 13], [13, 13]]]
// Areas take these hues in order, then a neutral one: they keep clear of the speed colors.
const hues = 4
// Machines of older benchmarks, which did not record memory, are drawn with this much.
const unknownMemory = 8 * 2 ** 30

// The drawing looks down on the floor at an angle: x runs down to the right, y down to the left.
const iso = ([x, y]: Point, z = 0): Point => [(x - y) * .866, (x + y) * .5 - z]
const points = (corners: Point[]) => corners.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ')
const rectangle = ([x0, y0]: Point, [x1, y1]: Point, z = 0) => [iso([x0, y0], z), iso([x1, y0], z), iso([x1, y1], z), iso([x0, y1], z)]
const depth = ([x, y]: Point) => x + y
const pair = (a: string, b: string) => a < b ? `${a}\n${b}` : `${b}\n${a}`
const median = (values: number[]) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)]
const speed = (latency?: number): Speed => latency === undefined ? 'none' : latency < 1000 ? 'fast' : latency < 10_000 ? 'medium' : 'slow'
const roundTrip = (edge: MapEdge) => edge.error ? undefined : edge.latencyMicroseconds ?? 0

// Areas sit on a grid, in the order of their first cluster; the clusters of an area fill
// a square of cells.
function layout(vertices: ClusterVertex[]) {
  const names = [...new Set(vertices.map(vertex => vertex.area))]
  const grid = Math.ceil(Math.sqrt(names.length))
  const spots = new Map<string, Point>()
  const areas: Area[] = []
  let x = 0, y = 0, row = 0
  names.forEach((name, index) => {
    if (index && index % grid === 0) [x, y, row] = [0, y + row + gap, 0]
    const members = vertices.filter(vertex => vertex.area === name)
    const columns = Math.ceil(Math.sqrt(members.length)), rows = Math.ceil(members.length / columns)
    members.forEach((vertex, at) => spots.set(vertex.id, [x + (at % columns + .5) * cell, y + (Math.floor(at / columns) + .5) * cell]))
    areas.push({name, hue: index < hues ? `iso-hue-${index}` : 'iso-hue-other', from: [x, y], to: [x + columns * cell, y + rows * cell]})
    x += columns * cell + gap
    row = Math.max(row, rows * cell)
  })
  return {areas, spots}
}

// A machine as a building: taller with more vCPUs, wider with more memory, on a square
// root scale so that a large machine does not crush the others.
function Building({at: [x, y], machine, scale}: {at: Point; machine: ClusterMachine; scale: number}) {
  const height = (8 + 6.5 * Math.sqrt(Math.max(machine.threads, 1))) * scale
  const half = (3.5 + 1.3 * Math.sqrt((machine.memoryBytes || unknownMemory) / 2 ** 30)) * scale
  const floors: number[] = []
  for (let z = 6; z < height - 3; z += 6) floors.push(z)
  return <g className="iso-map-building">
    <polygon className="iso-map-left" points={points([iso([x - half, y + half]), iso([x + half, y + half]), iso([x + half, y + half], height), iso([x - half, y + half], height)])} />
    <polygon className="iso-map-right" points={points([iso([x + half, y - half]), iso([x + half, y + half]), iso([x + half, y + half], height), iso([x + half, y - half], height)])} />
    <polygon className="iso-map-top" points={points(rectangle([x - half, y - half], [x + half, y + half], height))} />
    {floors.map(z => {
      const [x1, y1] = iso([x - half + 2, y + half], z), [x2, y2] = iso([x + half - 2, y + half], z)
      return <line key={z} x1={x1} y1={y1} x2={x2} y2={y2} />
    })}
  </g>
}

// An arc lifted between two points, like a route on a map, and the point at its middle.
function arc([x1, y1]: Point, [x2, y2]: Point, lift: number) {
  const control: Point = [(x1 + x2) / 2, Math.min(y1, y2) - lift]
  return {path: `M${x1} ${y1}Q${control[0]} ${control[1]} ${x2} ${y2}`, middle: [(x1 + 2 * control[0] + x2) / 4, (y1 + 2 * control[1] + y2) / 4] as Point}
}

function Pill({at: [x, y], latency, width = 68}: {at: Point; latency?: number; width?: number}) {
  return <g className={`iso-map-pill iso-${speed(latency)}`} transform={`translate(${x} ${y})`}>
    <rect x={-width / 2} y={-11} width={width} height={22} rx={11} />
    <text y={4}>{latency === undefined ? '× No route' : latencyText(latency)}</text>
  </g>
}

// The network between the clusters of a multi cluster environment, seen from above at an
// angle: each area is an island in its own hue holding its clusters, each machine a
// building sized by its resources. Arcs between the areas carry their median round trip,
// colored by speed; over a cluster, its own links replace them.
export function IsoClusterMap({label, vertices, edges}: {label: string; vertices: ClusterVertex[]; edges: MapEdge[]}) {
  const [selected, setSelected] = useState<string>()
  const {areas, spots} = layout(vertices)
  const links = edges.filter(edge => spots.has(edge.from) && spots.has(edge.to) && edge.from !== edge.to)
  const vertexOf = new Map(vertices.map(vertex => [vertex.id, vertex]))
  const areaOf = new Map(vertices.map(vertex => [vertex.id, areas.findIndex(area => area.name === vertex.area)]))
  const hub = (id: string) => iso(spots.get(id)!, 16)
  const current = selected ? vertexOf.get(selected) : undefined
  const middle = (area: Area) => iso([(area.from[0] + area.to[0]) / 2, (area.from[1] + area.to[1]) / 2], 10)
  const routes = areas.flatMap((from, a) => areas.slice(a + 1).map((to, step) => {
    const ends = new Set([a, a + step + 1])
    const between = links.filter(edge => areaOf.get(edge.from) !== areaOf.get(edge.to) && ends.has(areaOf.get(edge.from)!) && ends.has(areaOf.get(edge.to)!))
    const measured = between.flatMap(edge => edge.error ? [] : [roundTrip(edge)!])
    return {key: `${from.name}\n${to.name}`, pairs: between.length, latency: measured.length ? median(measured) : undefined, ...arc(middle(from), middle(to), 70 + 45 * step)}
  })).filter(route => route.pairs)
  const corners = areas.flatMap(area => [...rectangle(area.from, area.to, 150), ...rectangle(area.from, area.to), iso([area.from[0], area.to[1] + 70])])
  const [left, top] = [Math.min(...corners.map(([x]) => x)) - 30, Math.min(...corners.map(([, y]) => y)) - 10]
  const [right, bottom] = [Math.max(...corners.map(([x]) => x)) + 30, Math.max(...corners.map(([, y]) => y)) + 30]
  const machines = current?.machines ?? []
  return <figure className="iso-map">
    <svg viewBox={`${left} ${top} ${right - left} ${bottom - top}`} role="img" aria-label={label}>
      {areas.map((area, index) => {
        const within = links.filter(edge => areaOf.get(edge.from) === index && areaOf.get(edge.to) === index)
        const inside = within.flatMap(edge => edge.error ? [] : [roundTrip(edge)!])
        const unreachable = within.length - inside.length
        const [x0, y0] = area.from, [x1, y1] = area.to
        const [lx, ly] = iso([(x0 + x1) / 2, y1], -thickness)
        return <g key={area.name} className={`iso-map-area ${area.hue}`}>
          <polygon className="iso-map-left" points={points([iso([x0, y1]), iso([x1, y1]), iso([x1, y1], -thickness), iso([x0, y1], -thickness)])} />
          <polygon className="iso-map-right" points={points([iso([x1, y0]), iso([x1, y1]), iso([x1, y1], -thickness), iso([x1, y0], -thickness)])} />
          <polygon className="iso-map-top" points={points(rectangle(area.from, area.to))} />
          {area.name && <text className="iso-map-area-name" x={lx - 16} y={ly + 24}>{shortName(area.name, 28)}</text>}
          {within.length > 0 && <text className="iso-map-inside" x={lx - 16} y={ly + 40}>
            <tspan className={`iso-${speed(inside.length ? median(inside) : undefined)}`}>● </tspan>
            {inside.length ? `inside ${latencyText(median(inside))}` : 'inside'}{unreachable > 0 && ` · ${unreachable} no route`}
          </text>}
        </g>
      })}
      {[...vertices].sort((a, b) => depth(spots.get(a.id)!) - depth(spots.get(b.id)!)).map(vertex => {
        const spot = spots.get(vertex.id)!
        const drawn = vertex.machines.length ? vertex.machines.slice(0, machineSpots.length) : [{threads: 1}]
        const placed = drawn.map((machine, index) => ({machine, at: [spot[0] + machineSpots[drawn.length - 1][index][0], spot[1] + machineSpots[drawn.length - 1][index][1]] as Point}))
        const scale = drawn.length > 2 ? .8 : 1
        const height = Math.max(0, ...drawn.map(machine => (8 + 6.5 * Math.sqrt(Math.max(machine.threads, 1))) * scale))
        const [tx, ty] = iso(spot, height + 22)
        const choose = () => setSelected(vertex.id)
        const leave = () => setSelected(undefined)
        const hue = areas[areaOf.get(vertex.id)!]?.hue
        return <g key={vertex.id} className={`iso-map-cluster ${hue}${vertex.id === current?.id ? ' iso-map-active' : ''}`} tabIndex={0} role="button" aria-pressed={vertex.id === current?.id} aria-label={`${vertex.label}${vertex.detail ? `, ${vertex.detail}` : ''}`} onMouseEnter={choose} onMouseLeave={leave} onFocus={choose} onBlur={leave}>
          <title>{vertex.area ? `${vertex.label} · ${vertex.area}` : vertex.label}</title>
          <polygon className="iso-map-pad" points={points(rectangle([spot[0] - pad, spot[1] - pad], [spot[0] + pad, spot[1] + pad]))} />
          {placed.sort((a, b) => depth(a.at) - depth(b.at)).map(({at, machine}) => <Building key={at.join()} at={at} machine={machine} scale={scale} />)}
          <text className="iso-map-name" x={tx} y={ty}>{shortName(vertex.label, 18)}</text>
        </g>
      })}
      {/* Routes fly above the clusters, so that no building hides their round trip. */}
      <g className={current ? 'iso-map-routes iso-map-faded' : 'iso-map-routes'}>
        {routes.map(route => <path key={route.key} className={`iso-map-route iso-${speed(route.latency)}`} d={route.path} strokeWidth={1.5 + Math.sqrt(route.pairs) * 1.6} />)}
        {!current && routes.map(route => <Pill key={route.key} at={route.middle} latency={route.latency} />)}
      </g>
      {current && links.filter(edge => edge.from === current.id || edge.to === current.id).map(edge => {
        const from = hub(current.id), to = hub(edge.from === current.id ? edge.to : edge.from)
        const route = arc(from, to, 24 + Math.hypot(to[0] - from[0], to[1] - from[1]) * .15)
        return <g key={pair(edge.from, edge.to)}>
          <path className={`iso-map-link iso-${speed(roundTrip(edge))}`} d={route.path} />
          <Pill at={route.middle} latency={roundTrip(edge)} width={62} />
        </g>
      })}
    </svg>
    <figcaption>
      <span className="iso-map-caption">{current
        ? `${current.label}${current.area ? ` · ${current.area}` : ''} · ${machines.length} ${machines.length === 1 ? 'node' : 'nodes'} · ${machines.reduce((total, machine) => total + machine.threads, 0)} vCPU${machines.every(machine => machine.memoryBytes) ? ` · ${Math.round(machines.reduce((total, machine) => total + machine.memoryBytes!, 0) / 2 ** 30)} GiB` : ''}`
        : 'Hover a cluster to see its links'}</span>
      <span className="iso-map-legend" aria-hidden="true"><i className="iso-fast" />Under 1 ms<i className="iso-medium" />1–10 ms<i className="iso-slow" />Over 10 ms<i className="iso-none" />No route<b>Height: vCPU · width: memory</b></span>
    </figcaption>
    <table className="visually-hidden"><caption>{label}</caption><thead><tr><th scope="col">From</th><th scope="col">To</th><th scope="col">Round trip</th><th scope="col">Throughput</th></tr></thead>
      <tbody>{links.map(edge => <tr key={pair(edge.from, edge.to)}><td>{vertexOf.get(edge.from)?.label}</td><td>{vertexOf.get(edge.to)?.label}</td><td>{edge.error ? 'No route' : latencyText(edge.latencyMicroseconds ?? 0)}</td><td>{edge.error ? '—' : `${whole(edge.throughputMbps ?? 0)} Mbit/s`}</td></tr>)}</tbody>
    </table>
  </figure>
}
