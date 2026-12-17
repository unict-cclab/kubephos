import {fireEvent, render, screen, within} from '@testing-library/react'
import {expect, it} from 'vitest'
import {placeMapLabels} from './IsoClusterMap'
import {shortName} from './networkMap'
import {NetworkPanel, networkViews} from './NetworkPanel'
import {latencyText, type BenchmarkNode, type BenchmarkResult} from './performance'

const machine = {threads: 4, cpuSingleMBps: 1500, cpuMultiMBps: 6000, memoryCopyGBps: 10, diskWriteMBps: 500, diskRandomWriteIOPS: 5000}
const node = (name: string, peer: string, score: number, latency = 180): BenchmarkNode => ({name, machine, network: {peer, throughputMbps: 9400, latencyMicroseconds: latency}, scores: {overall: score, cpu: score, memory: score, disk: score, network: score}})
const single: BenchmarkResult = {score: 55, threads: 12, reference: 'ref', nodes: [node('app-1', 'app-2', 50), node('app-2', 'app-3', 55), node('app-3', 'app-1', 60)]}
const multi: BenchmarkResult = {score: 52, threads: 16, reference: 'ref', members: ['rome', 'milan'],
  nodes: [node('c1/a', 'b', 50), node('c1/b', 'a', 54), node('c2/x', 'y', 48), node('c2/y', 'x', 56)],
  links: [{from: 'rome', to: 'milan', throughputMbps: 870, latencyMicroseconds: 2450}]}

it('formats latency in microseconds and milliseconds', () => {
  expect([latencyText(180), latencyText(2450), latencyText(31_200)]).toEqual(['180 µs', '2.45 ms', '31.2 ms'])
})

it('draws single cluster nodes with the shared isometric view', () => {
  const views = networkViews(single)
  expect(views.map(view => view.id)).toEqual(['nodes-all'])
  expect(views[0].edges.map(edge => `${edge.from}>${edge.to}`)).toEqual(['app-1>app-2', 'app-2>app-3', 'app-3>app-1'])
  render(<NetworkPanel result={single} />)
  expect(screen.getByRole('img', {name: 'Network between the nodes'})).toBeInTheDocument()
  expect(screen.queryByRole('tablist')).toBeNull()
  const map=screen.getByRole('img', {name: 'Network between the nodes'})
  expect(map.querySelectorAll('.iso-map-link')).toHaveLength(3)
  fireEvent.focus(within(map).getByRole('button',{name:'app-1, score 50'}))
  expect(within(map).getAllByText('180 µs')).toHaveLength(2)
})

it('shows the clusters first, then the nodes of each cluster', () => {
  const views = networkViews(multi)
  expect(views.map(view => view.title)).toEqual(['Clusters', 'rome nodes', 'milan nodes'])
  expect(views.map(view => view.kind)).toEqual(['clusters', 'nodes', 'nodes'])
  expect(views[0].vertices.map(vertex => vertex.detail)).toEqual(['2 nodes · score 52', '2 nodes · score 52'])
  expect(views[2].edges.map(edge => `${edge.from}>${edge.to}`)).toEqual(['c2/x>c2/y', 'c2/y>c2/x'])
  render(<NetworkPanel result={multi} />)
  expect(screen.getByRole('img', {name: 'Network between the clusters'})).toBeInTheDocument()
  const table = screen.getByRole('table', {name: 'Network between the clusters'})
  expect(within(table).getByRole('row', {name: /rome milan/})).toHaveTextContent('2.45 ms870 Mbit/s')
  expect(within(screen.getByRole('img', {name: 'Network between the clusters'})).getAllByRole('button')).toHaveLength(2)
  fireEvent.keyDown(screen.getByRole('tab', {name: 'Clusters'}), {key: 'ArrowRight'})
  expect(screen.getByRole('tab', {name: 'rome nodes'})).toHaveAttribute('aria-selected', 'true')
  expect(screen.getByRole('img', {name: 'Network between the nodes of rome'}).querySelectorAll('.iso-map-building')).toHaveLength(2)
  expect(screen.getByRole('img', {name: 'Network between the nodes of rome'})).toBeInTheDocument()
})

it('shortens a long name in its middle and keeps it whole on hover', () => {
  expect([shortName('rome', 12), shortName('production-milan-east-1', 15)]).toEqual(['rome', 'product…-east-1'])
  const long = 'production-milan-east-1'
  render(<NetworkPanel result={{...multi, members: ['rome', long], areas: ['pve-1', 'pve-2'], links: [{from: 'rome', to: long, throughputMbps: 870, latencyMicroseconds: 2450}]}} />)
  expect(screen.getByText(shortName(long, 18))).toBeInTheDocument()
  expect(within(screen.getByRole('img', {name: 'Network between the clusters'})).getByRole('button', {name: new RegExp(`^${long}`)}).querySelector('title')).toHaveTextContent(`${long} · pve-2`)
  expect(screen.getByRole('tab', {name: `${long} nodes`})).toHaveAttribute('title', `${long} nodes`)
})

it('marks a link between clusters that could not be measured', () => {
  render(<NetworkPanel result={{...multi, links: [{from: 'rome', to: 'milan', error: 'The clusters could not reach each other.'}]}} />)
  // Older benchmarks name no areas: both clusters share one, which tells its links without a route.
  expect(screen.getByRole('img', {name: 'Network between the clusters'}).querySelector('.iso-map-inside')).toHaveTextContent('inside · 1 no route')
  expect(within(screen.getByRole('table', {name: 'Network between the clusters'})).getByRole('row', {name: /rome milan/})).toHaveTextContent('No route')
})

it('lists under the map why links have no route', () => {
  const {rerender} = render(<NetworkPanel result={{...multi, links: [{from: 'rome', to: 'milan', error: 'The clusters could not reach each other: could not reach 10.9.0.9:5201: i/o timeout'}]}} />)
  const failures = () => screen.getByRole('list', {name: 'Links without a route'})
  expect(failures()).toHaveTextContent('rome → milan')
  expect(failures()).toHaveTextContent('could not reach 10.9.0.9:5201: i/o timeout')
  rerender(<NetworkPanel result={{...multi, links: [{from: 'rome', to: 'milan', error: 'The clusters could not reach each other.'}]}} />)
  expect(failures()).toHaveTextContent('No reason recorded')
})

it('shows nothing without a network measure', () => {
  const {container} = render(<NetworkPanel result={{...single, nodes: [{...single.nodes[0], network: undefined}]}} />)
  expect(container).toBeEmptyDOMElement()
})

it('shows the areas and their routes, then the links of the cluster in focus', () => {
  const names = ['c-1', 'c-2', 'c-3', 'c-4', 'c-5']
  const links = names.flatMap((from, index) => names.slice(index + 1).map((to, step) => step === 0 && index === 0
    ? {from, to, error: 'The clusters could not reach each other.'}
    : {from, to, throughputMbps: 800 + index, latencyMicroseconds: 1000 * (index + step + 1)}))
  const nodes = names.map((_, index) => ({...node(`c${index + 1}/n`, 'n', 50), memoryBytes: 16 * 2 ** 30}))
  render(<NetworkPanel result={{...multi, members: names, areas: ['pve-1', 'pve-1', 'pve-1', 'cloud', 'cloud'], nodes, links}} />)
  const map = screen.getByRole('img', {name: 'Network between the clusters'})
  // Without a cluster in focus, the one route between the two areas carries the median of its six pairs.
  expect(map.querySelectorAll('.iso-map-route')).toHaveLength(1)
  expect(map.querySelector('.iso-map-route')).toHaveClass('iso-medium')
  expect(within(map).getByText('4 ms')).toBeInTheDocument()
  // A cluster has a building for each node.
  expect(within(map).getByRole('button', {name: /^c-3/}).querySelectorAll('.iso-map-building')).toHaveLength(1)
  fireEvent.focus(within(map).getByRole('button', {name: /^c-1/}))
  expect(within(map).getByRole('button', {name: /^c-1/})).toHaveAttribute('aria-pressed', 'true')
  expect(map.querySelector('.iso-map-routes')).toHaveClass('iso-map-faded')
  expect(map.querySelectorAll('.iso-map-link')).toHaveLength(4)
  expect(within(map).getByText('× No route')).toBeInTheDocument()
  expect(screen.getByText('c-1 · pve-1 · 1 node · 4 vCPU · 16 GiB')).toBeInTheDocument()
  fireEvent.blur(within(map).getByRole('button', {name: /^c-1/}))
  expect(map.querySelectorAll('.iso-map-link')).toHaveLength(0)
  expect(screen.getByRole('table', {name: 'Network between the clusters'}).querySelectorAll('tbody tr')).toHaveLength(10)
})

it('puts the clusters of one connection in one area', () => {
  render(<NetworkPanel result={{...multi, members: ['rome', 'milan', 'turin'], areas: ['pve-central', 'pve-central', 'pve-north'],
    nodes: [...multi.nodes, node('c3/t', 't', 50)], links: [{from: 'rome', to: 'milan', throughputMbps: 900, latencyMicroseconds: 300}, {from: 'rome', to: 'turin', throughputMbps: 700, latencyMicroseconds: 9000}, {from: 'milan', to: 'turin', throughputMbps: 700, latencyMicroseconds: 9100}]}} />)
  const map = screen.getByRole('img', {name: 'Network between the clusters'})
  expect([...map.querySelectorAll('.iso-map-area-name')].map(text => text.textContent)).toEqual(['pve-central', 'pve-north'])
  expect([...map.querySelectorAll('.iso-map-area')].map(area => area.classList.contains('iso-hue-0') ? 0 : 1)).toEqual([0, 1])
  expect(map.querySelector('.iso-map-inside')).toHaveTextContent('inside 300 µs')
})

it('keeps reciprocal node measurements distinct and exposes node resources on focus', () => {
 const result = {...single, nodes: [{...node('a', 'b', 50, 180), memoryBytes: 16*2**30}, node('b','a',60,250)]}
 render(<NetworkPanel result={result} />)
 const map=screen.getByRole('img',{name:'Network between the nodes'})
 expect(map.querySelectorAll('.iso-map-building')).toHaveLength(2)
 const paths=[...map.querySelectorAll('.iso-map-link')]
 expect(paths).toHaveLength(2)
 expect(paths[0].getAttribute('d')).not.toBe(paths[1].getAttribute('d'))
 expect(paths.every(path=>path.hasAttribute('marker-end'))).toBe(true)
 const frame=map.getAttribute('viewBox')
 fireEvent.focus(within(map).getByRole('button',{name:'a, score 50'}))
 expect(map.getAttribute('viewBox')).toBe(frame)
 expect(within(map).getByText('180 µs')).toBeInTheDocument()
 expect(within(map).getByText('250 µs')).toBeInTheDocument()
 fireEvent.focus(within(map).getByRole('button',{name:'a, score 50'}))
 expect(screen.getByText('a · 4 vCPU · 16 GiB')).toBeInTheDocument()
 expect(screen.getByRole('table',{name:'Network between the nodes'}).querySelectorAll('tbody tr')).toHaveLength(2)
})

it('rotates and zooms both maps and restores the initial view',()=>{
 for(const result of [single,multi]) {
  const {unmount}=render(<NetworkPanel result={result}/>)
  const map=screen.getByRole('img')
  const initial=map.getAttribute('viewBox')
  const building=map.querySelector('.iso-map-building polygon')!.getAttribute('points')
  fireEvent.keyDown(map,{key:'ArrowRight'})
  expect(map.querySelector('.iso-map-building polygon')!.getAttribute('points')).not.toBe(building)
  fireEvent.keyDown(map,{key:'ArrowLeft'})
  expect(map.querySelector('.iso-map-building polygon')!.getAttribute('points')).toBe(building)
  fireEvent.keyDown(map,{key:'ArrowRight'})
  fireEvent.click(screen.getByRole('button',{name:'Zoom in'}))
  expect(map.getAttribute('viewBox')).not.toBe(initial)
  fireEvent.click(screen.getByRole('button',{name:'Reset view'}))
  expect(map.getAttribute('viewBox')).toBe(initial)
  expect(map.querySelector('.iso-map-building polygon')!.getAttribute('points')).toBe(building)
  unmount()
 }
})

it('places metric labels clear of nodes and each other even for coincident anchors',()=>{
 const obstacles=[{x:-60,y:-40,width:120,height:80}]
 const positions=placeMapLabels([[0,0],[0,0],[10,10]],86,36,obstacles)
 const boxes=positions.map(([x,y])=>({x:x-43,y:y-11,width:86,height:36}))
 const intersects=(a:typeof boxes[number],b:typeof boxes[number])=>a.x<b.x+b.width&&a.x+a.width>b.x&&a.y<b.y+b.height&&a.y+a.height>b.y
 for(const [index,box] of boxes.entries()) {
  expect(obstacles.some(other=>intersects(box,other))).toBe(false)
  expect(boxes.slice(0,index).some(other=>intersects(box,other))).toBe(false)
 }
})
it('rotates by dragging the background, without panning',()=>{
 render(<NetworkPanel result={single}/>)
 const map=screen.getByRole('img')
 map.getBoundingClientRect=()=>({x:0,y:0,left:0,top:0,right:800,bottom:540,width:800,height:540,toJSON:()=>({})})
 const initial=map.getAttribute('viewBox')
 const building=map.querySelector('.iso-map-building polygon')!.getAttribute('points')
 const pointer=(type:string,x:number)=>fireEvent(map,Object.assign(new MouseEvent(type,{bubbles:true,button:0,clientX:x,clientY:100}),{pointerId:1}))
 pointer('pointerdown',100)
 pointer('pointermove',175)
 pointer('pointerup',175)
 const dragged=[map.getAttribute('viewBox'),map.querySelector('.iso-map-building polygon')!.getAttribute('points')]
 expect(dragged[1]).not.toBe(building)
 // 75 pixels turn the floor 30°, as two arrow keys do, and the view stays centered.
 fireEvent.click(screen.getByRole('button',{name:'Reset view'}))
 expect(map.getAttribute('viewBox')).toBe(initial)
 fireEvent.keyDown(map,{key:'ArrowRight'})
 fireEvent.keyDown(map,{key:'ArrowRight'})
 expect([map.getAttribute('viewBox'),map.querySelector('.iso-map-building polygon')!.getAttribute('points')]).toEqual(dragged)
})

it('pans by dragging an area and stops moving when the pointer is released',()=>{
 render(<NetworkPanel result={single}/>)
 const map=screen.getByRole('img')
 map.getBoundingClientRect=()=>({x:0,y:0,left:0,top:0,right:800,bottom:540,width:800,height:540,toJSON:()=>({})})
 const initial=map.getAttribute('viewBox')
 const building=map.querySelector('.iso-map-building polygon')!.getAttribute('points')
 const area=map.querySelector('.iso-map-area polygon')!
 const pointer=(type:string,x:number,y:number)=>fireEvent(type==='pointerdown' ? area : map,Object.assign(new MouseEvent(type,{bubbles:true,button:0,clientX:x,clientY:y}),{pointerId:1}))
 pointer('pointerdown',100,100)
 pointer('pointermove',140,130)
 expect(map.getAttribute('viewBox')).not.toBe(initial)
 expect(map.querySelector('.iso-map-building polygon')!.getAttribute('points')).toBe(building)
 pointer('pointerup',140,130)
 const moved=map.getAttribute('viewBox')
 pointer('pointermove',200,200)
 expect(map.getAttribute('viewBox')).toBe(moved)
 fireEvent.click(screen.getByRole('button',{name:'Reset view'}))
 expect(map.getAttribute('viewBox')).toBe(initial)
})
