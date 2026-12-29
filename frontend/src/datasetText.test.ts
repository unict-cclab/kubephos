import {expect, it} from 'vitest'
import {epoch, shareRepeated} from './datasetText'
import {analysisSeries} from './resultsData'
import type {TimeSeriesDataset} from './types'

const dataset = () => JSON.parse(JSON.stringify({spec: {
  start: '2026-11-01T10:00:00Z', end: '2026-11-01T10:02:00Z',
  series: ['a', 'b'].map(pod => ({metric: 'cpu.cores', unit: 'cores', aggregation: 'sum', labels: {pod}, points: [0, 1, 2, 3].map(minute => ({timestamp: `2026-11-01T10:0${minute}:00Z`, value: minute}))})),
  placement: {status: 'available', nodes: [], stepSeconds: 60, snapshots: [0, 1].map(minute => ({observed: true, timestamp: `2026-11-01T10:0${minute}:00Z`, pods: [{uid: 'u', name: 'a', service: 's', node: minute ? 'n2' : 'n1', cluster: 'c'}, {uid: 'v', name: 'b', service: 's', node: 'n1', cluster: 'c'}]}))}
}})) as TimeSeriesDataset

it('reads instants like Date.parse, invalid ones included', () => {
  for (const text of ['2026-11-01T10:00:00Z', '2026-11-01T10:00:00.250Z', '2026-11-01T10:00:00Z']) expect(epoch(text)).toBe(Date.parse(text))
  expect(epoch('not a date')).toBeNaN()
})

it('shares repeated pods without changing the dataset', () => {
  const value = dataset()
  shareRepeated(value)
  expect(value).toEqual(dataset())
  const [first, second] = value.spec.placement!.snapshots
  expect(second.pods[1]).toBe(first.pods[1])
  // The first pod moved to another node: it is not the same.
  expect(second.pods[0]).not.toBe(first.pods[0])
})

it('selects a metric once, and again when the dataset changes', () => {
  const value = dataset()
  const first = analysisSeries(value, 'cpu.cores')
  expect(first[0].points).toHaveLength(3)
  expect(analysisSeries(value, 'cpu.cores')).toBe(first)
  value.spec.workloadStartedAt = '2026-11-01T10:01:00Z'
  expect(analysisSeries(value, 'cpu.cores')[0].points).toHaveLength(2)
  value.spec.series.push({...value.spec.series[0], labels: {pod: 'c'}})
  expect(analysisSeries(value, 'cpu.cores')).toHaveLength(3)
})
