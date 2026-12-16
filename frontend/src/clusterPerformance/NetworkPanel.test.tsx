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
  expect(views.map(view => view.kind)).toEqual(['cluster', 'node', 'node'])
  expect(views[0].vertices.map(vertex => vertex.detail)).toEqual(['2 nodes · score 52', '2 nodes · score 52'])
  expect(views[2].edges.map(edge => `${edge.from}>${edge.to}`)).toEqual(['c2/x>c2/y', 'c2/y>c2/x'])
  render(<NetworkPanel result={multi} />)
  expect(screen.getByRole('img', {name: 'Network between the clusters'})).toBeInTheDocument()
  const table = screen.getByRole('table', {name: 'Network between the clusters'})
  expect(within(table).getByRole('row', {name: /rome milan/})).toHaveTextContent('2.45 ms870 Mbit/s')
  expect(screen.getAllByText('CLUSTER')).toHaveLength(2)
  fireEvent.keyDown(screen.getByRole('tab', {name: 'Clusters'}), {key: 'ArrowRight'})
  expect(screen.getByRole('tab', {name: 'rome nodes'})).toHaveAttribute('aria-selected', 'true')
  expect(screen.getAllByText('NODE')).toHaveLength(2)
  expect(screen.queryByText('CLUSTER')).toBeNull()
  expect(screen.getByRole('img', {name: 'Network between the nodes of rome'})).toBeInTheDocument()
})

it('shortens a long name in its middle and keeps it whole on hover', () => {
  expect([shortName('rome', 12), shortName('production-milan-east-1', 15)]).toEqual(['rome', 'product…-east-1'])
  const long = 'production-milan-east-1'
  render(<NetworkPanel result={{...multi, members: ['rome', long], links: [{from: 'rome', to: long, throughputMbps: 870, latencyMicroseconds: 2450}]}} />)
  expect(screen.getByText('product…-east-1')).toBeInTheDocument()
  expect(screen.getByRole('img', {name: 'Network between the clusters'}).querySelector('.network-map-cluster:last-of-type title')).toHaveTextContent(long)
  expect(screen.getByRole('tab', {name: `${long} nodes`})).toHaveAttribute('title', `${long} nodes`)
})

it('marks a link between clusters that could not be measured', () => {
  render(<NetworkPanel result={{...multi, links: [{from: 'rome', to: 'milan', error: 'The clusters could not reach each other.'}]}} />)
  expect(screen.getByText('× Unreachable')).toBeInTheDocument()
  expect(within(screen.getByRole('table', {name: 'Network between the clusters'})).getByRole('row', {name: /rome milan/})).toHaveTextContent('Unreachable')
})

it('shows nothing without a network measure', () => {
  const {container} = render(<NetworkPanel result={{...single, nodes: [{...single.nodes[0], network: undefined}]}} />)
  expect(container).toBeEmptyDOMElement()
})
