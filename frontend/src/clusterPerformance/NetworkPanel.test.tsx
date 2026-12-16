import {fireEvent, render, screen, within} from '@testing-library/react'
import {expect, it} from 'vitest'
import {shortName} from './NetworkMap'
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

it('draws the ring of nodes of a single cluster', () => {
  const views = networkViews(single)
  expect(views.map(view => view.id)).toEqual(['nodes-all'])
  expect(views[0].edges.map(edge => `${edge.from}>${edge.to}`)).toEqual(['app-1>app-2', 'app-2>app-3', 'app-3>app-1'])
  render(<NetworkPanel result={single} />)
  expect(screen.getByRole('img', {name: 'Network between the nodes'})).toBeInTheDocument()
  expect(screen.queryByRole('tablist')).toBeNull()
  expect(within(screen.getByRole('img', {name: 'Network between the nodes'})).getAllByText('180 µs')).toHaveLength(3)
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
  expect(screen.getAllByText('NODE')).toHaveLength(2)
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
