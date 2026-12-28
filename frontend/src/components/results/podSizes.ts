import {epoch} from '../../datasetText'
import {workloadWindow, type LoadedDataset} from '../../resultsData'
import type {MetricSeries} from '../../types'
import {byWorkload, isInfrastructure} from './insights'
import type {ChartPoint} from './TimeChart'

// How one service scaled: its number of pods and the CPU request and limit of ONE pod.
export interface PodSizes {
  service: string
  pods: ChartPoint[]
  request: ChartPoint[]
  limit: ChartPoint[]
}

const podKey = (series: MetricSeries) => JSON.stringify([series.labels.cluster, series.labels.pod])

// At each instant, the size of the oldest running pod: a new pod still has the size of the
// deployment. Pods already there at the start are equally old, and the longest-lived goes
// first, so the line changes pod as little as possible.
function sizeOfOldest(requests: MetricSeries[], limits: MetricSeries[], start: number): Pick<PodSizes, 'request' | 'limit'> {
  const pods = requests.map(series => ({
    key: podKey(series), series, born: epoch(series.points[0].timestamp), last: epoch(series.points[series.points.length - 1].timestamp)
  })).sort((a, b) => a.born - b.born || b.last - a.last || (a.key < b.key ? -1 : 1))
  const oldest = new Map<number, {key: string; value: number}>()
  for (const {key, series} of pods) for (const point of series.points) {
    const at = epoch(point.timestamp)
    if (!oldest.has(at)) oldest.set(at, {key, value: point.value})
  }
  const limitOf = new Map(limits.map(series => [podKey(series), new Map(series.points.map(point => [epoch(point.timestamp), point.value]))]))
  const request: ChartPoint[] = []
  const limit: ChartPoint[] = []
  for (const [at, {key, value}] of [...oldest].sort((a, b) => a[0] - b[0])) {
    request.push({t: at - start, v: value})
    const most = limitOf.get(key)?.get(at)
    if (most !== undefined) limit.push({t: at - start, v: most})
  }
  return {request, limit}
}

function podCount(series: MetricSeries[], start: number): ChartPoint[] {
  const total = new Map<number, number>()
  for (const item of series) for (const point of item.points) {
    const at = epoch(point.timestamp)
    total.set(at, (total.get(at) ?? 0) + point.value)
  }
  return [...total].sort((a, b) => a[0] - b[0]).map(([at, v]) => ({t: at - start, v}))
}

// Every application service of a run, the one with the most pods first. The mesh is left
// out: it is not one of the services being scaled.
export function podSizes(item: LoadedDataset): PodSizes[] {
  const {start} = workloadWindow(item.dataset)
  const replicas = byWorkload(item, 'deployment.ready_replicas')
  const requests = byWorkload(item, 'cpu.request_cores')
  const limits = byWorkload(item, 'cpu.limit_cores')
  const most = (sizes: PodSizes) => sizes.pods.reduce((peak, point) => Math.max(peak, point.v), 0)
  return [...new Set([...replicas.keys(), ...requests.keys()])].filter(service => !isInfrastructure(service)).map(service => ({
    service,
    pods: podCount(replicas.get(service)?.series ?? [], start),
    ...sizeOfOldest(requests.get(service)?.series ?? [], limits.get(service)?.series ?? [], start)
  })).sort((a, b) => most(b) - most(a) || a.service.localeCompare(b.service))
}
