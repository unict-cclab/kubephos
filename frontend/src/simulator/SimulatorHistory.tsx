import {useState} from 'react'
import {ActionIcon} from '../components/ActionIcon'
import {formatDate} from '../lib'
import {compare, describeLoad, describePlace, simulationTitle, verdict, type Simulation} from './model'

const states = {running: 'Running', failed: 'Failed', stopped: 'Stopped', succeeded: 'No result'}

export function SimulatorHistory({items, limit, open, edit, rename, remove}: {
  items: Simulation[]; limit: number; open: (simulation: Simulation) => void
  edit: (simulation: Simulation, patch: {kept: boolean}) => void; rename: (simulation: Simulation) => void; remove: (simulations: Simulation[]) => void
}) {
  const [autoscaler, setAutoscaler] = useState('')
  const [keptOnly, setKeptOnly] = useState(false)
  const [picked, setPicked] = useState<string[]>([])
  const names = [...new Set(items.flatMap(item => item.settings.autoscalers.map(({name}) => name)))].sort()
  const listed = items.filter(item => (!keptOnly || item.kept) && (!names.includes(autoscaler) || item.settings.autoscalers.some(({name}) => name === autoscaler)))
  const deletable = listed.filter(item => item.status !== 'running')
  const selected = deletable.filter(item => picked.includes(item.id))
  if (!items.length) return <div className="performance-empty"><strong>No simulations yet</strong><p>Their results are saved here.</p></div>
  return <section className="simulator-history" aria-label="History">
    <div className="simulator-history-bar">
      <label className="simulator-check"><input type="checkbox" aria-label="Select all" checked={deletable.length > 0 && selected.length === deletable.length} disabled={!deletable.length} onChange={event => setPicked(event.target.checked ? deletable.map(item => item.id) : [])} /></label>
      {selected.length ? <><strong>{selected.length} selected</strong><button type="button" className="button secondary compact" onClick={() => remove(selected)}>Delete selected</button></> : <>
        <label><span className="visually-hidden">Autoscaler</span><select value={autoscaler} onChange={event => setAutoscaler(event.target.value)}><option value="">All autoscalers</option>{names.map(name => <option key={name}>{name}</option>)}</select></label>
        <label className="simulator-check"><input type="checkbox" checked={keptOnly} onChange={event => setKeptOnly(event.target.checked)} />Kept only</label></>}
    </div>
    {!listed.length && <p className="field-hint">No simulation matches the filters.</p>}
    <ul>{listed.map(item => {
      const title = simulationTitle(item)
      return <li key={item.id}>
        <label className="simulator-check"><input type="checkbox" aria-label={`Select ${title}`} checked={selected.includes(item)} disabled={item.status === 'running'} onChange={event => setPicked(ids => event.target.checked ? [...ids, item.id] : ids.filter(id => id !== item.id))} /></label>
        <button type="button" className="simulator-open" onClick={() => open(item)}>
          <strong>{title}</strong>
          <small>{[item.name && simulationTitle({...item, name: ''}), describePlace(item.settings), describeLoad(item.settings.load)].filter(Boolean).join(' · ')}</small>
          <small>{formatDate(item.startedAt)}{item.requestedBy && ` · ${item.requestedBy}`}</small>
        </button>
        <Outcomes simulation={item} />
        <div className="simulator-actions">
          <button type="button" className="icon-button simulator-keep" aria-pressed={item.kept} aria-label={`Keep ${title}`} title={item.kept ? 'Kept' : 'Keep'} onClick={() => edit(item, {kept: !item.kept})}><ActionIcon name="star" /></button>
          <button type="button" className="icon-button" aria-label={`Rename ${title}`} title="Rename" onClick={() => rename(item)}><ActionIcon name="edit" /></button>
          <button type="button" className="icon-button" aria-label={`Delete ${title}`} title="Delete" disabled={item.status === 'running'} onClick={() => remove([item])}><ActionIcon name="delete" /></button>
        </div>
      </li>
    })}</ul>
    <p className="field-hint">The latest {limit} are saved; older ones are deleted by themselves, unless you keep them with the star.</p>
  </section>
}

function Outcomes({simulation: {status, outcomes}}: {simulation: Simulation}) {
  const [hpa, ...tried] = outcomes ?? []
  if (!hpa) return <span className="simulator-outcome">{states[status]}</span>
  return <span className="simulator-outcomes">{tried.map(item => {
    const {outcome, title} = verdict(compare(item, hpa))
    return <span key={item.name} className={`simulator-outcome is-${outcome}`}>{tried.length > 1 && `${item.name}: `}{title}</span>
  })}</span>
}
