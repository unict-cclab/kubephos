import {epoch} from '../../datasetText'
import {analysisSeries, counterRunTotal, type LoadedDataset} from '../../resultsData'
import type {MetricSeries} from '../../types'
import {displayValue} from './display'
import type {OverviewGroup} from './overview'

// Resource figures of the key-number row: scaling, CPU, memory and restarts of the
// application workloads (the load generator is excluded, see analysisSeries), measured
// over the workload window. One ResourceRun per execution, one ResourceSummary per group
// (variant), so the experiment page and the comparison worker build the same row.

export interface Reservation {mean: number; usedShare?: number}

export interface ResourceRun {
  replicas?: {start: number; min: number; max: number; events: number}
  cpu?: {mean: number; peak: number; limitShare?: number}
  memory?: {mean: number; peak: number; limitShare?: number}
  cpuReserved?: Reservation
  memoryReserved?: Reservation
  restarts?: number
}

export interface ResourceSummary {
  groupId: string
  runs: number
  autoscaled: boolean
  replicas?: {start: number; min: number; max: number; events: number}
  cpu?: {mean: number; peak: number; limitShare?: number}
  memory?: {mean: number; peak: number; limitShare?: number}
  cpuReserved?: Reservation
  memoryReserved?: Reservation
  restarts?: number
}

// Per-timestamp sum over series (all pods / workloads), in time order.
function totals(series: MetricSeries[], keep: (series: MetricSeries) => boolean = () => true): number[] {
  const sums = new Map<number, number>()
  for (const item of series) {
    if (!keep(item)) continue
    for (const point of item.points) {
      const at = epoch(point.timestamp)
      if (Number.isFinite(at) && Number.isFinite(point.value)) sums.set(at, (sums.get(at) ?? 0) + point.value)
    }
  }
  return [...sums].sort((left, right) => left[0] - right[0]).map(([, value]) => value)
}

const mean = (values: number[]) => values.length ? values.reduce((sum, value) => sum + value, 0) / values.length : undefined

// What the pods used, as a percentage of what `allowance` (a request or a limit) gives them.
// Only the pods that have one count; without pod labels every series is used.
function shareOf(used: MetricSeries[], allowance: MetricSeries[]): number | undefined {
  const pods = new Set(allowance.map(entry => entry.labels.pod).filter(Boolean))
  const part = mean(totals(used, entry => !pods.size || pods.has(entry.labels.pod)))
  const whole = mean(totals(allowance))
  return part !== undefined && whole ? part / whole * 100 : undefined
}

function usage(item: LoadedDataset, metric: string, limitMetric: string): ResourceRun['cpu'] {
  const series = analysisSeries(item.dataset, metric)
  const values = totals(series)
  const average = mean(values)
  if (average === undefined) return undefined
  return {mean: average, peak: values.reduce((peak, value) => Math.max(peak, value), 0), limitShare: shareOf(series, analysisSeries(item.dataset, limitMetric))}
}

// What the pods requested, whether they used it or not.
function reservation(item: LoadedDataset, metric: string, usedMetric: string): Reservation | undefined {
  const series = analysisSeries(item.dataset, metric)
  const average = mean(totals(series))
  return average === undefined ? undefined : {mean: average, usedShare: shareOf(analysisSeries(item.dataset, usedMetric), series)}
}

// Total ready replicas over time and the number of changes of any workload's ready count.
function replicas(item: LoadedDataset): ResourceRun['replicas'] {
  const series = analysisSeries(item.dataset, 'deployment.ready_replicas')
  const values = totals(series)
  if (!values.length) return undefined
  let events = 0
  for (const entry of series) {
    const ordered = entry.points.filter(point => Number.isFinite(point.value)).sort((left, right) => epoch(left.timestamp) - epoch(right.timestamp))
    for (let index = 1; index < ordered.length; index++) if (ordered[index].value !== ordered[index - 1].value) events++
  }
  return {start: values[0], min: Math.min(...values), max: Math.max(...values), events}
}

export function resourceRun(item: LoadedDataset): ResourceRun {
  return {
    replicas: replicas(item),
    cpu: usage(item, 'cpu.cores', 'cpu.limit_cores'),
    memory: usage(item, 'memory.working_set', 'memory.limit_bytes'),
    cpuReserved: reservation(item, 'cpu.request_cores', 'cpu.cores'),
    memoryReserved: reservation(item, 'memory.request_bytes', 'memory.working_set'),
    restarts: counterRunTotal(item.dataset, 'pod.restarts')
  }
}

// Configured autoscaler (any autoscaler.* component) in a variant configuration.
export function hasAutoscaler(configuration: Record<string, unknown> | undefined): boolean {
  const components = Array.isArray(configuration?.components) ? configuration.components : []
  return components.some(component => Boolean(component) && typeof component === 'object' && String((component as Record<string, unknown>).capability ?? '').startsWith('autoscaler.'))
}

const meanOf = <T>(runs: T[], read: (run: T) => number | undefined) => mean(runs.map(read).filter((value): value is number => value !== undefined && Number.isFinite(value)))

// Repetitions: usage figures are means across executions; the replica range spans them all.
export function resourceSummary(groupId: string, items: LoadedDataset[], autoscaled: boolean): ResourceSummary {
  const runs = items.map(resourceRun)
  const scaled = runs.flatMap(run => run.replicas ? [run.replicas] : [])
  const usageOf = (key: 'cpu' | 'memory') => {
    const list = runs.flatMap(run => run[key] ? [run[key]!] : [])
    return list.length ? {mean: meanOf(list, entry => entry.mean)!, peak: meanOf(list, entry => entry.peak)!, limitShare: meanOf(list, entry => entry.limitShare)} : undefined
  }
  const reservedOf = (key: 'cpuReserved' | 'memoryReserved') => {
    const list = runs.flatMap(run => run[key] ? [run[key]!] : [])
    return list.length ? {mean: meanOf(list, entry => entry.mean)!, usedShare: meanOf(list, entry => entry.usedShare)} : undefined
  }
  return {
    groupId, runs: items.length, autoscaled,
    replicas: scaled.length ? {start: meanOf(scaled, entry => entry.start)!, min: Math.min(...scaled.map(entry => entry.min)), max: Math.max(...scaled.map(entry => entry.max)), events: meanOf(scaled, entry => entry.events)!} : undefined,
    cpu: usageOf('cpu'), memory: usageOf('memory'),
    cpuReserved: reservedOf('cpuReserved'), memoryReserved: reservedOf('memoryReserved'),
    restarts: meanOf(runs, run => run.restarts)
  }
}

// --- presentation ---

export type ResourceId = 'scaling' | 'cpu' | 'cpu-reserved' | 'memory' | 'memory-reserved' | 'restarts'
export interface ResourceEntry {group: OverviewGroup; value: string; unit: string; detail?: string; tone?: 'warning'}
export interface ResourceCard {id: ResourceId; title: string; entries: ResourceEntry[]}

const whole = (value: number) => Math.round(value).toLocaleString('en-US')
const count = (value: number) => Number.isInteger(value) ? whole(value) : value.toLocaleString('en-US', {maximumFractionDigits: 1})
const plural = (value: number, word: string) => `${count(value)} ${word}${Math.round(value * 10) === 10 ? '' : 's'}`
const percent = (value: number) => `${value >= 10 ? whole(value) : value.toFixed(1)} %`
const share = (value: number | undefined, what: string) => value === undefined ? '' : ` · ${percent(value)} of ${what}`

function scalingEntry(summary: ResourceSummary): Omit<ResourceEntry, 'group'> {
  const range = summary.replicas
  if (!range) return {value: '—', unit: '', detail: 'ready replicas not recorded'}
  const per = summary.runs > 1 ? ' per execution' : ''
  if (summary.autoscaled) return {value: range.min === range.max ? whole(range.min) : `${whole(range.min)}–${whole(range.max)}`, unit: 'replicas', detail: `autoscaled · ${plural(range.events, 'readiness change')}${per}`}
  return {value: Math.round(range.start) === range.max ? whole(range.max) : `${whole(range.start)} → ${whole(range.max)}`, unit: 'replicas', detail: `initial → peak${range.events ? ` · ${plural(range.events, 'readiness change')}${per}` : ''}`}
}

function usageEntry(value: ResourceSummary['cpu'], unit: 'cores' | 'bytes', missing: string): Omit<ResourceEntry, 'group'> {
  if (!value) return {value: '—', unit: '', detail: missing}
  const shown = displayValue(value.mean, unit)
  return {value: shown.value, unit: shown.unit, detail: `peak ${displayValue(value.peak, unit).text}${share(value.limitShare, 'limit')}`, tone: value.limitShare !== undefined && value.limitShare >= 90 ? 'warning' : undefined}
}

function reservedEntry(value: Reservation | undefined, unit: 'cores' | 'bytes'): Omit<ResourceEntry, 'group'> {
  if (!value) return {value: '—', unit: '', detail: 'not recorded'}
  const shown = displayValue(value.mean, unit)
  return {value: shown.value, unit: shown.unit, detail: value.usedShare === undefined ? undefined : `${percent(value.usedShare)} used`}
}

export function resourceCards(groups: OverviewGroup[], summaries: ResourceSummary[] | undefined): ResourceCard[] {
  if (!groups.length || !summaries) return []
  const of = (group: OverviewGroup): ResourceSummary => summaries.find(item => item.groupId === group.id) ?? {groupId: group.id, runs: 0, autoscaled: false}
  // Nothing recorded at all (e.g. a load-only dataset): no resource row.
  if (!groups.some(group => {const item = of(group); return item.replicas || item.cpu || item.memory || item.restarts !== undefined})) return []
  const card = (id: ResourceId, title: string, entry: (summary: ResourceSummary) => Omit<ResourceEntry, 'group'>): ResourceCard => ({id, title, entries: groups.map(group => ({group, ...entry(of(group))}))})
  return [
    card('scaling', 'Ready replicas', scalingEntry),
    card('cpu', 'CPU usage', summary => usageEntry(summary.cpu, 'cores', 'CPU usage not recorded')),
    ...groups.some(group => of(group).cpuReserved) ? [card('cpu-reserved', 'Reserved CPU', summary => reservedEntry(summary.cpuReserved, 'cores'))] : [],
    card('memory', 'Memory', summary => usageEntry(summary.memory, 'bytes', 'memory not recorded')),
    ...groups.some(group => of(group).memoryReserved) ? [card('memory-reserved', 'Reserved memory', summary => reservedEntry(summary.memoryReserved, 'bytes'))] : [],
    card('restarts', 'Pod restarts', summary => summary.restarts === undefined ? {value: '—', unit: '', detail: 'restarts not recorded'} : {value: count(summary.restarts), unit: '', detail: summary.runs > 1 ? 'per execution' : '', tone: summary.restarts > 0 ? 'warning' : undefined})
  ]
}
