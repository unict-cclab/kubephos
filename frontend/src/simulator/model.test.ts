import {expect, it} from 'vitest'
import {compare, loads, verdict, type Outcome, type Trial} from './model'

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

it('draws every load within its box', () => {
  for (const load of loads) for (let x = 0; x <= 1; x += .01) {
    expect(load.shape(x)).toBeGreaterThanOrEqual(0)
    expect(load.shape(x)).toBeLessThanOrEqual(1)
  }
})
