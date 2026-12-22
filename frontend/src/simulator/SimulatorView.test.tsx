import {fireEvent, render, screen, waitFor, within} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {afterEach, expect, it, vi} from 'vitest'
import {request} from '../api'
import type {Session} from '../types'
import {SimulatorView} from './SimulatorView'
import type {SimulatorState, Outcome, Simulation} from './model'

vi.mock('../api', () => ({request: vi.fn()}))
afterEach(() => vi.resetAllMocks())

const session = {authenticated: true, csrfToken: 'csrf', user: {role: 'admin'}} as Session
const state: SimulatorState = {available: true, autoscalers: [
  {id: 'a', name: 'bandit', type: 'Git repository'}, {id: 'b', name: 'hpa-50', type: 'Horizontal Pod Autoscaler'},
  {id: 'c', name: 'packed', type: 'Container image', unavailable: 'It runs from an image, which needs a real cluster.'}],
  applications: [{id: 'online-boutique', name: 'Online Boutique'}, {id: 'shop', name: 'Shop'}], referenceApplication: 'online-boutique', calibrationMinutes: 40,
  clusters: [{id: 'lab', name: 'Lab', ready: true, hardware: {nodes: 2, cores: 12, memoryGiB: 24}}], profiles: [],
  reference: {description: 'Three real runs.', coverage: {load: [100, 270]}, hardware: {nodes: 2, cores: 16, memoryGiB: 31, cpu: 'i9'}, validation: [{name: 'Evening', slow: [.1489, .0806], slowRange: [.04, .12], pods: [109, 88], born: [342, 254]}]}}
const series = {middle: [.01, .02], low: [.01, .01], high: [.02, .03]}
const outcome = (name: string, slow: number, cost: number): Outcome => ({name, trials: [{slow, cost, cores: cost, memory: 8, pods: 40, born: 12}], series: {slow: series, pods: series, cores: series, nodeWaiting: series}, services: [{name: 'frontend', pods: 4, cpuRequest: .1, utilization: .7}]})
const load = {shape: 'wave', low: 100, high: 270, period: 20, spike: 5}
const conditions = {load, hours: 3, trials: 8, appChanges: false, sharedNodes: false, otherApps: false, hpa: {cpuUtilization: 70, minReplicas: 1, maxReplicas: 10}}
const done: Simulation = {id: 'sim_1', status: 'succeeded', percent: 100, startedAt: '2026-12-22T10:00:00Z', settings: {...conditions, cluster: {id: '', name: ''}, application: {id: 'online-boutique', name: 'Online Boutique'}, autoscalers: [{id: 'a', name: 'bandit', commit: 'f3e3d6a'.padEnd(40, '0')}]},
  result: {load: [100, 200], autoscalers: [outcome('Kubernetes HPA', .02, 10), outcome('bandit', .01, 7)]}}

function serve(items: Simulation[], more: (path: string, method: string) => unknown = () => undefined) {
  vi.mocked(request).mockImplementation(async (path: string, options?: RequestInit) => {
    const answer = more(path, options?.method ?? 'GET')
    if (answer !== undefined) return answer as never
    if (path === '/administration/simulator/status') return state as never
    if (path === '/administration/simulator/simulations') return {items} as never
    return items.find(item => path.endsWith(item.id)) as never
  })
}

it('says it is a beta and opens the latest simulation with its answer', async () => {
  serve([done])
  render(<SimulatorView session={session} />)
  expect(screen.getByRole('heading', {name: 'Simulator Beta'})).toBeInTheDocument()
  expect(await screen.findByRole('heading', {name: 'Beats the HPA'})).toBeInTheDocument()
  expect(screen.getByText(/costs 30% less/)).toBeInTheDocument()
  expect(screen.getByText('f3e3d6a')).toBeInTheDocument()
  expect(screen.getByText(/Compared with:/).parentElement).toHaveTextContent('HPA at 70% CPU, 1 to 10 replicas per service')
  expect(within(screen.getByRole('table', {name: 'All numbers'})).getByRole('row', {name: /bandit/})).toHaveTextContent('−30%')
  await userEvent.click(screen.getByRole('tab', {name: 'How far to trust it'}))
  expect(screen.getByRole('table', {name: 'Real and simulated runs'})).toHaveTextContent('14.9%')
})

it('runs the chosen autoscalers and follows the simulation to its end', async () => {
  let finished = false
  const running = {...done, id: 'sim_2', status: 'running', percent: 40, result: undefined} as Simulation
  serve([], (path, method) => {
    if (method === 'POST') return {id: 'sim_2'}
    if (path.endsWith('sim_2')) return finished ? {...done, id: 'sim_2'} : running
  })
  render(<SimulatorView session={session} />)
  expect(await screen.findByText('Does your autoscaler beat the HPA?')).toBeInTheDocument()
  expect(screen.getByRole('checkbox', {name: /packed/})).toBeDisabled()
  await userEvent.click(screen.getByRole('checkbox', {name: /hpa-50/}))
  await userEvent.click(screen.getByRole('radio', {name: 'Spikes'}))
  fireEvent.change(screen.getByLabelText('Highest (req/s)'), {target: {value: '400'}})
  fireEvent.change(screen.getByLabelText('Spike (minutes)'), {target: {value: '3'}})
  await userEvent.click(screen.getByRole('button', {name: 'Run simulation'}))
  const start = vi.mocked(request).mock.calls.find(([, options]) => options?.method === 'POST')!
  expect(JSON.parse(start[1]!.body as string)).toEqual({...conditions, load: {...load, shape: 'spikes', high: 400, spike: 3}, clusterId: '', applicationId: 'online-boutique', autoscalerIds: ['a', 'b']})
  expect(await screen.findByRole('progressbar', {name: 'Simulation progress'})).toHaveAttribute('aria-valuenow', '40')
  finished = true
  await waitFor(() => expect(screen.getByRole('heading', {name: 'Beats the HPA'})).toBeInTheDocument(), {timeout: 4000})
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeEnabled()
})

it('explains a failed simulation, and that the simulator is not running', async () => {
  serve([{...done, status: 'failed', result: undefined, error: 'bandit stopped with an error: KeyError'}], path => path === '/administration/simulator/status' ? {...state, available: false, reference: undefined} : undefined)
  render(<SimulatorView session={session} />)
  expect(await screen.findByRole('alert')).toHaveTextContent('bandit stopped with an error: KeyError')
  expect(screen.getByText(/The simulator is not running/)).toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeDisabled()
})

it('asks for the data it misses with a real experiment, only if the administrator agrees', async () => {
  let current = state
  const lab = {...done.settings, load: {...load, high: 500}, cluster: {id: 'lab', name: 'Lab'}}
  const unknown = {load: 0, nodes: 0, newPods: 0}
  const blind = {...done, settings: lab, result: {...done.result!, autoscalers: done.result!.autoscalers.map(item => ({...item, unknown}))}}
  serve([blind], (path, method) => {
    if (path.endsWith('/calibrations')) {
      current = {...state, profiles: [{clusterId: 'lab', applicationId: 'online-boutique', experimentId: 'exp_1', experimentStatus: 'queued'}]}
      return {experimentId: 'exp_1'}
    }
    if (path.endsWith('/status') && method === 'GET') return current
  })
  render(<SimulatorView session={session} />)
  expect(await screen.findByRole('heading', {name: 'Low confidence'})).toBeInTheDocument()
  expect(screen.getByText(/Lab was never calibrated/)).toBeInTheDocument()
  const calls = () => vi.mocked(request).mock.calls.filter(([, options]) => options?.method === 'POST')
  await userEvent.click(screen.getByRole('button', {name: 'Run a calibration'}))
  const dialog = screen.getByRole('dialog', {name: 'Calibrate the simulator', hidden: true})
  expect(dialog).toHaveTextContent('deploys Online Boutique on Lab and loads it for 40 minutes')
  await userEvent.click(within(dialog).getByRole('button', {name: 'Cancel', hidden: true}))
  expect(calls()).toHaveLength(0)

  await userEvent.click(screen.getByRole('button', {name: 'Run a calibration'}))
  await userEvent.click(screen.getByRole('button', {name: 'Start the experiment', hidden: true}))
  await waitFor(() => expect(calls()).toHaveLength(1))
  expect(JSON.parse(calls()[0][1]!.body as string)).toEqual({clusterId: 'lab', applicationId: 'online-boutique', low: 100, high: 500, hpa: conditions.hpa})
  await waitFor(() => expect(screen.queryByRole('button', {name: 'Run a calibration'})).not.toBeInTheDocument())
  await userEvent.selectOptions(screen.getByLabelText('Cluster'), 'lab')
  expect(screen.getByRole('link', {name: 'Calibration run'})).toHaveAttribute('href', '#results/instance/exp_1')
})

it('starts from the calibrated cluster and its loads, and not from what it never saw', async () => {
  serve([], path => path.endsWith('/status') ? {...state, profiles: [{clusterId: 'lab', applicationId: 'online-boutique', calibratedAt: '2026-12-21T10:00:00Z',
    profile: {hardware: state.clusters[0].hardware, coverage: {load: [49.6, 420.2]}, calibration: {runs: 1, hours: .7, check: {slow: [.02, .02], slowError: .01, nodeUse: [.5, .5]}}}}]} : undefined)
  render(<SimulatorView session={session} />)
  expect(await screen.findByLabelText('Cluster')).toHaveValue('lab')
  expect(screen.getByLabelText('Lowest (req/s)')).toHaveValue(50)
  expect(screen.getByLabelText('Highest (req/s)')).toHaveValue(420)
  expect(screen.getByText(/on 1 real run \(0.7 hours\)/)).toBeInTheDocument()
  await userEvent.selectOptions(screen.getByLabelText('Application'), 'shop')
  expect(screen.getByText(/has never seen this application here/)).toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeDisabled()
  expect(screen.getByRole('button', {name: 'Calibrate'})).toBeEnabled()
})
