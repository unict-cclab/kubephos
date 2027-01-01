import {ExplainedError} from '../errors/ExplainedError'
import {useCallback, useEffect, useState} from 'react'
import {request} from '../api'
import type {Application} from '../types'
import {applicationTotals, cores, gibibytes, isApplicationNode, share, type Capacity, type CapacityApplication, type CapacityNode, type Resources} from './performance'

type Unit = {key: keyof Resources; label: string; format: (value: number) => string; unit: string}
const units: Unit[] = [{key: 'cpu', label: 'CPU', format: cores, unit: 'cores'}, {key: 'memory', label: 'Memory', format: gibibytes, unit: 'GiB'}]

// One resource: what running pods request, what the application would take, and the rest free.
function UsageBar({unit, total, requested, application = 0}: {unit: Unit; total: number; requested: number; application?: number}) {
  const free = total - requested - application
  const segments = [
    {name: 'requested', value: requested, label: `Running pods: ${unit.format(requested)} ${unit.unit}`},
    {name: 'application', value: application, label: `Application: ${unit.format(application)} ${unit.unit}`},
  ].filter(segment => segment.value > 0)
  return <div className="usage-bar" role="img" aria-label={`${unit.label}: ${unit.format(free)} of ${unit.format(total)} ${unit.unit} free`}>
    {segments.map(segment => <span key={segment.name} className={`usage-${segment.name}`} style={{width: `${share(segment.value, total)}%`}} title={segment.label} />)}
  </div>
}

function NodeRow({node, after}: {node: CapacityNode; after?: Resources}) {
  return <li className="capacity-node">
    <div className="capacity-node-name"><strong>{node.name}</strong><span>{node.pods} pods</span></div>
    {units.map(unit => {
      const free = (after ?? node.free)[unit.key]
      return <div key={unit.key} className="capacity-node-resource">
        <span>{unit.label}</span>
        <UsageBar unit={unit} total={node.allocatable[unit.key]} requested={node.requested[unit.key]} application={after ? node.free[unit.key] - after[unit.key] : 0} />
        <strong className={free < 0 ? 'capacity-over' : undefined}>{unit.format(free)}<small> / {unit.format(node.allocatable[unit.key])} {unit.unit}</small></strong>
      </div>
    })}
  </li>
}

function Verdict({application: {placement}}: {application: CapacityApplication}) {
  if (placement.fits) {
    const copies = placement.copies >= 100 ? '100+' : String(placement.copies)
    return <div className="capacity-verdict capacity-fits" role="status">
      <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5" /></svg>
      <div><strong>Fits {copies}×</strong><p>{placement.pods} pods · {cores(placement.requested.cpu)} cores · {gibibytes(placement.requested.memory)} GiB</p></div>
    </div>
  }
  const unplaced = placement.unplaced ?? []
  const names = [...new Set(unplaced.map(workload => `${workload.kind} ${workload.name}`))]
  return <div className="capacity-verdict capacity-short" role="alert">
    <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M7 7l10 10M17 7L7 17" /></svg>
    <div><strong>Does not fit</strong><p>{unplaced.length} of {placement.pods} pods without room{names.length > 0 && `: ${names.slice(0, 3).join(', ')}${names.length > 3 ? '…' : ''}`}</p></div>
  </div>
}

// What the application nodes of a cluster have left for new pods, and whether an application fits.
export function CapacityPanel({clusterId}: {clusterId: string}) {
  const [capacity, setCapacity] = useState<Capacity>()
  const [applications, setApplications] = useState<Application[]>([])
  const [application, setApplication] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const load = useCallback(async (signal?: AbortSignal) => {
    setLoading(true)
    try {
      const query = application ? `?application=${encodeURIComponent(application)}` : ''
      setCapacity(await request<Capacity>(`/kubernetes-clusters/${clusterId}/capacity${query}`, {}, undefined, signal))
      setError('')
    } catch (failure) {
      if (!signal?.aborted) setError(failure instanceof Error ? failure.message : 'Could not read the capacity of the cluster.')
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [clusterId, application])
  useEffect(() => {
    const controller = new AbortController()
    void load(controller.signal)
    return () => controller.abort()
  }, [load])
  useEffect(() => {
    const controller = new AbortController()
    request<{items: Application[]}>('/catalog/applications', {}, undefined, controller.signal).then(value => setApplications(value.items)).catch(() => undefined)
    return () => controller.abort()
  }, [])
  const nodes = capacity?.nodes.filter(isApplicationNode) ?? []
  const totals = applicationTotals(capacity?.nodes ?? [])
  const placement = capacity?.application?.placement
  return <section className="performance-card" aria-labelledby={`capacity-${clusterId}`}>
    <header className="performance-card-header">
      <h3 id={`capacity-${clusterId}`}>Capacity</h3>
      <button type="button" className="button secondary compact" onClick={() => void load()} disabled={loading}>Refresh</button>
    </header>
    {error && <div className="performance-error" role="alert"><ExplainedError message={error} /></div>}
    {capacity && <>
      <div className="capacity-overview">{units.map(unit => {
        const planned = placement?.fits ? placement.requested[unit.key] : 0
        return <div key={unit.key} className="capacity-total">
          <span>{unit.label} free</span>
          <strong>{unit.format(totals.allocatable[unit.key] - totals.requested[unit.key] - planned)}<small>of {unit.format(totals.allocatable[unit.key])} {unit.unit}</small></strong>
          <UsageBar unit={unit} total={totals.allocatable[unit.key]} requested={totals.requested[unit.key]} application={planned} />
        </div>
      })}
        <label className="capacity-application">Application
          <select value={application} onChange={event => setApplication(event.target.value)}>
            <option value="">None</option>
            {applications.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
          </select>
        </label>
      </div>
      {capacity.application && <Verdict application={capacity.application} />}
      <div className="capacity-legend" aria-hidden="true"><span><i className="usage-requested" />Running pods</span>{placement?.fits && <span><i className="usage-application" />Application</span>}<span><i className="usage-free" />Free</span></div>
      {nodes.length ? <ul className="capacity-nodes" aria-label="Application nodes">{nodes.map(node => <NodeRow key={node.name} node={node} after={placement?.fits ? placement.after[node.name] : undefined} />)}</ul>
        : <p className="performance-empty">No ready application node.</p>}
    </>}
    {!capacity && !error && <p className="performance-loading">Loading…</p>}
  </section>
}
