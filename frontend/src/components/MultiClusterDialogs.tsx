import {useId, useState, type FormEvent} from 'react'
import {request} from '../api'
import type {ManagedResource, Session} from '../types'
import {Dialog} from './Dialog'
import {NumericInput} from './NumericInput'
import {useErrorState} from './ToastRegion'
import {WizardForm, WizardStep} from './WizardForm'

type Link = {clusters: [string, string]; rttMilliseconds: number}
type Latency = {links: Link[]; crossConnectionRttMilliseconds?: number}
type DialogProps = {resource: ManagedResource; session: Session; onClose: () => void; onQueued: () => void}

export const memberNames = (resource: ManagedResource) => ((resource.spec.members ?? []) as {name: string}[]).map(member => member.name)

// pairKey names a pair of clusters in the order of the environment, whichever comes first.
const pairKey = (names: string[], first: string, second: string) => names.indexOf(first) < names.indexOf(second) ? `${first} ${second}` : `${second} ${first}`

// latencyValues keeps the text of each cell of the table, by pair.
export function latencyValues(names: string[], links: Link[]): Record<string, string> {
  return Object.fromEntries(links.filter(link => link.clusters.every(name => names.includes(name))).map(link => [pairKey(names, ...link.clusters), String(link.rttMilliseconds)]))
}

export function latencyLinks(names: string[], values: Record<string, string>): Link[] {
  return names.flatMap((first, index) => names.slice(index + 1).flatMap(second => {
    const value = values[pairKey(names, first, second)]?.trim()
    return value ? [{clusters: [first, second] as [string, string], rttMilliseconds: Number(value)}] : []
  }))
}

// parseLatency reads a pasted list, one pair and its milliseconds per line. Lines without a number are skipped.
export function parseLatency(text: string, names: string[]): Link[] {
  const links: Link[] = []
  text.split('\n').forEach((line, index) => {
    const [first, second, value, ...rest] = line.trim().split(/[\s,;]+/)
    if (!first) return
    const where = `Line ${index + 1}: `
    if (!second || rest.length) throw new Error(`${where}write two clusters and the milliseconds, for example ${names[0]} ${names[1]} 10.`)
    for (const name of [first, second]) if (!names.includes(name)) throw new Error(`${where}the environment has no cluster ${name}.`)
    if (first === second) throw new Error(`${where}write two different clusters.`)
    if (links.some(link => link.clusters.includes(first) && link.clusters.includes(second))) throw new Error(`${where}${first} and ${second} are already above.`)
    if (value === undefined) return
    const rttMilliseconds = Number(value)
    if (!Number.isFinite(rttMilliseconds) || rttMilliseconds < 0 || rttMilliseconds > 10000) throw new Error(`${where}the round trip time must be between 0 and 10000 ms.`)
    links.push({clusters: [first, second], rttMilliseconds})
  })
  return links
}

export function MeshLatencyDialog({resource, session, onClose, onQueued}: DialogProps) {
  const formId = useId()
  const names = memberNames(resource)
  const saved = (resource.spec.latency ?? {links: []}) as Latency
  const [values, setValues] = useState(() => latencyValues(names, saved.links ?? []))
  const [pasted, setPasted] = useState('')
  const [filled, setFilled] = useState('')
  const [base, setBase] = useState(saved.crossConnectionRttMilliseconds ?? 0)
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const connections = new Set(((resource.spec.members ?? []) as {connectionId?: string}[]).map(member => member.connectionId))
  const submit = async (event: FormEvent) => {
    event.preventDefault(); setPending(true); setError('')
    try {
      await request(`/kubernetes-clusters/${resource.id}/latency`, {method: 'PUT', body: JSON.stringify({links: latencyLinks(names, values), crossConnectionRttMilliseconds: base})}, session.csrfToken)
      onQueued()
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not change the latency.')} finally {setPending(false)}
  }
  const fill = () => {
    setError(''); setFilled('')
    try {
      const links = parseLatency(pasted, names)
      if (!links.length) throw new Error('The list has no pair with its milliseconds.')
      setValues(current => ({...current, ...latencyValues(names, links)}))
      setFilled(`${links.length} ${links.length === 1 ? 'pair' : 'pairs'} filled in the table.`); setPasted('')
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not read the list.')}
  }
  return <Dialog open presentation="page" title="Latency between clusters" onClose={pending ? undefined : onClose} className="cluster-maintenance-modal"><WizardForm id={formId} onSubmit={event => void submit(event)} onCancel={onClose} pending={pending} error={error} submitLabel="Apply latency">
    <WizardStep title="Latency">
      <p>Milliseconds for a round trip between the pods of two clusters. Leave a cell empty to keep the real network. The Kubernetes API, monitoring and SSH are never delayed.</p>
      <div className="latency-table"><table aria-label="Round trip time between clusters (ms)">
        <thead><tr><td />{names.slice(1).map(name => <th scope="col" key={name}>{name}</th>)}</tr></thead>
        <tbody>{names.slice(0, -1).map((first, row) => <tr key={first}><th scope="row">{first}</th>{names.slice(1).map((second, column) => {
          if (column < row) return <td key={second} />
          const key = pairKey(names, first, second)
          return <td key={second}><input type="number" min={0} max={10000} step="any" aria-label={`${first} – ${second} (ms)`} value={values[key] ?? ''} onChange={event => {setFilled(''); setValues(current => ({...current, [key]: event.target.value}))}} /></td>
        })}</tr>)}</tbody>
      </table></div>
      <details className="schema-advanced"><summary>Paste a list</summary>
        <label>One pair per line, then its milliseconds<textarea aria-label="List of latencies" rows={6} value={pasted} onChange={event => setPasted(event.target.value)} placeholder={`${names[0]} ${names[1]} 10`} spellCheck={false} /></label>
        <button type="button" className="button secondary compact" disabled={!pasted.trim()} onClick={fill}>Fill the table</button>
      </details>
      {filled && <p role="status">{filled}</p>}
      {connections.size > 1 && <label>Real round trip time between Proxmox connections (ms)<NumericInput value={base} min={0} max={1000} step="any" onValueChange={setBase} required /><small>Subtracted from the pairs on different connections, so that the total is what you wrote.</small></label>}
    </WizardStep>
  </WizardForm></Dialog>
}

export function RemoveClusterDialog({resource, session, onClose, onQueued}: DialogProps) {
  const formId = useId()
  const names = memberNames(resource)
  const [name, setName] = useState('')
  const [confirmed, setConfirmed] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const submit = async (event: FormEvent) => {
    event.preventDefault(); setPending(true); setError('')
    try {
      await request(`/kubernetes-clusters/${resource.id}/members/${encodeURIComponent(name)}`, {method: 'DELETE'}, session.csrfToken)
      onQueued()
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not remove the cluster.')} finally {setPending(false)}
  }
  return <Dialog open presentation="page" title={`Remove a cluster from ${resource.name}`} onClose={pending ? undefined : onClose} className="cluster-maintenance-modal"><WizardForm id={formId} onSubmit={event => void submit(event)} onCancel={onClose} pending={pending} error={error} submitLabel="Remove cluster" submitDisabled={!name || !confirmed}>
    <WizardStep title="Cluster">
      <label className="field-short">Cluster<select value={name} onChange={event => {setName(event.target.value); setConfirmed(false)}} required><option value="">Select a cluster</option>{names.map(item => <option key={item} value={item}>{item}</option>)}</select></label>
      <p>Its VMs and their data are deleted. The other clusters keep their VMs and applications; the mesh disconnects everywhere, then connects again without it.</p>
      {name && <label className="checkbox-field"><input type="checkbox" checked={confirmed} onChange={event => setConfirmed(event.target.checked)} required disabled={pending} /><span>Delete {name} and its data</span></label>}
    </WizardStep>
  </WizardForm></Dialog>
}
