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
  applications: [{id: 'dev.kubephos.online-boutique', name: 'Online Boutique', needsIstio: true, stateful: ['redis-cart'], recommended: {frontend: {cpuRequest: 100, cpuLimit: 200, memoryRequest: 64, memoryLimit: 128}}}, {id: 'shop', name: 'Shop'}], referenceApplication: 'dev.kubephos.online-boutique', calibrationMinutes: 40, calibrationRuns: 3,
  clusters: [{id: 'lab', name: 'Lab', ready: true, hardware: {nodes: 2, cores: 12, memoryGiB: 24}, nodePools: ['fast', 'slow']}], profiles: [],
  reference: {description: 'Three real runs.', coverage: {load: [100, 270]}, hardware: {nodes: 2, cores: 16, memoryGiB: 31, cpu: 'i9'}, validation: [{name: 'Evening', slow: [.1489, .0806], slowRange: [.04, .12], pods: [109, 88], born: [342, 254]}]}}
const series = {middle: [.01, .02], low: [.01, .01], high: [.02, .03]}
const outcome = (name: string, slow: number, cost: number): Outcome => ({name, trials: [{slow, cost, cores: cost, memory: 8, pods: 40, born: 12}], series: {slow: series, pods: series, cores: series, nodeWaiting: series}, services: [{name: 'frontend', pods: 4, cpuRequest: .1, utilization: .7}]})
const load = {shape: 'wave', low: 100, high: 270, period: 20, spike: 5}
const conditions = {load, hours: 3, trials: 8, appChanges: false, sharedNodes: false, otherApps: false, hpa: {cpuUtilization: 70, minReplicas: 1, maxReplicas: 10}}
const done: Simulation = {id: 'sim_1', name: '', kept: false, status: 'succeeded', percent: 100, startedAt: '2026-12-22T10:00:00Z', settings: {...conditions, cluster: {id: 'lab', name: 'Lab'}, application: {id: 'dev.kubephos.online-boutique', name: 'Online Boutique'}, autoscalers: [{id: 'a', name: 'bandit', commit: 'f3e3d6a'.padEnd(40, '0')}]},
  result: {load: [100, 200], autoscalers: [outcome('Kubernetes HPA', .02, 10), outcome('bandit', .01, 7)]}}

function serve(items: Simulation[], more: (path: string, method: string) => unknown = () => undefined) {
  vi.mocked(request).mockImplementation(async (path: string, options?: RequestInit) => {
    const answer = more(path, options?.method ?? 'GET')
    if (answer !== undefined) return answer as never
    if (path === '/administration/simulator/status') return state as never
    if (path.includes('/latest-configuration')) return {name: '', placed: false} as never
    if (path === '/administration/simulator/simulations') return {items, saved: 30} as never
    return items.find(item => path.endsWith(item.id)) as never
  })
}

const press = async (name: string | RegExp) => userEvent.click(await screen.findByRole('button', {name}))
const openResult = () => press(/^bandit vs HPA/)

it('says it is a beta and answers with the HPA it compares with', async () => {
  serve([done])
  render(<SimulatorView session={session} />)
  expect(screen.getByRole('heading', {name: 'Simulator Beta'})).toBeInTheDocument()
  await openResult()
  expect(await screen.findByRole('heading', {name: 'Beats the HPA'})).toBeInTheDocument()
  expect(screen.getByText(/costs 30% less/)).toBeInTheDocument()
  expect(screen.getByText('f3e3d6a')).toBeInTheDocument()
  expect(screen.getByText(/Compared with:/).parentElement).toHaveTextContent('HPA at 70% CPU, 1 to 10 replicas per service')
  await userEvent.click(screen.getByRole('tab', {name: 'All numbers'}))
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
  expect(await screen.findByText('No simulations yet')).toBeInTheDocument()
  await press('New simulation')
  expect(screen.queryByRole('checkbox', {name: /packed/})).not.toBeInTheDocument()
  expect(screen.getByText('1 cannot be simulated')).toBeInTheDocument()
  await userEvent.click(screen.getByRole('checkbox', {name: /hpa-50/}))
  await userEvent.click(screen.getByRole('radio', {name: 'Spikes'}))
  fireEvent.change(screen.getByLabelText('Highest (req/s)'), {target: {value: '400'}})
  fireEvent.change(screen.getByLabelText('Spike lasts (minutes)'), {target: {value: '3'}})
  fireEvent.change(screen.getByLabelText('Max replicas'), {target: {value: '15'}})
  await userEvent.click(screen.getByRole('button', {name: 'Run simulation'}))
  const start = vi.mocked(request).mock.calls.find(([, options]) => options?.method === 'POST')!
  expect(JSON.parse(start[1]!.body as string)).toEqual({...conditions, load: {...load, shape: 'spikes', high: 400, spike: 3}, hpa: {...conditions.hpa, maxReplicas: 15}, clusterId: 'lab', applicationId: 'dev.kubephos.online-boutique', autoscalerIds: ['a', 'b']})
  expect(await screen.findByRole('progressbar', {name: 'Simulation progress'})).toHaveAttribute('aria-valuenow', '40')
  finished = true
  await waitFor(() => expect(screen.getByRole('heading', {name: 'Beats the HPA'})).toBeInTheDocument(), {timeout: 4000})
  await press('Back to Simulations')
  await press('New simulation')
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeEnabled()
})

it('starts the pods with the recommended resources, or with others', async () => {
  const usual = {request: .1, memoryRequest: 64, memory: 30}
  const advised = {cpuRequest: 100, cpuLimit: 200, memoryRequest: 64, memoryLimit: 128}
  serve([], (path, method) => method === 'POST' ? {id: 'sim_1'} : path.endsWith('sim_1') ? done : path.endsWith('/status')
    ? {...state, reference: {...state.reference!, services: {frontend: usual, cartservice: {...usual, request: .2}}}, applications: [{...state.applications[0], recommended: {frontend: advised, cartservice: advised}}]} : undefined)
  render(<SimulatorView session={session} />)
  await press('New simulation')
  expect(screen.getByRole('radio', {name: /As in the real runs/})).toBeChecked()
  expect(screen.queryByRole('table', {name: 'Resources of a pod'})).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('radio', {name: /Recommended/}))
  expect(screen.getByRole('row', {name: 'frontend 100 200 64 128'})).toBeInTheDocument()
  expect(screen.getByLabelText('Summary')).toHaveTextContent('CPU 100 m (limit 200 m), memory 64 MiB (limit 128 MiB) per pod')
  await userEvent.click(screen.getByRole('radio', {name: /Custom/}))
  fireEvent.change(screen.getByLabelText('CPU limit of all services'), {target: {value: '400'}})
  fireEvent.change(screen.getByLabelText('CPU limit of frontend'), {target: {value: ''}})
  fireEvent.change(screen.getByLabelText('Memory request of cartservice'), {target: {value: '16'}})
  fireEvent.change(screen.getByLabelText('Memory limit of cartservice'), {target: {value: '20'}})
  expect(screen.getByText(/cartservice used more memory than this limit/)).toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', {name: 'Run simulation'}))
  const start = vi.mocked(request).mock.calls.find(([, options]) => options?.method === 'POST')!
  expect(JSON.parse(start[1]!.body as string).resources).toEqual({frontend: {cpuRequest: 100, memoryRequest: 64, memoryLimit: 128}, cartservice: {cpuRequest: 100, cpuLimit: 400, memoryRequest: 16, memoryLimit: 20}})
})

it('explains a failed simulation, and that the simulator is not running', async () => {
  serve([{...done, status: 'failed', result: undefined, error: 'bandit stopped with an error: KeyError'}], path => path === '/administration/simulator/status' ? {...state, available: false, reference: undefined} : undefined)
  render(<SimulatorView session={session} />)
  await openResult()
  expect(await screen.findByRole('alert')).toHaveTextContent('bandit stopped with an error: KeyError')
  expect(screen.getByText(/The simulator is not running/)).toBeInTheDocument()
  await press('Back to Simulations')
  await press('New simulation')
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeDisabled()
})

it('runs a simulation again against another HPA, or from its settings', async () => {
  serve([{...done, settings: {...done.settings, hours: 6}}], (_, method) => method === 'POST' ? {id: 'sim_1'} : undefined)
  render(<SimulatorView session={session} />)
  await openResult()
  await userEvent.click(screen.getByRole('button', {name: 'Change the HPA'}))
  const dialog = within(screen.getByRole('dialog', {name: 'Compare with another HPA', hidden: true}))
  fireEvent.change(dialog.getByLabelText('Max replicas'), {target: {value: '15'}})
  await userEvent.click(dialog.getByRole('button', {name: 'Run again', hidden: true}))
  const start = await waitFor(() => vi.mocked(request).mock.calls.find(([, options]) => options?.method === 'POST')!)
  expect(JSON.parse(start[1]!.body as string)).toEqual({...conditions, hours: 6, hpa: {...conditions.hpa, maxReplicas: 15}, clusterId: 'lab', applicationId: 'dev.kubephos.online-boutique', autoscalerIds: ['a']})
  await userEvent.click(screen.getByRole('button', {name: 'Edit and run again'}))
  expect(screen.getByLabelText('Simulated time')).toHaveValue('6')
})

it('moves a simulation without a cluster of yours to one of them', async () => {
  serve([{...done, settings: {...done.settings, cluster: {id: '', name: ''}}}])
  render(<SimulatorView session={session} />)
  await openResult()
  expect(screen.queryByRole('button', {name: 'Change the HPA'})).not.toBeInTheDocument()
  await press('Edit and run again')
  expect(within(screen.getByLabelText('Cluster')).getAllByRole('option')).toHaveLength(1)
  expect(screen.getByLabelText('Cluster')).toHaveValue('lab')
  expect(screen.getByLabelText('Summary')).toHaveTextContent('Online Boutique on Lab')
})

it('keeps, names, filters and deletes the simulations of the history', async () => {
  const other = {...done, id: 'sim_2', kept: true, settings: {...done.settings, autoscalers: [{id: 'b', name: 'hpa-50'}]}}
  let items: Simulation[] = [done, other].map(({result, ...item}) => ({...item, outcomes: result!.autoscalers.map(({name, trials}) => ({name, trials}))}))
  serve([done], (path, method) => {
    if (method === 'PATCH') {items = items.map(item => path.endsWith(item.id) ? {...item, name: 'Best so far'} : item); return null}
    if (method === 'DELETE') {items = []; return null}
    if (path.endsWith('/simulations')) return {items, saved: 30}
  })
  render(<SimulatorView session={session} />)
  await screen.findByText(/The latest 30 are saved/)
  expect(screen.getAllByRole('listitem')).toHaveLength(2)
  expect(screen.getAllByText('Beats the HPA')).toHaveLength(2)
  expect(screen.getByText(/The latest 30 are saved/)).toBeInTheDocument()
  await userEvent.click(screen.getByRole('checkbox', {name: 'Kept only'}))
  expect(screen.getByRole('listitem')).toHaveTextContent('hpa-50 vs HPA 70%, 1–10 replicas')
  await userEvent.click(screen.getByRole('checkbox', {name: 'Kept only'}))
  await openResult()
  await press('Rename')
  await userEvent.type(screen.getByLabelText('Name'), 'Best so far')
  await userEvent.click(screen.getByRole('button', {name: 'Save', hidden: true}))
  expect(await screen.findByRole('heading', {name: 'Best so far'})).toBeInTheDocument()
  await press('Back to Simulations')
  await userEvent.click(screen.getByRole('checkbox', {name: 'Select all'}))
  await userEvent.click(screen.getByRole('button', {name: 'Delete selected'}))
  expect(screen.getByText('Delete 2 simulations, 1 of them kept?')).toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', {name: 'Delete', hidden: true}))
  expect(await screen.findByText('No simulations yet')).toBeInTheDocument()
  expect(vi.mocked(request).mock.calls.find(([, options]) => options?.method === 'DELETE')![0]).toBe('/administration/simulator/simulations?id=sim_1&id=sim_2')
})

it('asks for the data it misses with a real experiment, only if the administrator agrees', async () => {
  let current = state
  let answer = () => {}
  const lab = {...done.settings, load: {...load, high: 500}, cluster: {id: 'lab', name: 'Lab'}}
  const unknown = {load: 0, nodes: 0, newPods: 0}
  const blind = {...done, settings: lab, result: {...done.result!, autoscalers: done.result!.autoscalers.map(item => ({...item, unknown}))}}
  serve([blind], (path, method) => {
    if (path.endsWith('/calibrations')) {
      current = {...state, profiles: [{clusterId: 'lab', applicationId: 'dev.kubephos.online-boutique', experimentId: 'exp_1', experimentStatus: 'queued'}]}
      return new Promise(resolve => {answer = () => resolve({experimentIds: ['exp_1']})})
    }
    if (path.endsWith('/status') && method === 'GET') return current
  })
  render(<SimulatorView session={session} />)
  await openResult()
  expect(await screen.findByRole('heading', {name: 'Low confidence'})).toBeInTheDocument()
  expect(screen.getByText(/Lab had no calibration/)).toBeInTheDocument()
  const calls = () => vi.mocked(request).mock.calls.filter(([, options]) => options?.method === 'POST')
  await userEvent.click(screen.getByRole('button', {name: 'Run a calibration'}))
  const dialog = screen.getByRole('dialog', {name: 'Calibrate the simulator', hidden: true})
  expect(dialog).toHaveTextContent('deploys Online Boutique on Lab and loads it for 40 minutes, with Istio')
  await userEvent.click(within(dialog).getByRole('button', {name: 'Cancel', hidden: true}))
  expect(calls()).toHaveLength(0)

  await userEvent.click(screen.getByRole('button', {name: 'Run a calibration'}))
  await userEvent.click(screen.getByRole('button', {name: 'Start the calibration', hidden: true}))
  await waitFor(() => expect(calls()).toHaveLength(1))
  expect(JSON.parse(calls()[0][1]!.body as string)).toEqual({clusterId: 'lab', applicationId: 'dev.kubephos.online-boutique', low: 100, high: 500, runs: 3, nodePool: '',
    resources: {frontend: {cpuRequest: 100, cpuLimit: 1000, memoryRequest: 64, memoryLimit: 128}}})
  const starting = () => screen.queryByRole('dialog', {name: 'Calibrate the simulator', hidden: true})
  expect(within(starting()!).getByRole('button', {name: 'Starting…', hidden: true})).toBeDisabled()
  expect(within(starting()!).getByRole('button', {name: 'Cancel', hidden: true})).toBeDisabled()
  expect(within(starting()!).queryByRole('button', {name: 'Close', hidden: true})).not.toBeInTheDocument()
  answer()
  await waitFor(() => expect(starting()).not.toBeInTheDocument())
  await waitFor(() => expect(screen.queryByRole('button', {name: 'Run a calibration'})).not.toBeInTheDocument())
  await press('Back to Simulations')
  await press('New simulation')
  await userEvent.selectOptions(screen.getByLabelText('Cluster'), 'lab')
  expect(screen.getByText('Calibrating')).toBeInTheDocument()
  expect(screen.getByRole('link', {name: 'calibration run'})).toHaveAttribute('href', '#results/instance/exp_1')
})

it('starts from the calibrated cluster and its loads, and not from what it never saw', async () => {
  serve([], path => path.endsWith('/status') ? {...state, profiles: [{clusterId: 'lab', applicationId: 'dev.kubephos.online-boutique', calibratedAt: '2026-12-21T10:00:00Z',
    profile: {hardware: state.clusters[0].hardware, coverage: {load: [49.6, 420.2]}, calibration: {runs: 1, hours: .7, check: {slow: [.02, .02], slowError: .01, nodeUse: [.5, .5]}}}}]} : undefined)
  render(<SimulatorView session={session} />)
  await press('New simulation')
  expect(screen.getByLabelText('Cluster')).toHaveValue('lab')
  expect(screen.getByLabelText('Lowest (req/s)')).toHaveValue(50)
  expect(screen.getByLabelText('Highest (req/s)')).toHaveValue(420)
  expect(screen.getByText(/From 1 real run, at 50 to 420 requests per second/)).toBeInTheDocument()
  await userEvent.selectOptions(screen.getByLabelText('Application'), 'shop')
  expect(screen.getByText(/Shop needs a calibration/)).toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeDisabled()
  expect(screen.getByRole('button', {name: 'Calibrate'})).toBeEnabled()
})

it('shows what it learned of every cluster, and why a calibration taught nothing', async () => {
  const profile = {clusterId: 'lab', applicationId: 'dev.kubephos.online-boutique', experimentId: 'exp_1', experimentStatus: 'succeeded'}
  let current = profile as SimulatorState['profiles'][number]
  serve([], path => path.endsWith('/status') ? {...state, profiles: [current]} : undefined)
  const {unmount} = render(<SimulatorView session={session} />)
  await press('Calibration')
  const lab = () => within(screen.getByRole('article', {name: 'Lab'}))
  expect(lab().getByText('2 nodes, 12 cores, 24 GiB')).toBeInTheDocument()
  expect(lab().getByRole('status')).toHaveTextContent('Almost readyThe calibration run ended.')
  unmount()
  current = {...profile, lastProblem: 'The runs are too short.'}
  const {unmount: unmountProblem} = render(<SimulatorView session={session} />)
  await press('Calibration')
  expect(lab().getByRole('status')).toHaveTextContent('Not calibratedThe latest run could not be used. The runs are too short.')
  unmountProblem()
  current = {...profile, outdated: true}
  render(<SimulatorView session={session} />)
  await press('Calibration')
  expect(lab().getByRole('status')).toHaveTextContent('Out of dateThe simulator has changed since this calibration.')
  await userEvent.click(lab().getByRole('button', {name: 'Calibrate'}))
  const dialog = screen.getByRole('dialog', {name: 'Calibrate the simulator', hidden: true})
  await userEvent.selectOptions(within(dialog).getByLabelText('Application'), 'shop')
  expect(dialog).toHaveTextContent('deploys Shop on Lab and loads it for 40 minutes. It waits')
})

it('calibrates with the chosen resources and nodes', async () => {
  const profiles = [{clusterId: 'lab', applicationId: 'dev.kubephos.online-boutique', outdated: true}]
  serve([], (path, method) => path.endsWith('/status') ? {...state, profiles} : path.includes('/latest-configuration') ? {name: 'Evening', placed: path.includes('boutique')} : method === 'POST' ? {experimentIds: []} : undefined)
  const sent = () => JSON.parse(vi.mocked(request).mock.calls.filter(([, options]) => options?.method === 'POST').at(-1)![1]!.body as string)
  const field = (label: string | RegExp) => screen.getByLabelText(label)
  const calibrate = async () => {
    await userEvent.click(within(screen.getByRole('article', {name: 'Lab'})).getByRole('button', {name: 'Calibrate'}))
    await waitFor(() => expect(screen.getByRole('button', {name: 'Start the calibration', hidden: true})).toBeEnabled())
  }
  const start = async () => {
    await userEvent.click(screen.getByRole('button', {name: 'Start the calibration', hidden: true}))
    await waitFor(() => expect(screen.queryByLabelText('Microservices')).not.toBeInTheDocument())
  }
  render(<SimulatorView session={session} />)
  await press('Calibration')

  await calibrate()
  expect(field('Microservices')).toHaveDisplayValue('As in Evening')
  await userEvent.click(field(/^Latest configuration/))
  await start()
  expect(sent()).not.toHaveProperty('nodePool')
  expect(sent()).not.toHaveProperty('resources')

  await calibrate()
  await userEvent.click(field(/^Custom/))
  await userEvent.clear(field('CPU limit of frontend'))
  await userEvent.selectOptions(field('Microservices'), 'Pool fast')
  await userEvent.selectOptions(field('Stateful services (1)'), 'Pool fast')
  expect(field('Microservices')).toHaveDisplayValue('Pool slow')
  await userEvent.selectOptions(field('Microservices'), 'Pool fast')
  expect(field('Stateful services (1)')).toHaveDisplayValue('With the microservices')
  await userEvent.selectOptions(field('Stateful services (1)'), 'Pool slow')
  await start()
  expect(sent()).toMatchObject({nodePool: 'fast', statefulNodePool: 'slow', resources: {frontend: {cpuRequest: 100, memoryRequest: 64, memoryLimit: 128}}})
  expect(sent().resources.frontend).not.toHaveProperty('cpuLimit')

  await calibrate()
  await userEvent.selectOptions(field('Application'), 'shop')
  await waitFor(() => expect(field('Microservices')).toHaveDisplayValue('Any application node'))
  expect(screen.queryByLabelText(/^Recommended/)).not.toBeInTheDocument()
  await start()
  expect(sent()).toMatchObject({applicationId: 'shop', nodePool: ''})
})

// A month of one point every half an hour, after the first hour.
function longResult(result: NonNullable<Simulation['result']>) {
  const points = (value: number) => Array<number>(2 + 30 * 48).fill(value)
  const series = Object.fromEntries(['slow', 'pods', 'cores', 'nodeWaiting'].map(name => [name, {middle: points(.02), low: points(.01), high: points(.03)}]))
  return {...result, pointMinutes: 30, load: points(150), autoscalers: result.autoscalers.map(item => ({...item, series}))}
}

it('simulates up to a month, on a daily cycle', async () => {
  const month = {...done, settings: {...done.settings, hours: 720, load: {...load, period: 1440}}, result: longResult(done.result!)} as Simulation
  serve([month], (_, method) => method === 'POST' ? {id: 'sim_1'} : undefined)
  render(<SimulatorView session={session} />)
  await openResult()
  expect(await screen.findByText(/Rises and falls every 24 hours.*30 days after the first hour/)).toBeInTheDocument()
  expect(screen.getByText('Mean of each day, after the first hour')).toBeInTheDocument()
  expect(screen.queryByText(/Each point is the mean/)).not.toBeInTheDocument()
  expect(screen.getAllByRole('option', {name: /^Day \d+$/})).toHaveLength(30)
  await userEvent.selectOptions(screen.getByLabelText('Days'), 'Day 30')
  expect(screen.getByText('Time from the start of day 30')).toBeInTheDocument()
  expect(screen.getByText(/Each point is the mean of 30 minutes/)).toBeInTheDocument()
  await userEvent.click(screen.getByRole('tab', {name: 'Services'}))
  expect(screen.getByText(/Averages of the last day/)).toBeInTheDocument()
  await press('Back to Simulations')
  await press('New simulation')
  expect(screen.queryByText(/For a daily cycle/)).not.toBeInTheDocument()
  await userEvent.selectOptions(screen.getByLabelText('Simulated time'), '30 days')
  expect(screen.getByText('For a daily cycle, repeat every 1440 minutes.')).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('Repeats every (minutes)'), {target: {value: '1440'}})
  expect(screen.queryByText(/For a daily cycle/)).not.toBeInTheDocument()
  expect(screen.getByText(/The first day\./)).toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', {name: 'Run simulation'}))
  const start = vi.mocked(request).mock.calls.find(([, options]) => options?.method === 'POST')!
  expect(JSON.parse(start[1]!.body as string)).toMatchObject({hours: 720, load: {period: 1440}})
})
