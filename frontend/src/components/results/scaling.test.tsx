import {cleanup, fireEvent, render, screen, within} from '@testing-library/react'
import {afterEach, describe, expect, it, vi} from 'vitest'
import {request} from '../../api'
import {aggregateMetric, counterRunTotal, metricRunValue, type LoadedDataset} from '../../resultsData'
import type {Artifact, Experiment, MetricSeries, Session, TimeSeriesDataset} from '../../types'
import {ResultsView} from '../ResultsView'
import {during, fitInterval, readInterval, withInterval} from './interval'
import {kpiCards, primaryPanels} from './overview'
import {podSizes} from './podSizes'
import {resourceCards, resourceSummary} from './resources'
import {logTicks, TimeChart} from './TimeChart'

vi.mock('./kubestudio/resultsLayout', async () => (await import('../../test/everySection')).everySection())
vi.mock('../../api', () => ({request: vi.fn(async () => ({items: []}))}))
afterEach(() => {cleanup(); vi.mocked(request).mockReset(); window.location.hash = ''})

const start = Date.parse('2026-12-01T10:00:00Z')
const at = (index: number) => new Date(start + index * 15000).toISOString()
// `from`: the sampling window a pod appears in.
const series = (metric: string, unit: string, values: number[], labels: Record<string, string> = {}, from = 0, aggregation: 'sum' | 'mean' = 'sum'): MetricSeries => ({metric, unit, aggregation, labels, points: values.map((value, index) => ({timestamp: at(from + index), value}))})
const pod = (name: string) => ({pod: name, workload: 'api', workload_kind: 'Deployment'})
const GiB = 1024 ** 3

function dataset(id: string, list: MetricSeries[]): LoadedDataset {
  const artifact: Artifact = {id, operationId: `op-${id}`, workspaceId: 'ws', name: id, type: 'TimeSeriesDataset', version: 'v1alpha1', mediaType: 'application/json', digest: `sha:${id}`, sizeBytes: 1, sensitive: false, verifiedAt: at(0)}
  return {artifact, label: id, dataset: {apiVersion: 'artifacts.kubephos.dev/v1alpha1', kind: 'TimeSeriesDataset', metadata: {name: id, version: 'v1alpha1'}, spec: {applicationRef: 'app', clusterServer: 'https://cluster', namespace: 'ns', start: at(0), end: at(4), stepSeconds: 15, sloMilliseconds: 350, source: {kind: 'prometheus', version: '1', profile: 'p'}, summary: {metrics: 1, series: 1, samples: 1}, series: list}} as TimeSeriesDataset}
}

// `api` grows from one to three pods while its size shrinks; the last pod still has the
// size of the deployment. `web` never changes. The proxy is larger than both.
const scaled = (id = 'run') => dataset(id, [
  series('load.achieved_rps', 'requests_per_second', [10, 10, 10, 30, 30]),
  series('load.p95_response_time', 'milliseconds', [100, 100, 400, 500, 100], {}, 0, 'mean'),
  series('load.slow_percentage', 'percent', [0, 0, 10, 40, 0], {}, 0, 'mean'),
  series('deployment.ready_replicas', 'replicas', [1, 1, 2, 3, 3], {deployment: 'api', workload: 'api'}),
  series('deployment.ready_replicas', 'replicas', [1, 1, 1, 1, 1], {deployment: 'web', workload: 'web'}),
  series('cpu.cores', 'cores', [.05, .05, .1, .1, .1], pod('api-a')),
  series('cpu.request_cores', 'cores', [.1, .08, .06], pod('api-a')),
  series('cpu.request_cores', 'cores', [.07, .05, .04, .04], pod('api-b'), 1),
  series('cpu.request_cores', 'cores', [.1, .1], pod('api-c'), 3),
  series('cpu.limit_cores', 'cores', [.3, .24, .18], pod('api-a')),
  series('cpu.limit_cores', 'cores', [.21, .15, .12, .12], pod('api-b'), 1),
  series('cpu.request_cores', 'cores', [.2, .2, .2, .2, .2], {pod: 'web-a', workload: 'web'}),
  series('cpu.request_cores', 'cores', [1, 1, 1, 1, 1], {pod: 'waypoint-a', workload: 'waypoint'}),
  series('cpu.request_cores', 'cores', [4, 4, 4, 4, 4], {pod: 'kubephos-load-x', workload: 'kubephos-load-x'}),
  series('memory.request_bytes', 'bytes', [GiB, GiB, GiB, GiB, GiB], pod('api-a')),
  series('pod.restarts', 'count', [5, 5, 6, 6, 8], pod('api-a'))
])

describe('pods and their size', () => {
  it('follows the oldest running pod without a gap when it goes away', () => {
    const [api, web, ...others] = podSizes(scaled())
    expect(others).toEqual([])
    expect(api.service).toBe('api')
    expect(api.pods.map(point => point.v)).toEqual([1, 1, 2, 3, 3])
    // api-a until it stops, then api-b, never the newer api-c.
    expect(api.request.map(point => point.v)).toEqual([.1, .08, .06, .04, .04])
    expect(api.request.map(point => point.t)).toEqual([0, 15000, 30000, 45000, 60000])
    expect(api.limit.map(point => point.v)).toEqual([.3, .24, .18, .12, .12])
    expect(web.request.every(point => point.v === .2)).toBe(true)
    expect(web.limit).toEqual([])
  })

  it('prefers the longest-lived of the pods already there at the start', () => {
    const [api] = podSizes(dataset('run', [series('cpu.request_cores', 'cores', [.1, .1], pod('api-a')), series('cpu.request_cores', 'cores', [.1, .05, .05], pod('api-b'))]))
    expect(api.request.map(point => point.v)).toEqual([.1, .05, .05])
  })
})

describe('interval', () => {
  it('lives in the address of the page and leaves it when cleared', () => {
    expect(withInterval('#results/instance/exp_1', {from: 60000, to: 90000})).toBe('#results/instance/exp_1?from=60&to=90')
    expect(readInterval('#results/instance/exp_1?from=60&to=90')).toEqual({from: 60000, to: 90000})
    expect(withInterval('#results/instance/exp_1?from=60&to=90')).toBe('#results/instance/exp_1')
    for (const hash of ['#results', '#r?from=60', '#r?from=90&to=60', '#r?from=x&to=60', '#r?from=-5&to=60', '#r?from=0&to=Infinity']) expect(readInterval(hash)).toBeUndefined()
  })

  it('stops at the end of the run and ignores a part no run reached', () => {
    expect(fitInterval({from: 30000, to: 900000}, [scaled()])).toEqual({from: 30000, to: 60000})
    expect(fitInterval({from: 60000, to: 90000}, [scaled()])).toBeUndefined()
  })

  it('measures only its part of the run and keeps the clock of the whole run', () => {
    const run = scaled()
    run.dataset.spec.locustSummary = {requests: 1000, failures: 500} as never
    const part = during(run, {from: 30000, to: 45000})
    expect(aggregateMetric([part], 'load.achieved_rps')[0].points.map(point => [Date.parse(point.timestamp), point.value])).toEqual([[30000, 10], [45000, 30]])
    // Weighted by the requests of the interval: (10 % of 10 + 40 % of 30) / 40.
    expect(metricRunValue(part, 'load.slow_percentage')).toBeCloseTo(32.5)
    // Totals of the whole run never stand for a part of it.
    expect(metricRunValue(part, 'load.failure_percentage')).toBeUndefined()
    // Restarts before the interval do not count.
    expect(counterRunTotal(part.dataset, 'pod.restarts')).toBe(0)
    expect(counterRunTotal(during(run, {from: 30000, to: 60000}).dataset, 'pod.restarts')).toBe(2)
    expect(run.dataset.spec.locustSummary).toBeDefined()
  })
})

describe('reserved resources and slow requests', () => {
  const groups = [{id: 'v', label: 'run', color: 'var(--chart-1)'}]

  it('shows what is reserved and how much of it is used, without the load generator', () => {
    const cards = resourceCards(groups, [resourceSummary('v', [scaled()], true)])
    // api 0.1, 0.15, 0.11, 0.14, 0.14; web 0.2; waypoint 1.
    expect(cards.find(card => card.id === 'cpu-reserved')!.entries[0]).toMatchObject({value: '1.33', unit: 'cores', detail: '6.0 % used'})
    expect(cards.find(card => card.id === 'memory-reserved')!.entries[0]).toMatchObject({value: '1', unit: 'GiB', detail: undefined})
  })

  it('hides them for a dataset that did not record them', () => {
    const old = dataset('old', [series('cpu.cores', 'cores', [.1, .1], pod('api-a'))])
    expect(resourceCards(groups, [resourceSummary('v', [old], true)]).map(card => card.id)).toEqual(['scaling', 'cpu', 'memory', 'restarts'])
    expect(primaryPanels({groups, plot: metric => aggregateMetric([old], metric)}).map(panel => panel.title)).toEqual(['CPU used (cores)'])
  })

  it('names the worst moment of the slow requests', () => {
    const run = scaled()
    const plot = (metric: string) => aggregateMetric([run], metric)
    const runLevel = [{metric: 'load.slow_percentage', unit: 'percent', groups: [{id: 'v', label: 'run', values: [metricRunValue(run, 'load.slow_percentage')!], artifactIds: ['run']}]}]
    const [slow] = kpiCards({runLevel, comparisons: [], slo: 350, plot})
    expect(slow.entries[0]).toMatchObject({tone: 'warning'})
    expect(slow.detail(slow.entries[0])).toBe('over 350 ms, worst 40 % at 0:45')
    expect(primaryPanels({groups, plot, slo: 350}).map(panel => panel.id)).toEqual(['rate', 'pods', 'resources', 'latency', 'slow'])
  })
})

describe('selecting an interval on a chart', () => {
  const panels = [{id: 'a', title: 'Pods', unit: 'replicas', series: [{id: 's', label: 'pods', color: 'red', points: [0, 1, 2, 3, 4].map(index => ({t: index * 15000, v: index}))}]}]

  it('takes its start and end from Enter, and Escape drops it', () => {
    const select = vi.fn()
    render(<TimeChart panels={panels} ariaLabel="Pods" onSelect={select} />)
    const chart = screen.getByRole('img', {name: 'Pods'})
    const press = (...keys: string[]) => keys.forEach(key => fireEvent.keyDown(chart, {key}))
    press('Home', 'Enter', 'ArrowRight', 'Escape', 'Enter', 'Enter')
    expect(select).not.toHaveBeenCalled()
    press('Enter', 'ArrowRight', 'ArrowRight')
    expect(screen.getByText(/^Interval from 0:15, press Enter to end it/)).toBeInTheDocument()
    press('Enter')
    expect(select).toHaveBeenCalledExactlyOnceWith({from: 15000, to: 45000})
  })

  it('takes it from dragging, in either direction, and not from a click', () => {
    const select = vi.fn()
    const {container} = render(<TimeChart panels={panels} ariaLabel="Pods" onSelect={select} />)
    const svg = container.querySelector('svg')!
    vi.spyOn(svg, 'getBoundingClientRect').mockReturnValue({left: 0, width: 720} as DOMRect)
    // Synthetic pointer events do not register an active pointer in jsdom.
    const capture = vi.fn()
    Object.defineProperty(svg, 'setPointerCapture', {configurable: true, value: capture})
    fireEvent.pointerDown(svg, {button: 0, clientX: 300})
    fireEvent.pointerUp(svg)
    expect(select).not.toHaveBeenCalled()
    fireEvent.pointerDown(svg, {button: 0, clientX: 5000 / 720 * 100})
    fireEvent.pointerDown(svg, {button: 0, clientX: 670})
    fireEvent.pointerMove(svg, {clientX: 50})
    fireEvent.pointerUp(svg)
    expect(select).toHaveBeenCalledExactlyOnceWith({from: 0, to: 60000})
    select.mockClear()
    fireEvent.pointerDown(svg, {button: 0, clientX: 50})
    fireEvent.pointerMove(svg, {clientX: 670})
    fireEvent.pointerUp(svg)
    expect(select).toHaveBeenCalledExactlyOnceWith({from: 0, to: 60000})
    expect(capture).toHaveBeenCalledTimes(3)
  })

  it('reads CPU and memory on two scales of one panel', () => {
    const gib = 1024 ** 3
    const {container} = render(<TimeChart ariaLabel="Resources" panels={[{id: 'r', title: 'CPU (cores) and memory used', unit: 'cores', right: 'bytes', series: [
      {id: 'cpu', label: 'CPU', color: 'red', points: [{t: 0, v: 2}, {t: 60000, v: 4}]},
      {id: 'memory', label: 'memory', color: 'blue', right: true, points: [{t: 0, v: gib}, {t: 60000, v: 3 * gib}]}
    ]}]} />)
    expect([...container.querySelectorAll('.chart-tick')].map(tick => tick.textContent)).toEqual(expect.arrayContaining(['2', '4', '6', '2 GiB', '4 GiB']))
    fireEvent.keyDown(container.querySelector('.time-chart-plot')!, {key: 'End'})
    expect(container.querySelector('.chart-tooltip')).toHaveTextContent('4 coresCPU3 GiBmemory')
  })

  it('marks a logarithmic scale with round values around the data', () => {
    // Cores: the marks are drawn as mCPU.
    expect(logTicks({min: .05, max: 2})).toEqual([.05, .1, .2, .5, 1, 2])
    expect(logTicks({min: .141, max: .423})).toEqual([.1, .2, .5])
    expect(logTicks({min: .1, max: .1})).toEqual([.1, .2])
    expect(logTicks({min: .001, max: 8})).toEqual([.001, .01, .1, 1, 10])
  })

  it('draws only the given part of the run, on the clock of the whole run', () => {
    const {container} = render(<TimeChart panels={[{...panels[0], series: [{...panels[0].series[0], points: panels[0].series[0].points.slice(2)}]}]} ariaLabel="Pods" range={{from: 30000, to: 60000}} />)
    const ticks = [...container.querySelectorAll('.chart-tick')].map(item => item.textContent)
    expect(ticks).toContain('1:00')
    expect(ticks).not.toContain('0:00')
  })
})

describe('the results page', () => {
  const show = async (...runs: LoadedDataset[]) => {
    vi.mocked(request).mockImplementation(async path => {
      const run = runs.find(item => String(path).includes(`/${item.artifact.id}/`))
      return (run ? structuredClone(run.dataset) : {items: []}) as never
    })
    const experiment = {id: 'exp', name: 'Scaling', kind: 'suite', status: 'succeeded', variants: [{id: 'v', name: 'Default', configuration: {}, trials: runs.map((run, index) => ({id: `t${index}`, position: index + 1, status: 'succeeded', resultArtifactId: run.artifact.id, operationId: ''}))}]} as unknown as Experiment
    render(<ResultsView artifacts={runs.map(run => run.artifact)} experiments={[experiment]} operations={[]} workspaces={[]} session={{authenticated: true} as Session} changed={async () => {}} openOperation={() => {}} focusedExperiment={experiment} />)
    fireEvent.click(await screen.findByRole('tab', {name: 'Load and latency'}))
    return screen.findByRole('region', {name: /^Pods/})
  }

  it('opens on the service with the most pods and reads both panels at once', async () => {
    const section = await show(scaled())
    const services = within(section).getByRole('group', {name: 'Service'})
    expect(within(services).getAllByRole('button').map(item => [item.textContent, item.getAttribute('aria-pressed')])).toEqual([['api', 'true'], ['web', 'false']])
    fireEvent.keyDown(within(section).getByRole('img', {name: 'Pods and CPU per pod of api'}), {key: 'End'})
    expect(section.querySelector('.chart-tooltip')).toHaveTextContent('1:00Pods3podsCPU per pod (mCPU, log scale)40 mCPUrequest120 mCPUlimit')
    const scale = () => [...section.querySelectorAll('.time-chart-panel:last-child .chart-grid-line + .chart-tick')].map(item => item.textContent)
    const before = scale()
    fireEvent.click(within(services).getByRole('button', {name: 'web'}))
    expect(scale()).toEqual(before)
  })

  it('shows one execution at a time', async () => {
    const section = await show(scaled('one'), scaled('two'))
    const executions = within(section).getByRole('group', {name: 'Execution'})
    fireEvent.click(within(executions).getByRole('button', {name: 'Execution 2'}))
    expect(within(executions).getByRole('button', {name: 'Execution 2'})).toHaveAttribute('aria-pressed', 'true')
  })

  it('narrows the numbers to the interval of the address, says so, and goes back', async () => {
    window.location.hash = '#results/instance/exp?from=30&to=45'
    await show(scaled())
    fireEvent.click(screen.getByRole('tab', {name: 'Summary'}))
    expect(screen.getByText(/^Only/)).toHaveTextContent('Only 0:30–0:45')
    expect(screen.getByRole('listitem', {name: 'Throughput'})).toHaveTextContent('20 req/s')
    expect(screen.getByRole('listitem', {name: 'Slow requests'})).toHaveTextContent('33 %')
    fireEvent.click(screen.getByRole('button', {name: 'Whole run'}))
    expect(window.location.hash).toBe('#results/instance/exp')
    expect(screen.queryByText(/^Only/)).not.toBeInTheDocument()
    expect(screen.getByRole('listitem', {name: 'Throughput'})).toHaveTextContent('18 req/s')
    fireEvent.click(screen.getByRole('tab', {name: 'Services'}))
    expect(screen.getByRole('button', {name: /^Used \/ reserved/})).toBeInTheDocument()
  })

  it('keeps an old dataset readable, without the measures it does not have', async () => {
    const section = await show(dataset('old', [series('load.achieved_rps', 'requests_per_second', [10, 10]), series('cpu.cores', 'cores', [.1, .1], pod('api-a')), series('deployment.ready_replicas', 'replicas', [1, 2], {deployment: 'api'})]))
    expect(within(section).getByRole('heading')).toHaveTextContent(/^Pods$/)
    expect(section.querySelectorAll('.time-chart-panel')).toHaveLength(1)
    fireEvent.click(screen.getByRole('tab', {name: 'Summary'}))
    expect(screen.queryByRole('listitem', {name: /Reserved|Slow/})).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('tab', {name: 'Services'}))
    expect(screen.queryByRole('button', {name: /reserved/i})).not.toBeInTheDocument()
  })
})
