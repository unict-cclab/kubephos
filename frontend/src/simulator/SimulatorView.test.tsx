import {render, screen, waitFor, within} from '@testing-library/react'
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
  reference: {description: 'Three real runs.', hardware: {nodes: 2, cores: 16, memoryGiB: 31, cpu: 'i9'}, validation: [{name: 'Evening', slow: [.1489, .0806], slowRange: [.04, .12], pods: [109, 88], born: [342, 254]}]}}
const series = {middle: [.01, .02], low: [.01, .01], high: [.02, .03]}
const outcome = (name: string, slow: number, cost: number): Outcome => ({name, trials: [{slow, cost, cores: cost, memory: 8, pods: 40, born: 12}], series: {slow: series, pods: series, cores: series, nodeWaiting: series}, services: [{name: 'frontend', pods: 4, cpuRequest: .1, utilization: .7}]})
const conditions = {load: 'wave', hours: 3, trials: 8, appChanges: false, sharedNodes: false, otherApps: false, hpa: {cpuUtilization: 70, minReplicas: 1, maxReplicas: 10}}
const done: Simulation = {id: 'sim_1', status: 'succeeded', percent: 100, startedAt: '2026-12-22T10:00:00Z', settings: {...conditions, autoscalers: [{id: 'a', name: 'bandit', commit: 'f3e3d6a'.padEnd(40, '0')}]},
  result: {load: [100, 200], autoscalers: [outcome('Kubernetes HPA', .02, 10), outcome('bandit', .01, 7)]}}

function serve(items: Simulation[], more: (path: string, method: string) => unknown = () => undefined) {
  vi.mocked(request).mockImplementation(async (path: string, options?: RequestInit) => {
    const answer = more(path, options?.method ?? 'GET')
    if (answer !== undefined) return answer as never
    if (path === '/administration/simulator') return state as never
    if (path === '/administration/simulations') return {items} as never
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
  await userEvent.click(screen.getByRole('button', {name: 'Run simulation'}))
  const start = vi.mocked(request).mock.calls.find(([, options]) => options?.method === 'POST')!
  expect(JSON.parse(start[1]!.body as string)).toEqual({...conditions, load: 'spikes', autoscalerIds: ['a', 'b']})
  expect(await screen.findByRole('progressbar', {name: 'Simulation progress'})).toHaveAttribute('aria-valuenow', '40')
  finished = true
  await waitFor(() => expect(screen.getByRole('heading', {name: 'Beats the HPA'})).toBeInTheDocument(), {timeout: 4000})
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeEnabled()
})

it('explains a failed simulation, and that the simulator is not running', async () => {
  serve([{...done, status: 'failed', result: undefined, error: 'bandit stopped with an error: KeyError'}], path => path === '/administration/simulator' ? {...state, available: false, reference: undefined} : undefined)
  render(<SimulatorView session={session} />)
  expect(await screen.findByRole('alert')).toHaveTextContent('bandit stopped with an error: KeyError')
  expect(screen.getByText(/The simulator is not running/)).toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Run simulation'})).toBeDisabled()
})
