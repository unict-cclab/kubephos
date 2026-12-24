import {useId, useState, type FormEvent} from 'react'
import {ValidatedInput} from './ValidatedInput'
import {request} from '../api'
import type {Connection, ManagedResource, Session} from '../types'
import {useProvisioningSuggestions} from '../hooks/useProvisioningSuggestions'
import {Dialog} from './Dialog'
import {ErrorFeedback, useErrorState} from './ToastRegion'
import {NumericInput} from './NumericInput'
import {VMPlacementHeader, VMPlacementRow, chosenStorages} from './VMPlacementRow'
import {WizardForm, WizardReview, WizardStep} from './WizardForm'
import {FormTabs} from './FormTabs'
import {MemberPool, maxMultiClusterMembers, poolLabels, type MemberPoolValue} from './MultiClusterForm'

type SavedMember = {name: string; clusterId: number; podCIDR: string; serviceCIDR: string; connectionId?: string; templateId?: string; controlPlanes: number; controlPlaneCapacity: MemberPoolValue['capacity']; managementPool: MemberPoolValue; applicationPools: MemberPoolValue[]; machineNodes?: Record<string, string>; machineStorages?: Record<string, string>}
type Pools = {master: MemberPoolValue; management: MemberPoolValue; applications: MemberPoolValue[]}

const pool = (name: string, count: number, cores: number, memoryMiB: number, diskGiB: number): MemberPoolValue => ({name, count, labels: '', capacity: {cores, memoryMiB, diskGiB}})

// memberDefaults proposes the next free Cilium ID and the networks of the fleet
// convention: pods in 10.(63+id).0.0/16, services in 10.(127+id).0.0/16.
export function memberDefaults(environment: string, members: Pick<SavedMember, 'name' | 'clusterId'>[]) {
  const used = new Set(members.map(member => member.clusterId))
  let clusterId = 1
  while (used.has(clusterId)) clusterId++
  const suffix = String(clusterId).padStart(2, '0')
  const name = members.some(member => member.name === `${environment}-cluster-${suffix}`) ? `${environment}-member-${suffix}` : `${environment}-cluster-${suffix}`
  return {name, clusterId, podCIDR: `10.${63 + clusterId}.0.0/16`, serviceCIDR: `10.${127 + clusterId}.0.0/16`}
}

export function canAddClusterMember(resource: ManagedResource) {
  const members = Array.isArray(resource.spec.members) ? resource.spec.members.length : 0
  return resource.spec.mode === 'multi' && members < maxMultiClusterMembers
}

export function AddClusterMemberDialog({resource, session, connections, resources, onClose, onQueued}: {resource: ManagedResource; session: Session; connections: Connection[]; resources: ManagedResource[]; onClose: () => void; onQueued: () => void}) {
  const formId = useId()
  const members = (resource.spec.members ?? []) as unknown as SavedMember[]
  const defaults = memberDefaults(resource.name, members)
  const [name, setName] = useState(defaults.name)
  const [clusterId, setClusterId] = useState(defaults.clusterId)
  const [podCIDR, setPodCIDR] = useState(defaults.podCIDR)
  const [serviceCIDR, setServiceCIDR] = useState(defaults.serviceCIDR)
  const [connectionID, setConnectionID] = useState(String(resource.spec.connectionId ?? resource.connectionId ?? connections[0]?.id ?? ''))
  const [templateID, setTemplateID] = useState('')
  const [pools, setPools] = useState<Pools>({master: pool('control-plane', 1, 2, 4096, 20), management: pool('management', 1, 2, 6144, 40), applications: [pool('app', 1, 8, 12288, 40)]})
  const [machineNodes, setMachineNodes] = useState<Record<string, string>>({})
  const [machineStorages, setMachineStorages] = useState<Record<string, string>>({})
  const [source, setSource] = useState('')
  // The name, Cilium ID, networks, VM IDs and addresses stay those of the new cluster.
  const copyFrom = (memberName: string) => {
    setSource(memberName)
    const saved = members.find(item => item.name === memberName)
    if (!saved) return
    const copy = ({name, count, capacity, labels}: MemberPoolValue): MemberPoolValue => ({name, count, capacity: {...capacity}, labels: labels ?? {}})
    setConnectionID(saved.connectionId ?? connectionID)
    setTemplateID(saved.templateId ?? '')
    setPools({master: copy({name: 'control-plane', count: saved.controlPlanes, capacity: saved.controlPlaneCapacity, labels: ''}), management: copy(saved.managementPool), applications: saved.applicationPools.map(item => ({...item, ...copy(item)}))})
    const renamed = (values?: Record<string, string>) => Object.fromEntries(Object.entries(values ?? {}).map(([node, value]) => [node.replace(saved.name, name), value]))
    setMachineNodes(renamed(saved.machineNodes))
    setMachineStorages(renamed(saved.machineStorages))
  }
  // The VMs are named after the cluster: their placement follows a new name.
  const rename = (value: string) => {
    const renamed = (values: Record<string, string>) => Object.fromEntries(Object.entries(values).map(([node, item]) => [node.startsWith(`${name}-`) ? value + node.slice(name.length) : node, item]))
    setMachineNodes(renamed)
    setMachineStorages(renamed)
    setName(value)
  }
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const compatible = (item: ManagedResource) => item.status === 'ready' && item.connectionId === connectionID && item.workspaceId === resource.workspaceId
  const templates = resources.filter(item => item.kind === 'machine-template' && compatible(item))
  const template = templates.find(item => item.id === templateID) ?? templates[0]
  const harbor = resources.filter(item => item.kind === 'harbor' && compatible(item))
  const nfs = resources.filter(item => item.kind === 'nfs' && compatible(item))
  const all = [pools.master, pools.management, ...pools.applications]
  const count = all.reduce((total, item) => total + item.count, 0)
  const nodes = all.flatMap(item => Array.from({length: Math.min(12, item.count)}, (_, index) => `${name}-${item.name}-${index + 1}`))
  const defaultNode = String(template?.spec.node ?? '')
  const allocation = useProvisioningSuggestions(true, connectionID, template?.id ?? '', count)
  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault(); setError(''); setPending(true)
    try {
      const form = new FormData(event.currentTarget)
      await request(`/kubernetes-clusters/${resource.id}/members`, {method: 'POST', body: JSON.stringify({
        name, clusterId, podCIDR, serviceCIDR, connectionId: connectionID, templateId: template?.id, harborId: form.get('harborId'), nfsId: form.get('nfsId'),
        baseVMID: Number(form.get('baseVMID')), addressStart: form.get('addressStart'), prefixLength: Number(form.get('prefixLength')), gateway: form.get('gateway'), dnsServer: form.get('dnsServer'),
        controlPlanes: pools.master.count, controlPlaneCapacity: pools.master.capacity,
        managementPool: {...pools.management, labels: poolLabels(pools.management.labels)},
        applicationPools: pools.applications.map(item => ({...item, labels: poolLabels(item.labels)})),
        machineNodes: Object.fromEntries(nodes.map(node => [node, machineNodes[node] ?? defaultNode])),
        machineStorages: chosenStorages(nodes, machineStorages)
      })}, session.csrfToken)
      onQueued()
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not add the cluster.')} finally {setPending(false)}
  }
  return <Dialog open presentation="page" title={`Add cluster to ${resource.name}`} onClose={pending ? undefined : onClose} className="template-modal cluster-modal">
    <WizardForm id={formId} onSubmit={event => void submit(event)} onCancel={onClose} pending={pending} error={error} submitLabel="Add cluster" submitDisabled={!template || !harbor.length || !nfs.length || count > 12}>
      <WizardStep title="Cluster">
        <label className="field-short">Copy settings from<select value={source} onChange={event => copyFrom(event.target.value)}><option value="">None</option>{members.map(item => <option key={item.name} value={item.name}>{item.name}</option>)}</select></label>
        <label>Name<ValidatedInput value={name} onChange={event => rename(event.target.value)} pattern="[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?" maxLength={32} required /></label>
        <div className="field-row"><label>Proxmox connection<select value={connectionID} onChange={event => {setConnectionID(event.target.value); setTemplateID('')}} required>{connections.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
          <label>VM template<select value={template?.id ?? ''} onChange={event => setTemplateID(event.target.value)} required>{templates.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label></div>
        <div className="field-row"><label>Harbor registry<select name="harborId" required>{harbor.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label><label>NFS storage<select name="nfsId" required>{nfs.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label></div>
        {(!template || !harbor.length || !nfs.length) && <ErrorFeedback message="The selected Proxmox connection needs a ready VM template, Harbor registry and NFS storage in this workspace."/>}
        <p>The other clusters keep running: only the new cluster is created, then the Cilium mesh is connected again with all {members.length + 1} clusters.</p>
      </WizardStep>
      <WizardStep title="Network">
        <label className="field-short">First VM ID<input name="baseVMID" type="number" min={100} max={999999988} {...allocation.field('vmid')} required /></label>
        <div className="field-row field-row-address"><label>First node IP<input name="addressStart" {...allocation.field('address')} required /></label><label>Prefix length<input name="prefixLength" type="number" min={8} max={30} {...allocation.field('prefixLength', 24)} required /></label></div>
        <div className="field-row field-row-network"><label>Gateway<input name="gateway" {...allocation.field('gateway')} required /></label><label>DNS server<input name="dnsServer" {...allocation.field('dnsServer', '1.1.1.1')} required /></label></div>
        <div className="field-row field-row-cilium"><label>Cilium cluster ID<NumericInput value={clusterId} min={1} max={255} onValueChange={setClusterId} required /></label><label>Pod CIDR<input value={podCIDR} onChange={event => setPodCIDR(event.target.value)} required /></label><label>Service CIDR<input value={serviceCIDR} onChange={event => setServiceCIDR(event.target.value)} required /></label></div>
      </WizardStep>
      <WizardStep title="Pools">
        <FormTabs label={`${name} settings`} items={[
          {id: 'master', title: 'Master', content: <MemberPool clusterName={name} title="Master" value={pools.master} master onChange={master => setPools(current => ({...current, master}))} />},
          {id: 'management', title: 'Management', content: <MemberPool clusterName={name} title="Management" value={pools.management} onChange={management => setPools(current => ({...current, management}))} />},
          ...pools.applications.map((application, index) => ({id: `pool-${index}`, title: application.name || 'Pool', content: <MemberPool clusterName={name} title={application.name} value={application} editableName onChange={value => setPools(current => ({...current, applications: current.applications.map((item, position) => position === index ? value : item)}))} />}))
        ]} />
        {count > 12 && <ErrorFeedback message="Maximum: 12 nodes per cluster."/>}
      </WizardStep>
      <WizardStep title="VM placement">
        <div className="vm-placement-grid"><fieldset className="vm-placement-pool"><legend>{name}</legend><VMPlacementHeader />
          {nodes.map(node => <VMPlacementRow key={node} name={node} node={machineNodes[node] ?? defaultNode} storage={machineStorages[node] ?? ''} onNode={value => setMachineNodes(current => ({...current, [node]: value}))} onStorage={value => setMachineStorages(current => ({...current, [node]: value}))} />)}
        </fieldset></div>
      </WizardStep>
      <WizardStep title="Review"><WizardReview /></WizardStep>
    </WizardForm>
  </Dialog>
}
