import {act, fireEvent, render, screen, waitFor, within} from '@testing-library/react'
import {afterEach, expect, it, vi} from 'vitest'
import {request} from '../api'
import type {ManagedResource, Session} from '../types'
import {CapacityPanel} from './CapacityPanel'
import {ResourcePerformance} from './ClusterPerformance'
import type {Benchmark, Capacity} from './performance'

vi.mock('../api', () => ({request: vi.fn()}))
afterEach(() => { vi.resetAllMocks(); vi.useRealTimers() })

const cluster = {id: 'kc_1', kind: 'kubernetes-cluster', status: 'ready', name: 'lab', spec: {}} as unknown as ManagedResource
const admin: Session = {authenticated: true, csrfToken: 'csrf', user: {id: 'u', username: 'admin', role: 'admin'} as Session['user']}
const member: Session = {authenticated: true, user: {id: 'm', username: 'member', role: 'user'} as Session['user']}
const gib = 2 ** 30
const node = (name: string, requested: number) => ({name, role: 'application', ready: true, schedulable: true, allocatable: {cpu: 4000, memory: 8 * gib}, requested: {cpu: requested, memory: 2 * gib}, free: {cpu: 4000 - requested, memory: 6 * gib}, pods: 12, maxPods: 110})
const capacity: Capacity = {nodes: [node('app-1', 1000), node('app-2', 3000), {...node('control', 500), role: 'control-plane'}]}
const machine = {threads: 4, cpuSingleMBps: 1500, cpuMultiMBps: 6000, memoryCopyGBps: 10, diskWriteMBps: 500, diskRandomWriteIOPS: 5000}
const succeeded = (id: string, score: number): Benchmark => ({id, status: 'succeeded', percent: 100, startedAt: '2026-12-15T10:00:00Z', finishedAt: '2026-12-15T10:02:00Z', result: {score, threads: 8, reference: '50 points: the reference', nodes: [
  {name: 'app-1', machine, network: {peer: 'app-2', throughputMbps: 9400, latencyMicroseconds: 180}, scores: {overall: score, cpu: 62, memory: 48, disk: 55, network: 70}},
  {name: 'app-2', machine, network: {peer: 'app-1', throughputMbps: 9300, latencyMicroseconds: 190}, scores: {overall: score, cpu: 58, memory: 52, disk: 45, network: 70}},
]}})

function serve(benchmarks: Benchmark[][], capacityValue: Capacity = capacity) {
  let call = 0
  vi.mocked(request).mockImplementation(async (path: string, options?: RequestInit) => {
    if (path.includes('/benchmarks') && options?.method === 'POST') return {id: 'bench_new'}
    if (path.includes('/benchmarks')) return {benchmarks: benchmarks[Math.min(call++, benchmarks.length - 1)], reference: '50 points: the reference'}
    if (path.includes('/capacity')) return capacityValue
    if (path === '/catalog/applications') return {items: [{id: 'app_shop', name: 'Online shop'}]}
    throw new Error(`unexpected ${path}`)
  })
}

it('shows the score, the score of each resource, every node and the runs before', async () => {
  serve([[succeeded('b2', 64), succeeded('b1', 51)]])
  render(<ResourcePerformance resource={cluster} session={member} />)
  expect(await screen.findByRole('figure', {name: 'Cluster score 64 of 100, High'})).toBeInTheDocument()
  expect(screen.getByRole('meter', {name: 'Processor score'})).toHaveAttribute('aria-valuenow', '60')
  expect(screen.getByRole('meter', {name: 'Network score'})).toHaveAttribute('aria-valuenow', '70')
  expect(screen.getByRole('list', {name: 'Score history'}).children).toHaveLength(2)
  expect(within(screen.getByRole('table', {name: 'Nodes'})).getByRole('row', {name: /app-2/})).toHaveTextContent('9,300 Mbit/s')
  expect(screen.getByRole('figure', {name: /Cluster score 64/})).toHaveAttribute('title', '50 points: the reference')
  expect(screen.queryByRole('button', {name: /Run/})).toBeNull()
})

it('lets an administrator start a benchmark and follows its progress until it finishes', async () => {
  vi.useFakeTimers({shouldAdvanceTime: true})
  const running = (percent: number, stage: string): Benchmark => ({id: 'bench_new', status: 'running', percent, stage, startedAt: new Date().toISOString(), requestedBy: 'admin'})
  serve([[], [running(5, 'Preparing the benchmark')], [running(40, 'Measuring processor, memory and disk')], [succeeded('bench_new', 57)]])
  render(<ResourcePerformance resource={cluster} session={admin} />)
  expect(await screen.findByText('No benchmark yet')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', {name: 'Run benchmark'}))
  expect(await screen.findByRole('progressbar', {name: 'Benchmark progress'})).toHaveAttribute('aria-valuenow', '5')
  expect(request).toHaveBeenCalledWith('/kubernetes-clusters/kc_1/benchmarks', {method: 'POST', body: '{}'}, 'csrf')
  expect(screen.getByRole('button', {name: 'Run benchmark'})).toBeDisabled()
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
  expect(screen.getByRole('status', {name: ''})).toHaveTextContent('Measuring processor, memory and disk')
  await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
  expect(screen.queryByRole('progressbar')).toBeNull()
  expect(screen.getByRole('figure', {name: /Cluster score 57/})).toBeInTheDocument()
})

it('says why the last benchmark failed and keeps the result before', async () => {
  serve([[{id: 'b3', status: 'failed', percent: 30, error: 'benchmark pod machine-0 cannot start: ImagePullBackOff', startedAt: '2026-12-15T11:00:00Z'}, succeeded('b2', 64)]])
  render(<ResourcePerformance resource={cluster} session={admin} />)
  expect(await screen.findByText(/ImagePullBackOff/)).toBeInTheDocument()
  expect(screen.getByRole('figure', {name: /Cluster score 64/})).toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Run again'})).toBeEnabled()
})

it('shows only the benchmark on the cluster page', async () => {
  serve([[]])
  render(<ResourcePerformance resource={cluster} session={member} />)
  expect(await screen.findByText('No benchmark yet')).toBeInTheDocument()
  expect(screen.queryByRole('heading', {name: 'Capacity'})).toBeNull()
  expect(request).not.toHaveBeenCalledWith(expect.stringContaining('/capacity'), expect.anything(), undefined, expect.anything())
})

it('shows what the application nodes have left and whether an application fits', async () => {
  serve([[]])
  render(<CapacityPanel clusterId="kc_1" />)
  const nodes = await screen.findByRole('list', {name: 'Application nodes'})
  expect(within(nodes).getAllByRole('listitem')).toHaveLength(2)
  expect(screen.getByText('CPU free').parentElement).toHaveTextContent('4of 8 cores')
  vi.mocked(request).mockImplementation(async (path: string) => {
    if (path.includes('/capacity?application=app_shop')) return {...capacity, application: {id: 'app_shop', name: 'Online shop', workloads: [], placement: {pods: 6, requested: {cpu: 1500, memory: gib}, fits: true, copies: 2, after: {'app-1': {cpu: 1500, memory: 5 * gib}, 'app-2': {cpu: 1000, memory: 6 * gib}}}}}
    if (path === '/catalog/applications') return {items: [{id: 'app_shop', name: 'Online shop'}]}
    return {benchmarks: []}
  })
  await waitFor(() => expect(screen.getByRole('option', {name: 'Online shop'})).toBeInTheDocument())
  fireEvent.change(screen.getByRole('combobox', {name: 'Application'}), {target: {value: 'app_shop'}})
  expect(await screen.findByText('Fits 2×')).toBeInTheDocument()
  expect(screen.getByRole('status', {name: ''})).toHaveTextContent('6 pods · 1.5 cores · 1 GiB')
  expect(screen.getByText('CPU free').parentElement).toHaveTextContent('2.5of 8 cores')
})

it('names the workloads of an application that does not fit', async () => {
  serve([[]], {...capacity, application: {id: 'big', name: 'Big data', workloads: [], placement: {pods: 3, requested: {cpu: 9000, memory: gib}, fits: false, copies: 0, after: {}, unplaced: [{kind: 'StatefulSet', name: 'spark', replicas: 1, pod: {cpu: 5000, memory: 0}}]}}})
  render(<CapacityPanel clusterId="kc_1" />)
  expect(await screen.findByRole('alert')).toHaveTextContent('Does not fit1 of 3 pods without room: StatefulSet spark')
  expect(screen.getByText('CPU free').parentElement).toHaveTextContent('4of 8 cores')
})

it('shows nothing for a cluster that is not ready', () => {
  const {container} = render(<ResourcePerformance resource={{...cluster, status: 'provisioning'} as ManagedResource} session={admin} />)
  expect(container).toBeEmptyDOMElement()
  expect(request).not.toHaveBeenCalled()
})

it('benchmarks a standalone VM through its own endpoint and omits the unmeasured network', async () => {
 const vm={...cluster,id:'vm_1',kind:'vm',name:'vm-01'} as ManagedResource
 const result=succeeded('vm_bench',50)
 result.result!.nodes=[{name:'vm-01',machine,scores:{overall:50,cpu:50,memory:50,disk:50}}]
 result.result!.threads=4
 serve([[],[result]])
 render(<ResourcePerformance resource={vm} session={admin}/>)
 expect(await screen.findByText('No benchmark yet')).toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'Run benchmark'}))
 expect(await screen.findByRole('figure',{name:'VM score 50 of 100, Standard'})).toBeInTheDocument()
 expect(request).toHaveBeenCalledWith('/infrastructure-services/vm_1/benchmarks',{method:'POST',body:'{}'},'csrf')
 expect(screen.getByRole('columnheader',{name:'VM'})).toBeInTheDocument()
 expect(screen.queryByRole('meter',{name:'Network score'})).not.toBeInTheDocument()
 expect(screen.queryByRole('columnheader',{name:'Network'})).not.toBeInTheDocument()
 expect(request).not.toHaveBeenCalledWith(expect.stringContaining('/kubernetes-clusters'),expect.anything(),expect.anything(),expect.anything())
})
