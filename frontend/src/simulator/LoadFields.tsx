import {TimeChart} from '../components/results/TimeChart'
import '../components/results/results.css'
import {NumberField} from './NumberField'
import {describeLoad, maxPeriod, maxRPS, rateAt, shapes, validLoad, type Load} from './model'

function LoadShape({shape}: {shape: string}) {
  // Three periods; those of the mixed load are of different shapes.
  const at = (minute: number) => rateAt({shape: shape === 'mixed' ? shapes[Math.floor(minute / 10) % 3].id : shape, low: 3, high: 25, period: 10, spike: 2.5}, minute)
  const points = Array.from({length: 121}, (_, index) => `${(index * .8).toFixed(1)},${(28 - at(index / 4)).toFixed(1)}`)
  return <svg viewBox="0 0 96 28" preserveAspectRatio="none" aria-hidden="true"><polyline points={points.join(' ')} vectorEffect="non-scaling-stroke" /></svg>
}

export function LoadFields({load, hours, change}: {load: Load; hours: number; change: (patch: Partial<Load>) => void}) {
  const {low, high, period, spike} = load
  const steady = load.shape === 'steady'
  return <>
    <div className="simulator-loads">{shapes.map(item => <label key={item.id}>
      <input className="visually-hidden" type="radio" name="load" checked={load.shape === item.id} onChange={() => change({shape: item.id})} />
      <LoadShape shape={item.id} /><span>{item.name}</span>
    </label>)}</div>
    <div className="simulator-fields">
      {!steady && <NumberField label="Lowest (req/s)" value={low} min={1} max={high} change={value => change({low: value})} />}
      <NumberField label={steady ? 'Load (req/s)' : 'Highest (req/s)'} value={high} min={steady ? 1 : low} max={maxRPS} change={value => change({high: value})} />
      {!steady && <NumberField label="Repeats every (minutes)" value={period} min={2} max={maxPeriod} change={value => change({period: value})} />}
      {load.shape === 'spikes' && <NumberField label="Spike lasts (minutes)" value={spike} min={1} max={period} change={value => change({spike: value})} />}
    </div>
    {hours >= 24 && !steady && period < maxPeriod && <p className="field-hint">For a daily cycle, repeat every {maxPeriod} minutes.</p>}
    {validLoad(load) && <div className="results-page simulator-load-preview">
      <TimeChart ariaLabel="Load over time" axisLabel={`${describeLoad(load)}.${hours > 24 ? ' The first day.' : ''}`} panels={[{id: 'load', title: 'Requests per second', unit: 'requests_per_second',
        series: [{id: 'load', label: 'Load', color: 'var(--chart-1)', points: Array.from({length: 60 * Math.min(hours, 24) + 1}, (_, minute) => ({t: minute * 60_000, v: rateAt(load, minute)}))}]}]} />
    </div>}
  </>
}
