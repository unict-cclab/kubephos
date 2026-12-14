import {useEffect, useRef, useState, type FormEvent} from 'react'
import {request} from '../api'
import type {Connection, ManagedResource} from '../types'
import {Dialog} from '../components/Dialog'
import {WizardForm, WizardReview, WizardStep} from '../components/WizardForm'
import {ValidatedInput} from '../components/ValidatedInput'
import {NumericInput} from '../components/NumericInput'
import {useErrorState} from '../components/ToastRegion'
import {useProvisioningSuggestions} from '../hooks/useProvisioningSuggestions'
import {gib, gigabytes, settingsPath, type Assessment, type AssistantState, type Capacity, type Size} from './settings'

type Node = {name: string; online: boolean; cores?: number; memoryMiB?: number; freeMemoryMiB?: number}
const fitLabel = {recommended: 'Runs well', slow: 'Runs slowly', unavailable: 'Does not fit'}

// The guided creation of Angelo's AI server: where it runs, how large it is, which model
// it serves (suggested from its CPU, memory and disk), and its network address.
export function ServerDialog({connections, templates, csrfToken, close, onCreated}: {connections: Connection[]; templates: ManagedResource[]; csrfToken?: string; close: () => void; onCreated: (state: AssistantState) => void}) {
  const [connectionID, setConnectionID] = useState(connections[0]?.id ?? '')
  const ready = templates.filter(item => item.kind === 'machine-template' && item.status === 'ready' && item.connectionId === connectionID)
  const [templateID, setTemplateID] = useState('')
  const template = ready.find(item => item.id === templateID) ?? ready[0]
  const nodes = useNodes(connectionID)
  const [nodeName, setNodeName] = useState('')
  const node = nodes.find(item => item.name === nodeName && item.online) ?? nodes.find(item => item.online)
  const [sizes, setSizes] = useState<Size[]>([])
  const [sizeID, setSizeID] = useState('medium')
  const [custom, setCustom] = useState<Capacity>({cores: 8, memoryMiB: 16384, diskGiB: 48})
  const capacity = sizes.find(size => size.id === sizeID)?.capacity ?? custom
  const assessments = useAssessments(capacity, setSizes)
  const [model, setModel] = useState('')
  const chosen = useRef(false)
  const allocation = useProvisioningSuggestions(true, connectionID, template?.id ?? '')
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const minimumDisk = Number(template?.spec.diskGiB ?? 0)

  // A machine larger than the chosen Proxmox server's cores or free memory cannot start, so
  // no model is offered for it.
  const tooLarge = (size: Capacity) => node?.cores !== undefined && node.freeMemoryMiB !== undefined && (size.cores > node.cores || size.memoryMiB > node.freeMemoryMiB)
  const machineFits = !tooLarge(capacity)

  // Follow the recommendation as the machine changes, unless the administrator picked a
  // model that still runs on it.
  useEffect(() => {
    if (!machineFits) {
      chosen.current = false
      setModel('')
      return
    }
    const current = assessments.find(item => item.model.id === model)
    if (chosen.current && current && current.fit !== 'unavailable') return
    chosen.current = false
    setModel(assessments.find(item => item.recommended)?.model.id ?? '')
  }, [assessments, machineFits])

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    const values = new FormData(event.currentTarget)
    if (!machineFits || !model) {
      setError(machineFits ? 'Choose a model that fits the machine.' : `The machine is too large for ${node?.name}. Choose a smaller size.`)
      return
    }
    setPending(true); setError('')
    try {
      onCreated(await request<AssistantState>(`${settingsPath}/server`, {method: 'POST', body: JSON.stringify({
        workspaceId: template?.workspaceId, connectionId: connectionID, templateId: template?.id, node: node?.name,
        name: values.get('name'), vmid: Number(values.get('vmid')), address: values.get('address'), prefixLength: Number(values.get('prefixLength')),
        gateway: values.get('gateway'), dnsServer: values.get('dnsServer'), ...capacity, model,
      })}, csrfToken))
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'The AI server could not be created.')
    } finally {
      setPending(false)
    }
  }

  return <Dialog open title="Create an AI server" onClose={pending ? undefined : close} className="template-modal" presentation="page">
    <WizardForm onSubmit={event => void submit(event)} onCancel={close} pending={pending} error={error} submitLabel="Create server" submitDisabled={!template || !node || !model}>
      <WizardStep title="Placement">
        <div className="field-row">
          <label>Name<ValidatedInput aria-label="Name" name="name" defaultValue="angelo-ai" pattern="[a-z0-9][a-z0-9-]{0,31}" maxLength={32} required /></label>
          <label>Proxmox connection<select value={connectionID} onChange={event => setConnectionID(event.target.value)} required>{connections.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
        </div>
        <label>VM template<select value={template?.id ?? ''} onChange={event => setTemplateID(event.target.value)} required>{ready.length ? ready.map(item => <option key={item.id} value={item.id}>{item.name}</option>) : <option value="">No ready VM template</option>}</select></label>
        <fieldset className="assistant-choices">
          <legend>Proxmox server</legend>
          {nodes.map(item => <label key={item.name} className="assistant-choice">
            <input type="radio" name="node" value={item.name} checked={node?.name === item.name} disabled={!item.online} onChange={() => setNodeName(item.name)} />
            <strong>{item.name}</strong>
            <span>{!item.online ? 'Offline' : item.cores ? `${item.cores} cores · ${gib(item.freeMemoryMiB ?? 0)} free of ${gib(item.memoryMiB ?? 0)}` : 'Online'}</span>
            {item.online && item.memoryMiB ? <meter min={0} max={item.memoryMiB} value={item.memoryMiB - (item.freeMemoryMiB ?? 0)} aria-label={`${item.name} memory in use`} /> : null}
          </label>)}
          {!nodes.length && <p className="muted">Loading Proxmox servers…</p>}
        </fieldset>
      </WizardStep>

      <WizardStep title="Size">
        <fieldset className="assistant-choices">
          <legend>Machine size</legend>
          {sizes.map(size => <label key={size.id} className="assistant-choice">
            <input type="radio" name="size" value={size.id} checked={sizeID === size.id} disabled={tooLarge(size.capacity)} onChange={() => setSizeID(size.id)} />
            <strong>{size.name}</strong>
            <span>{size.capacity.cores} cores · {gib(size.capacity.memoryMiB)} · {size.capacity.diskGiB} GiB disk</span>
            {tooLarge(size.capacity) && <small>Too large for {node?.name}</small>}
          </label>)}
          <label className="assistant-choice">
            <input type="radio" name="size" value="custom" checked={sizeID === 'custom'} onChange={() => setSizeID('custom')} />
            <strong>Custom</strong><span>Choose CPU, memory and disk</span>
          </label>
        </fieldset>
        {sizeID === 'custom' && <div className="capacity-grid">
          <label>CPU (cores)<NumericInput aria-label="CPU (cores)" min={1} max={node?.cores ?? 64} value={custom.cores} onValueChange={cores => setCustom({...custom, cores})} required /></label>
          <label>Memory (MiB)<NumericInput aria-label="Memory (MiB)" min={2048} max={131072} step={1024} value={custom.memoryMiB} onValueChange={memoryMiB => setCustom({...custom, memoryMiB})} required /></label>
          <label>Disk (GiB)<NumericInput aria-label="Disk (GiB)" min={Math.max(28, minimumDisk)} max={2048} value={custom.diskGiB} onValueChange={diskGiB => setCustom({...custom, diskGiB})} required /></label>
        </div>}
        {!machineFits && node && <p className="assistant-warning" role="status">Too large for {node.name}: it has {node.cores} cores and {gib(node.freeMemoryMiB ?? 0)} of free memory.</p>}
      </WizardStep>

      <WizardStep title="Model">
        <fieldset className="assistant-choices assistant-models">
          <legend>Model for a machine with {capacity.cores} cores, {gib(capacity.memoryMiB)} and {capacity.diskGiB} GiB of disk</legend>
          {assessments.map(({model: item, fit: machineFit, reasons, recommended}) => {
            const fit = machineFits ? machineFit : 'unavailable'
            const why = machineFits ? reasons ?? [] : [`The machine is too large for ${node?.name}.`]
            return <label key={item.id} className="assistant-choice" data-fit={fit}>
              <input type="radio" name="model" value={item.id} checked={model === item.id} disabled={fit === 'unavailable'} onChange={() => {chosen.current = true; setModel(item.id)}} />
              <strong>{item.name}{recommended && machineFits && <em className="assistant-badge">Suggested</em>}</strong>
              <span>{item.description} {gigabytes(item.sizeBytes)} download.</span>
              <small data-fit={fit}>{fitLabel[fit]}{why.length ? `: ${why.join(' ')}` : ''}</small>
            </label>
          })}
        </fieldset>
      </WizardStep>

      <WizardStep title="Network">
        <label className="field-short">Proxmox VM ID<ValidatedInput aria-label="Proxmox VM ID" name="vmid" {...allocation.field('vmid')} type="number" min={100} max={999999999} required /></label>
        <div className="field-row field-row-address"><label>IP address<ValidatedInput aria-label="IP address" name="address" {...allocation.field('address')} placeholder="192.168.1.130" required /></label><label>Prefix length<ValidatedInput aria-label="Prefix length" name="prefixLength" {...allocation.field('prefixLength', 24)} type="number" min={8} max={30} required /></label></div>
        <div className="field-row field-row-network"><label>Gateway<ValidatedInput aria-label="Gateway" name="gateway" {...allocation.field('gateway')} placeholder="192.168.1.1" required /></label><label>DNS server<ValidatedInput aria-label="DNS server" name="dnsServer" {...allocation.field('dnsServer', '1.1.1.1')} required /></label></div>
        <p className="muted">Only KubePhos will be able to reach the AI server, over TLS and with its own API key.</p>
      </WizardStep>

      <WizardStep title="Review"><WizardReview /></WizardStep>
    </WizardForm>
  </Dialog>
}

// The Proxmox servers of a connection, with their capacity.
function useNodes(connectionID: string): Node[] {
  const [nodes, setNodes] = useState<Node[]>([])
  useEffect(() => {
    setNodes([])
    if (!connectionID) return
    const controller = new AbortController()
    request<{items: Node[]}>(`/connections/${encodeURIComponent(connectionID)}/nodes`, {}, undefined, controller.signal).then(result => setNodes(result.items)).catch(() => {})
    return () => controller.abort()
  }, [connectionID])
  return nodes
}

// The catalog models rated for a machine, from KubePhos, which owns the rules.
function useAssessments(capacity: Capacity, onSizes: (sizes: Size[]) => void): Assessment[] {
  const [assessments, setAssessments] = useState<Assessment[]>([])
  const {cores, memoryMiB, diskGiB} = capacity
  useEffect(() => {
    const controller = new AbortController()
    const query = new URLSearchParams({cores: String(cores), memoryMiB: String(memoryMiB), diskGiB: String(diskGiB)})
    request<{sizes: Size[]; assessments: Assessment[]}>(`${settingsPath}/catalog?${query}`, {}, undefined, controller.signal).then(result => {onSizes(result.sizes); setAssessments(result.assessments)}).catch(() => {})
    return () => controller.abort()
  }, [cores, memoryMiB, diskGiB])
  return assessments
}
