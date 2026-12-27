import {useMemo, useState} from 'react'
import type {LoadedDataset} from '../../resultsData'
import {AskAngelo} from '../../assistant/AskAngelo'
import {useService, type Interval} from './interval'
import type {OverviewGroup} from './overview'
import {podSizes} from './podSizes'
import {LegendKey, TimeChart, type ChartPanel, type ChartPoint} from './TimeChart'

// One execution of a variant.
export interface PodRun {group: string; label: string; item: LoadedDataset}

// Horizontal and vertical scaling of one service, on one time axis: how many pods, and the
// CPU request and limit of each. One execution at a time, never an average.
export function PodSizesChart({runs, groups, interval}: {runs: PodRun[]; groups: OverviewGroup[]; interval?: Interval}) {
  const [group, setGroup] = useState<string>()
  const [run, setRun] = useState<string>()
  const [service, setService] = useService()
  const variant = groups.find(item => item.id === group) ?? groups[0]
  const executions = runs.filter(item => item.group === variant?.id)
  const shown = executions.find(item => item.item.artifact.id === run) ?? executions[0]
  const services = useMemo(() => shown ? podSizes(shown.item) : [], [shown?.item])
  const current = services.find(item => item.service === service) ?? services[0]
  const inside = (points: ChartPoint[]) => interval ? points.filter(point => point.t >= interval.from && point.t <= interval.to) : points
  // One scale for every service, so that their sizes compare. Logarithmic, because a limit is
  // often twenty times the request, whose changes would be flat on a plain scale.
  const scale = useMemo(() => {
    let [min, max] = [Infinity, 0]
    for (const item of services) for (const {v} of [...inside(item.request), ...inside(item.limit)]) if (v > 0) [min, max] = [Math.min(min, v), Math.max(max, v)]
    return max ? {min, max} : undefined
  }, [services, interval])
  if (!current) return null
  const color = 'var(--chart-1)'
  const step = shown.item.dataset.spec.stepSeconds * 1000 || undefined
  const panels: ChartPanel[] = [
    {id: 'pods', title: 'Pods', unit: 'replicas', series: [{id: 'pods', label: 'pods', color, step, points: inside(current.pods)}]},
    {id: 'cpu', title: 'CPU per pod (mCPU, log scale)', unit: 'millicores', log: scale, series: [
      {id: 'request', label: 'request', color, step, points: inside(current.request)},
      {id: 'limit', label: 'limit', color, step, dashed: true, points: inside(current.limit)}
    ].filter(series => series.points.length)}
  ]
  const title = scale ? 'Pods and CPU per pod' : 'Pods'
  return <section className="report-figure" id="results-pods" aria-labelledby="results-pods-title">
    <header className="report-head">
      <div className="report-title"><h3 id="results-pods-title">{title}</h3><AskAngelo question={`How did ${current.service} scale, and did it have enough CPU?`} /></div>
      {groups.length > 1 && <div className="variant-tabs" role="group" aria-label="Variant">{groups.map(item => <button key={item.id} type="button" aria-pressed={item.id === variant.id} onClick={() => setGroup(item.id)}><LegendKey color={item.color} />{item.label}</button>)}</div>}
      {executions.length > 1 && <div className="variant-tabs" role="group" aria-label="Execution">{executions.map(item => <button key={item.item.artifact.id} type="button" aria-pressed={item === shown} onClick={() => setRun(item.item.artifact.id)}>{item.label}</button>)}</div>}
      <div className="variant-tabs" role="group" aria-label="Service">{services.map(item => <button key={item.service} type="button" aria-pressed={item === current} onClick={() => setService(item.service)}>{item.service}</button>)}</div>
    </header>
    <TimeChart panels={panels} range={interval} ariaLabel={`${title} of ${current.service}`} />
  </section>
}
