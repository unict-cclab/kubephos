import {expect, it} from 'vitest'
import {applicationTotals, cores, gibibytes, nodeLabel, scoreTier, sinceText, type CapacityNode} from './performance'

it('names the tiers of the score around the reference machine', () => {
  expect([1, 19, 20, 50, 60, 79, 80, 100].map(scoreTier)).toEqual(['Limited', 'Limited', 'Modest', 'Standard', 'High', 'High', 'Exceptional', 'Exceptional'])
})

it('names the nodes of a multi cluster environment after their cluster', () => {
  const result = {score: 50, threads: 4, reference: '', nodes: [], members: ['rome', 'milan']}
  expect([nodeLabel(result, 'c2/app-1'), nodeLabel(result, 'c9/app-1'), nodeLabel({...result, members: undefined}, 'c1/app-1'), nodeLabel(result, 'app-1')]).toEqual(['milan / app-1', 'c9/app-1', 'c1/app-1', 'app-1'])
})

it('formats cores, memory and time', () => {
  expect(cores(1500)).toBe('1.5')
  expect(cores(16000)).toBe('16')
  expect(gibibytes(3 * 2 ** 29)).toBe('1.5')
  expect(sinceText('2026-12-15T10:00:00Z', Date.parse('2026-12-15T10:00:42Z'))).toBe('42s ago')
  expect(sinceText('2026-12-15T10:00:00Z', Date.parse('2026-12-15T12:30:00Z'))).toBe('2 h ago')
})

it('counts only the ready, schedulable application nodes', () => {
  const node = (role: string, ready = true, schedulable = true): CapacityNode => ({name: role, role, ready, schedulable, allocatable: {cpu: 2000, memory: 4}, requested: {cpu: 500, memory: 1}, free: {cpu: 1500, memory: 3}, pods: 1, maxPods: 110})
  expect(applicationTotals([node('application'), node('application'), node('application', false), node('application', true, false), node('control-plane')])).toEqual({allocatable: {cpu: 4000, memory: 8}, requested: {cpu: 1000, memory: 2}})
})
