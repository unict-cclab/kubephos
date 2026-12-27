import type {TimeSeriesDataset} from './types'

// A run repeats the same few hundred instants in every series, hundreds of thousands of
// times over: each text is read once.
const instants = new Map<string, number>()
const rememberedInstants = 50_000

export function epoch(timestamp: string): number {
  let value = instants.get(timestamp)
  if (value === undefined) {
    if (instants.size >= rememberedInstants) instants.clear()
    value = Date.parse(timestamp)
    instants.set(timestamp, value)
  }
  return value
}

// Keeps one copy of the instants and pods a downloaded dataset repeats. Nothing changes for
// its readers: only the memory it takes.
export function shareRepeated(dataset: TimeSeriesDataset) {
  const texts = new Map<string, string>()
  const shared = (text: string) => {
    const known = texts.get(text)
    if (known !== undefined) return known
    texts.set(text, text)
    return text
  }
  for (const series of dataset.spec.series) for (const point of series.points) point.timestamp = shared(point.timestamp)
  type Pod = NonNullable<TimeSeriesDataset['spec']['placement']>['snapshots'][number]['pods'][number]
  const pods = new Map<string, Pod>()
  for (const snapshot of dataset.spec.placement?.snapshots ?? []) snapshot.pods = snapshot.pods?.map(pod => {
    const key = JSON.stringify(pod)
    const known = pods.get(key)
    if (!known) pods.set(key, pod)
    return known ?? pod
  })
}
