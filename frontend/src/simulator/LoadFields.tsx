import {NumberField} from './NumberField'
import {describeLoad, maxRPS, shapes, type Load} from './model'

function LoadShape({draw}: {draw: (x: number) => number}) {
  const points = Array.from({length: 121}, (_, index) => `${(index * .8).toFixed(1)},${(26 - 22 * draw(index / 120)).toFixed(1)}`)
  return <svg viewBox="0 0 96 28" preserveAspectRatio="none" aria-hidden="true"><polyline points={points.join(' ')} vectorEffect="non-scaling-stroke" /></svg>
}

export function LoadFields({load, change}: {load: Load; change: (patch: Partial<Load>) => void}) {
  const {low, high, period, spike} = load
  const shape = shapes.find(item => item.id === load.shape)!
  return <>
    <div className="simulator-loads">{shapes.map(item => <label key={item.id}>
      <input className="visually-hidden" type="radio" name="load" checked={load.shape === item.id} onChange={() => change({shape: item.id})} />
      <LoadShape draw={item.draw} /><span>{item.name}</span>
    </label>)}</div>
    <div className="simulator-fields">
      {load.shape !== 'steady' && <NumberField label="Lowest (req/s)" value={low} min={1} max={high} change={value => change({low: value})} />}
      <NumberField label={load.shape === 'steady' ? 'Load (req/s)' : 'Highest (req/s)'} value={high} min={load.shape === 'steady' ? 1 : low} max={maxRPS} change={value => change({high: value})} />
      {shape.period && <NumberField label="Period (minutes)" value={period} min={2} max={600} change={value => change({period: value})} />}
      {load.shape === 'spikes' && <NumberField label="Spike (minutes)" value={spike} min={1} max={period} change={value => change({spike: value})} />}
    </div>
    <p className="field-hint">{describeLoad(load)}.</p>
  </>
}
