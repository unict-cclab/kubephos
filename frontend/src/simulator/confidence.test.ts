import {expect, it} from 'vitest'
import {confidence} from './confidence'
import type {Outcome, ProfileSummary, SavedSettings} from './model'

const outcome = (unknown?: Partial<NonNullable<Outcome['unknown']>>) => ({name: 'x', trials: [], series: {}, services: [], unknown: unknown && {load: 0, nodes: 0, newPods: 0, ...unknown}}) as unknown as Outcome
const calibration = (slowError = .01): ProfileSummary => ({hardware: {nodes: 2, cores: 12, memoryGiB: 24}, coverage: {load: [50, 300]}, calibration: {runs: 2, hours: 1.4, check: {slow: [.02, .03], slowError, nodeUse: [.6, .61]}}})
const settings = (patch: Partial<SavedSettings> = {}) => ({load: 'wave', otherApps: false, cluster: {id: 'lab', name: 'Lab'}, calibration: calibration(), ...patch}) as SavedSettings

it('trusts a simulation of what the real runs showed', () => {
  expect(confidence(settings(), [outcome({}), outcome({load: .05})])).toEqual({level: 'high', reasons: ['Everything it met was seen in 2 real runs (1.4 hours) of Lab.']})
})

it('says what it has not seen, on the weaker side of the comparison', () => {
  const {level, reasons} = confidence(settings(), [outcome({load: .45}), outcome({newPods: .2, services: {cart: .3, ad: .05}})])!
  expect(level).toBe('low')
  expect(reasons).toEqual([
    'For 45% of the time the load was outside the 50 to 300 requests per second seen in real runs.',
    'For 20% of the time more pods started together than in real runs.',
    'Pods used more CPU than in real runs: cart.'])
  expect(confidence(settings(), [outcome({}), outcome({nodes: .2})])!.level).toBe('medium')
})

it('knows when a cluster was never calibrated, or badly', () => {
  expect(confidence(settings({calibration: null}), [outcome({})])).toMatchObject({level: 'low', reasons: [expect.stringContaining('Lab was never calibrated')]})
  expect(confidence(settings({cluster: {id: '', name: ''}, calibration: null}), [outcome({})])!.level).toBe('medium')
  expect(confidence(settings({calibration: calibration(.08)}), [outcome({})])).toMatchObject({level: 'medium', reasons: [expect.stringContaining('off by 8%')]})
  expect(confidence(settings({calibration: calibration(.2)}), [outcome({})])!.level).toBe('low')
})

it('stays silent on the first simulations, which did not record it', () => {
  expect(confidence(settings({cluster: undefined}), [outcome()])).toBeUndefined()
})
