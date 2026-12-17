import {useId, useRef, useState, type KeyboardEvent, type PointerEvent} from 'react'
import {shortName, type MapEdge, type MapVertex} from './networkMap'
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
// Dragging the background turns the floor this many degrees a pixel; an arrow key, a step.
const degreesPerPixel = .4, rotationStep = 15
const turn = (angle: number) => (angle % 360 + 360) % 360

// The drawing looks down on the floor at an angle: x runs down to the right, y down to the left.
const projection = (angle: number) => ([x, y]: Point, z = 0): Point => {
  const radians = angle * Math.PI / 180
  const rx = x * Math.cos(radians) - y * Math.sin(radians)
  const ry = x * Math.sin(radians) + y * Math.cos(radians)
  return [(rx - ry) * .866, (rx + ry) * .5 - z]
}
const points = (corners: Point[]) => corners.map(([x, y]) => `${x.toFixed(1)},${y.toFixed(1)}`).join(' ')
function geometry(angle: number) {
  const iso = projection(angle)
  const rectangle = ([x0, y0]: Point, [x1, y1]: Point, z = 0) => [iso([x0, y0], z), iso([x1, y0], z), iso([x1, y1], z), iso([x0, y1], z)]
  const depth = (at: Point) => iso(at)[1]
  return {iso, rectangle, depth}
}
const pair = (a: string, b: string) => `${a}>${b}`
const median = (values: number[]) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)]
const speed = (latency?: number): Speed => latency === undefined ? 'none' : latency < 1000 ? 'fast' : latency < 10_000 ? 'medium' : 'slow'
const roundTrip = (edge: MapEdge) => edge.error ? undefined : edge.latencyMicroseconds ?? 0
// The failures listed under the map, and why each link has no route: older benchmarks
// recorded no reason.
const shownFailures = 6
const unreachable = 'The clusters could not reach each other'
const failureReason = (error: string) => error.startsWith(unreachable) ? error.slice(unreachable.length).replace(/^[.:]\s*/, '') || 'No reason recorded: run the benchmark again to see it.' : error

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
function Building({at: [x, y], machine, scale, angle}: {at: Point; machine: ClusterMachine; scale: number; angle: number}) {
  const {iso, rectangle, depth} = geometry(angle)
  const height = (8 + 6.5 * Math.sqrt(Math.max(machine.threads, 1))) * scale
  const half = (3.5 + 1.3 * Math.sqrt((machine.memoryBytes || unknownMemory) / 2 ** 30)) * scale
  const floors: number[] = []
  for (let z = 6; z < height - 3; z += 6) floors.push(z)
  const corners: Point[] = [[x-half,y-half],[x+half,y-half],[x+half,y+half],[x-half,y+half]]
  const sides = corners.map((a,index) => ({a,b:corners[(index+1)%4],index})).sort((a,b)=>depth(a.a)+depth(a.b)-depth(b.a)-depth(b.b))
  return <g className="iso-map-building">
    {sides.map(({a,b,index})=><g key={index}>
      <polygon className={index%2 ? 'iso-map-right' : 'iso-map-left'} points={points([iso(a),iso(b),iso(b,height),iso(a,height)])}/>
      {floors.map(z=>{const [x1,y1]=iso(a,z),[x2,y2]=iso(b,z);return <line key={z} x1={x1} y1={y1} x2={x2} y2={y2}/>})}
    </g>)}
    <polygon className="iso-map-top" points={points(rectangle([x-half,y-half],[x+half,y+half],height))}/>
  </g>
}

// An arc lifted between two points, like a route on a map, and the point at its middle.
function arc([x1, y1]: Point, [x2, y2]: Point, lift: number) {
  const control: Point = [(x1 + x2) / 2, Math.min(y1, y2) - lift]
  return {path: `M${x1} ${y1}Q${control[0]} ${control[1]} ${x2} ${y2}`, middle: [(x1 + 2 * control[0] + x2) / 4, (y1 + 2 * control[1] + y2) / 4] as Point}
}

function Pill({at: [x, y], latency, throughput, width = 68}: {at: Point; latency?: number; throughput?: number; width?: number}) {
  return <g className={`iso-map-pill iso-${speed(latency)}`} transform={`translate(${x} ${y})`}>
    <rect x={-width / 2} y={-11} width={width} height={throughput === undefined ? 22 : 36} rx={11} />
    <text y={4}>{latency === undefined ? '× No route' : latencyText(latency)}</text>
    {throughput !== undefined && <text className="iso-map-throughput" y={18}>{whole(throughput)} Mbit/s</text>}
  </g>
}

type LabelBox = {x: number; y: number; width: number; height: number}
const overlaps = (a: LabelBox, b: LabelBox) => a.x < b.x+b.width+6 && a.x+a.width+6 > b.x && a.y < b.y+b.height+6 && a.y+a.height+6 > b.y
// Search near each route, reserving room for both buildings and earlier labels.
export function placeMapLabels(anchors: Point[], width: number, height: number, obstacles: LabelBox[]): Point[] {
  const occupied = [...obstacles]
  return anchors.map(([x,y])=>{
    for(let ring=0; ;ring++) {
      for(let dx=-ring;dx<=ring;dx++) for(let dy=-ring;dy<=ring;dy++) {
        if(Math.max(Math.abs(dx),Math.abs(dy))!==ring) continue
        const at: Point=[x+dx*(width+12),y+dy*(height+12)]
        const box={x:at[0]-width/2,y:at[1]-11,width,height}
        if(occupied.some(other=>overlaps(box,other))) continue
        occupied.push(box)
        return at
      }
    }
  })
}

// The network between the clusters of a multi cluster environment, seen from above at an
// angle: each area is an island in its own hue holding its clusters, each machine a
// building sized by its resources. Arcs between the areas carry their median round trip,
// colored by speed; over a cluster, its own links replace them.
export function IsoClusterMap({label, vertices, edges, kind = 'clusters'}: {label: string; vertices: ClusterVertex[]; edges: MapEdge[]; kind?: 'clusters' | 'nodes'}) {
  const [angle, setAngle] = useState(0)
  const [zoom, setZoom] = useState(1)
  const [pan, setPan] = useState<Point>([0,0])
  // Dragging an area or a cluster pans the view; dragging the background turns the floor.
  const drag = useRef<{id: number; x: number; y: number; mode: 'pan' | 'rotate'; pan: Point; angle: number; width: number; height: number} | undefined>(undefined)
  const {iso, rectangle, depth} = geometry(angle)
  const arrow = `iso-map-arrow-${useId().replace(/[^a-zA-Z0-9]/g, '')}`
  const nodes = kind === 'nodes'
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
  const detailedLinks = links.map(edge => {
        const from = hub(edge.from), to = hub(edge.to)
        const route = arc(from, to, 24 + Math.hypot(to[0] - from[0], to[1] - from[1]) * .15)
        // Reciprocal node measurements stay separate, including their direction.
        if (nodes && links.some(other => other.from === edge.to && other.to === edge.from)) {
          const dx = to[0]-from[0], dy = to[1]-from[1], length = Math.hypot(dx,dy)
          const control: Point = [(from[0]+to[0])/2-dy/length*65, (from[1]+to[1])/2+dx/length*65-35]
          route.path = `M${from[0]} ${from[1]}Q${control[0]} ${control[1]} ${to[0]} ${to[1]}`
          route.middle = [(from[0]+2*control[0]+to[0])/4,(from[1]+2*control[1]+to[1])/4]
        }
        return {edge,...route}
  })
  const obstacles = vertices.map(vertex=>{
    const at=iso(spots.get(vertex.id)!)
    const height=Math.max(0,...vertex.machines.map(machine=>8+6.5*Math.sqrt(Math.max(machine.threads,1))))+35
    return {x:at[0]-62,y:at[1]-height,width:124,height:height+12}
  })
  const badgeWidth=nodes ? 86 : 68, badgeHeight=nodes ? 36 : 22
  const shownLinks=detailedLinks.filter(({edge})=>current ? edge.from===current.id || edge.to===current.id : nodes)
  const overviewBadges=nodes ? [] : placeMapLabels(routes.map(route=>route.middle),badgeWidth,badgeHeight,obstacles)
  const focusedBadges=new Map(vertices.map(vertex=>[vertex.id,placeMapLabels(detailedLinks.filter(({edge})=>edge.from===vertex.id || edge.to===vertex.id).map(route=>route.middle),badgeWidth,badgeHeight,obstacles)]))
  const badges=current ? focusedBadges.get(current.id)! : overviewBadges
  // Reserve every focus layout up front: hovering must not move the figure beneath the pointer.
  const reservedBadges=[...overviewBadges,...[...focusedBadges.values()].flat()]
  const corners = [...areas.flatMap(area => [...rectangle(area.from, area.to, nodes ? 90 : 150), ...rectangle(area.from, area.to), iso([area.from[0], area.to[1] + 70])]), ...reservedBadges.flatMap(([x,y]): Point[]=>[[x-badgeWidth/2-8,y-18],[x+badgeWidth/2+8,y+badgeHeight+8]])]
  const [left, top] = [Math.min(...corners.map(([x]) => x)) - 30, Math.min(...corners.map(([, y]) => y)) - 10]
  const [right, bottom] = [Math.max(...corners.map(([x]) => x)) + 30, Math.max(...corners.map(([, y]) => y)) + 30]
  const machines = current?.machines ?? []
  const failures = links.filter(edge => edge.error && (!current || edge.from === current.id || edge.to === current.id))
  const viewWidth = (right-left)/zoom, viewHeight = (bottom-top)/zoom
  const reset = () => {setAngle(0);setZoom(1);setPan([0,0])}
  const rotateByKey = (event: KeyboardEvent<SVGSVGElement>) => {
    const step = event.key === 'ArrowLeft' ? -rotationStep : event.key === 'ArrowRight' ? rotationStep : 0
    if (!step) return
    event.preventDefault()
    setAngle(value => turn(value + step))
  }
  const stopDrag = (event: PointerEvent<SVGSVGElement>) => {
    if (drag.current?.id !== event.pointerId) return
    drag.current = undefined
    if (event.currentTarget.hasPointerCapture?.(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId)
  }
  return <figure className="iso-map">
    <div className="iso-map-controls" role="group" aria-label="Map controls">
      <button type="button" className="button secondary compact" aria-label="Zoom out" disabled={zoom<=.5} onClick={()=>setZoom(value=>Math.max(.5,value/1.25))}>−</button>
      <button type="button" className="button secondary compact" aria-label="Zoom in" disabled={zoom>=3} onClick={()=>setZoom(value=>Math.min(3,value*1.25))}>+</button>
      <button type="button" className="button secondary compact" onClick={reset}>Reset view</button>
    </div>
    <svg viewBox={`${(left+right-viewWidth)/2+pan[0]} ${(top+bottom-viewHeight)/2+pan[1]} ${viewWidth} ${viewHeight}`} role="img" aria-label={label}
      tabIndex={0} aria-keyshortcuts="ArrowLeft ArrowRight" onKeyDown={rotateByKey}
      onPointerDown={event=>{
        if(event.button!==0) return
        const bounds=event.currentTarget.getBoundingClientRect()
        const scale=Math.min(bounds.width/viewWidth,bounds.height/viewHeight)
        if(!scale) return
        const mode=event.target instanceof Element && event.target.closest('.iso-map-area, .iso-map-cluster') ? 'pan' : 'rotate'
        drag.current={id:event.pointerId,x:event.clientX,y:event.clientY,mode,pan:[...pan],angle,width:1/scale,height:1/scale}
        event.currentTarget.setPointerCapture?.(event.pointerId)
      }}
      onPointerMove={event=>{
        const start=drag.current
        if(!start || start.id!==event.pointerId) return
        if(start.mode==='rotate') setAngle(turn(start.angle+(event.clientX-start.x)*degreesPerPixel))
        else setPan([start.pan[0]-(event.clientX-start.x)*start.width,start.pan[1]-(event.clientY-start.y)*start.height])
      }} onPointerUp={stopDrag} onPointerCancel={stopDrag} onLostPointerCapture={()=>{drag.current=undefined}}>
      <title>Drag the background to rotate, or an area to pan; the arrow keys rotate too.</title>
      {nodes && <defs><marker id={arrow} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto"><path d="M0 0L8 4L0 8z" fill="context-stroke" /></marker></defs>}
      {areas.map((area, index) => {
        const within = links.filter(edge => areaOf.get(edge.from) === index && areaOf.get(edge.to) === index)
        const inside = within.flatMap(edge => edge.error ? [] : [roundTrip(edge)!])
        const unreachable = within.length - inside.length
        const [x0, y0] = area.from, [x1, y1] = area.to
        const [lx, ly] = iso([(x0 + x1) / 2, y1], -thickness)
        return <g key={area.name} className={`iso-map-area ${area.hue}`}>
          {([[x0,y0],[x1,y0],[x1,y1],[x0,y1]] as Point[]).map((a,index,all)=>({a,b:all[(index+1)%4],index})).sort((a,b)=>depth(a.a)+depth(a.b)-depth(b.a)-depth(b.b)).map(({a,b,index})=><polygon key={index} className={index%2 ? 'iso-map-right' : 'iso-map-left'} points={points([iso(a),iso(b),iso(b,-thickness),iso(a,-thickness)])}/>)}
          <polygon className="iso-map-top" points={points(rectangle(area.from, area.to))} />
          {area.name && <text className="iso-map-area-name" x={lx - 16} y={ly + 24}>{shortName(area.name, 28)}</text>}
          {!nodes && within.length > 0 && <text className="iso-map-inside" x={lx - 16} y={ly + 40}>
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
          {placed.sort((a, b) => depth(a.at) - depth(b.at)).map(({at, machine}) => <Building key={at.join()} at={at} machine={machine} scale={scale} angle={angle} />)}
          <text className="iso-map-name" x={tx} y={ty}>{shortName(vertex.label, 18)}</text>
        </g>
      })}
      {/* Routes fly above the clusters, so that no building hides their round trip. */}
      <g className={current ? 'iso-map-routes iso-map-faded' : 'iso-map-routes'}>
        {routes.map(route => <path key={route.key} className={`iso-map-route iso-${speed(route.latency)}`} d={route.path} strokeWidth={1.5 + Math.sqrt(route.pairs) * 1.6} />)}
        {!current && routes.map((route,index) => <Pill key={route.key} at={badges[index]} latency={route.latency} />)}
      </g>
      {shownLinks.map(({edge,path,middle},index) => <g key={pair(edge.from,edge.to)}>
        <title>{`${vertexOf.get(edge.from)?.label} → ${vertexOf.get(edge.to)?.label}: ${edge.error || `${latencyText(edge.latencyMicroseconds ?? 0)}, ${whole(edge.throughputMbps ?? 0)} Mbit/s`}`}</title>
        <path className={`iso-map-link iso-${speed(roundTrip(edge))}`} d={path} markerEnd={nodes ? `url(#${arrow})` : undefined}/>
        {current && <><line className="iso-map-label-leader" x1={middle[0]} y1={middle[1]} x2={badges[index][0]} y2={badges[index][1]}/><Pill at={badges[index]} latency={roundTrip(edge)} throughput={nodes && !edge.error ? edge.throughputMbps : undefined} width={badgeWidth}/></>}
      </g>)}
    </svg>
    <figcaption>
      <span className="iso-map-caption">{current
        ? `${current.label}${current.area ? ` · ${current.area}` : ''}${nodes ? '' : ` · ${machines.length} ${machines.length === 1 ? 'node' : 'nodes'}`} · ${machines.reduce((total, machine) => total + machine.threads, 0)} vCPU${machines.every(machine => machine.memoryBytes) ? ` · ${Math.round(machines.reduce((total, machine) => total + machine.memoryBytes!, 0) / 2 ** 30)} GiB` : ''}`
        : nodes ? 'Hover a node to see its links' : 'Hover a cluster to see its links'}</span>
      <span className="iso-map-legend" aria-hidden="true"><i className="iso-fast" />Under 1 ms<i className="iso-medium" />1–10 ms<i className="iso-slow" />Over 10 ms<i className="iso-none" />No route<b>Height: vCPU · width: memory</b></span>
    </figcaption>
    {failures.length > 0 && <ul className="iso-map-failures" aria-label="Links without a route">
      {failures.slice(0, shownFailures).map(edge => <li key={pair(edge.from, edge.to)}><b>{shortName(vertexOf.get(edge.from)?.label ?? edge.from, 24)} → {shortName(vertexOf.get(edge.to)?.label ?? edge.to, 24)}</b>{failureReason(edge.error!)}</li>)}
      {failures.length > shownFailures && <li className="iso-map-more">{failures.length - shownFailures} more without a route{current ? '' : ': hover a cluster to see its own'}</li>}
    </ul>}
    {/* A table keeps the height of its rows whatever its own height: hide it in a box that does not. */}
    <div className="visually-hidden"><table><caption>{label}</caption><thead><tr><th scope="col">From</th><th scope="col">To</th><th scope="col">Round trip</th><th scope="col">Throughput</th></tr></thead>
      <tbody>{links.map(edge => <tr key={pair(edge.from, edge.to)}><td>{vertexOf.get(edge.from)?.label}</td><td>{vertexOf.get(edge.to)?.label}</td><td>{edge.error ? 'No route' : latencyText(edge.latencyMicroseconds ?? 0)}</td><td>{edge.error ? '—' : `${whole(edge.throughputMbps ?? 0)} Mbit/s`}</td></tr>)}</tbody>
    </table></div>
  </figure>
}
