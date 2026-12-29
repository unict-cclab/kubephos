import {expect, it} from 'vitest'
import {byDay, compare, daysOf, describeLoad, rateAt, requestOf, shapes, simulationTitle, verdict, type Outcome, type SavedSettings, type Trial} from './model'

const trial = (slow: number, cost: number): Trial => ({slow, cost, cores: cost, memory: 8, pods: 40, born: 10})
const outcome = (...trials: Trial[]) => ({name: 'x', trials, series: {}, services: []}) as unknown as Outcome
const hpa = outcome(trial(.02, 10), trial(.02, 10), trial(.02, 10), trial(.02, 10))
const judge = (slows: number[], cost: number) => verdict(compare(outcome(...slows.map(slow => trial(slow, cost))), hpa))

it('compares an autoscaler with the HPA repetition by repetition', () => {
  const comparison = compare(outcome(trial(.01, 7), trial(.01, 7), trial(.03, 7), trial(.01, 7)), hpa)
  expect(comparison).toMatchObject({faster: 3, trials: 4})
  expect(comparison.cost).toBeCloseTo(-.3)
  expect(comparison.autoscaler.slow).toBeCloseTo(.015)
})

it('judges speed and cost together', () => {
  const faster = [.01, .01, .01, .01]
  const even = [.01, .01, .03, .03]
  const slower = [.05, .05, .05, .05]
  expect(judge(faster, 7)).toMatchObject({outcome: 'better', title: 'Beats the HPA'})
  expect(judge(faster, 13)).toMatchObject({outcome: 'even', title: 'Faster, but more expensive'})
  expect(judge(even, 7)).toMatchObject({outcome: 'better', title: 'As fast as the HPA, for less'})
  expect(judge(even, 10)).toMatchObject({outcome: 'even', title: 'Even with the HPA'})
  expect(judge(even, 13)).toMatchObject({outcome: 'even', title: 'As fast as the HPA, but more expensive'})
  expect(judge(slower, 7)).toMatchObject({outcome: 'worse', title: 'Cheaper, but slower'})
  expect(judge(slower, 13)).toMatchObject({outcome: 'worse', title: 'Loses against the HPA'})
  expect(judge(faster, 7).text).toBe('It is faster and costs 30% less. 1.00% slow requests against 2.00% of the HPA, fewer in 4 of 4 repetitions.')
})

it('splits long simulations into days, after the first hour', () => {
  expect([72, 168].map(byDay)).toEqual([false, true])
  const days = daysOf([9, 9, ...Array<number>(48).fill(1), ...Array<number>(47).fill(2)], 30)
  expect(days.map(day => [day.length, day[0], day.at(-1)])).toEqual([[48, 1, 1], [47, 2, 2]])
})

it('draws the loads as the simulator makes them', () => {
  const at = (shape: string, ...minutes: number[]) => minutes.map(minute => Math.round(rateAt({shape, low: 100, high: 300, period: 20, spike: 5}, minute)))
  expect(at('wave', 3.5, 8.5, 18.5)).toEqual([200, 300, 100])
  expect(at('steps', 0, 9, 10, 20)).toEqual([100, 100, 300, 100])
  expect(at('spikes', 0, 4, 5, 20)).toEqual([300, 300, 100, 300])
  expect(at('ramp', 0, 10, 20)).toEqual([100, 200, 100])
  expect(at('steady', 0, 50)).toEqual([300, 300])
  for (const {id} of shapes) for (const rate of at(id, ...Array(300).keys())) {
    expect(rate).toBeGreaterThanOrEqual(100)
    expect(rate).toBeLessThanOrEqual(300)
  }
})

it('asks for a saved simulation again, unless its load no longer exists', () => {
  const settings: SavedSettings = {load: {shape: 'ramp', low: 1, high: 2, period: 3, spike: 1}, hours: 2, trials: 4, appChanges: false, sharedNodes: true, otherApps: false, hpa: {cpuUtilization: 70, minReplicas: 1, maxReplicas: 15},
    autoscalers: [{id: 'a', name: 'bandit', commit: 'c'}], cluster: {id: 'lab', name: 'Lab'}, application: {id: 'shop', name: 'Shop'}, calibration: null}
  const {autoscalers, cluster, application, calibration, ...conditions} = settings
  expect(requestOf(settings)).toEqual({...conditions, clusterId: 'lab', applicationId: 'shop', autoscalerIds: ['a']})
  expect(requestOf({...settings, load: 'slow-wave'})).toBeUndefined()
  expect(simulationTitle({name: '', settings})).toBe('bandit vs HPA 70%, 1–15 replicas')
  expect(simulationTitle({name: 'Best', settings})).toBe('Best')
})

it('describes a load, and those saved by name', () => {
  const load = {shape: 'spikes', low: 50, high: 400, period: 30, spike: 5}
  expect(describeLoad(load)).toBe('A spike of 5 minutes every 30 minutes, 50 to 400 requests per second')
  expect(describeLoad({...load, shape: 'steady'})).toBe('Steady at 400 requests per second')
  expect(describeLoad({...load, shape: 'wave', period: 1440})).toBe('Rises and falls every 24 hours, 50 to 400 requests per second')
  expect(describeLoad('slow-wave')).toBe('Load: slow-wave')
})
