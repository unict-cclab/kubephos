import {ActionIcon} from './ActionIcon'
import {ErrorFeedback} from './ToastRegion'
import {ValidatedInput} from './ValidatedInput'
import {ClusterGeneralReadout,ClusterPoolsReadout,PoolPropertiesReadout} from './ClusterReadout'
import {WizardForm,WizardStep} from './WizardForm'
import {FormTabs} from './FormTabs'
import {PoolPlacementFields} from './PlacementFields'
import {ClusterPlacementFields, NewVMAllocationFields, PoolCapacityFields, RemovedNodesConfirmation, TopologyChangeCounts, topologyBody, topologyChange, type ClusterSpec, type NewAllocation, type Pool} from './ClusterTopologyFields'
import {MeshLatencyDialog, RemoveClusterDialog, memberNames} from './MultiClusterDialogs'
import {useErrorState} from './ToastRegion'
import {useCallback, useEffect, useId, useRef, useState} from 'react'
import {request} from '../api'
import type {Connection, ManagedResource, PipelineRun, Session} from '../types'
import {Dialog} from './Dialog'
import {ClusterComponentsFields} from './ClusterComponentsFields'
import {AddClusterMemberDialog, canAddClusterMember} from './AddClusterMemberDialog'
import {useDeleteConfirmation} from './ConfirmationDialog'

// A failed addition of one cluster is undone by discarding that cluster; the
// regular Retry would recreate every cluster of the environment.
export function failedMemberAddition(resource: ManagedResource, runs: PipelineRun[]) {
  const run = runs.find(item => item.id === resource.recreationPipelineRunId)
  return resource.spec.mode === 'multi' && resource.status === 'maintenance-failed' && /^Maintain .+: add [^ ]+$/.test(run?.name ?? '')
}

export function ClusterMaintenance({resource, runs, session,references={},connections=[],resources=[],recreate}: {recreate?: {label: string; disabled: boolean; run: () => void};references?:Record<string,string>;resource: ManagedResource; runs: PipelineRun[]; session: Session; connections?: Connection[]; resources?: ManagedResource[]}) {
  const [open, setOpen] = useState(false)
  const [addOpen, setAddOpen] = useState(false)
  const menu = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    const close = (event: PointerEvent) => {
      if (menu.current && event.target instanceof Node && !menu.current.contains(event.target)) menu.current.open = false
    }
    document.addEventListener('pointerdown', close)
    return () => document.removeEventListener('pointerdown', close)
  }, [])
  const [dialog, setDialog] = useState<'latency' | 'remove' | ''>('')
  const [discarding, setDiscarding] = useState(false)
  const [discardError, setDiscardError] = useErrorState()
  const {confirmAction, confirmationDialog} = useDeleteConfirmation()
  const [componentsOpen, setComponentsOpen] = useState(false)
  const [queued, setQueued] = useState(false)
  const [saved,setSaved]=useState<ManagedResource|null>(null)
  useEffect(()=>setSaved(null),[resource.updatedAt])
  const current=saved??resource
  useEffect(() => {if (resource.status !== 'ready') setQueued(false)}, [resource.status])
  const spec = current.spec as unknown as ClusterSpec
  const blocked = resource.status !== 'ready' || queued
  const structuralDisabled=runs.some(run=>run.clusterResourceId===resource.id&&['queued','running'].includes(run.status))
  if (session.user?.role !== 'admin') return null
  const multi = current.spec.mode === 'multi'
  const discard = async () => {
    if (!await confirmAction('Remove the cluster whose addition failed? Its VMs are deleted; the other clusters stay as they are and the mesh is connected again without it.', {title: 'Discard added cluster', label: 'Discard'})) return
    setDiscarding(true); setDiscardError('')
    try {
      await request(`/kubernetes-clusters/${resource.id}/members/discard`, {method: 'POST', body: '{}'}, session.csrfToken)
      setQueued(true)
    } catch (cause) {setDiscardError(cause instanceof Error ? cause.message : 'Could not discard the added cluster.')} finally {setDiscarding(false)}
  }
  return <>
    {multi && <button className="button secondary" disabled={blocked} title={blocked ? 'The cluster is not ready to edit.' : undefined} onClick={() => setDialog('latency')}>Latency</button>}
    {multi && <button className="button secondary" disabled={blocked || !canAddClusterMember(current)} title={blocked ? 'The cluster is not ready to edit.' : !canAddClusterMember(current) ? 'The environment has the maximum number of clusters.' : undefined} onClick={() => setAddOpen(true)}>Add cluster</button>}
    <button className="button primary" disabled={blocked} title={blocked?'The cluster is not ready to edit.':undefined} onClick={() => setOpen(true)}>Edit</button>
    <details ref={menu} className="table-columns actions-menu" onKeyDown={event => {if (event.key === 'Escape') {event.currentTarget.open = false; event.currentTarget.querySelector('summary')?.focus()}}}>
      <summary aria-label="More actions">More<ActionIcon name="down" /></summary>
      <div className="table-column-options" onClick={() => {if (menu.current) menu.current.open = false}}>
        <button type="button" disabled={blocked} title={blocked ? 'The cluster is not ready to edit.' : undefined} onClick={() => setComponentsOpen(true)}>Components</button>
        {multi && memberNames(current).length > 2 && <button type="button" disabled={blocked || structuralDisabled} title={blocked || structuralDisabled ? 'The cluster is not ready to edit.' : undefined} onClick={() => setDialog('remove')}>Remove cluster</button>}
        {recreate && <button type="button" className="destructive" disabled={recreate.disabled} onClick={recreate.run}>{recreate.label}</button>}
      </div>
    </details>
    {dialog === 'latency' && <MeshLatencyDialog resource={current} session={session} onClose={() => setDialog('')} onQueued={() => {setQueued(true); setDialog('')}} />}{dialog === 'remove' && <RemoveClusterDialog resource={current} session={session} onClose={() => setDialog('')} onQueued={() => {setQueued(true); setDialog('')}} />}{failedMemberAddition(resource, runs) && <button className="button danger" disabled={discarding || queued} onClick={() => void discard()}>{discarding ? 'Discarding…' : 'Discard added cluster'}</button>}{discardError && <ErrorFeedback message={discardError} />}{confirmationDialog}{addOpen && <AddClusterMemberDialog resource={current} session={session} connections={connections} resources={resources} onClose={() => setAddOpen(false)} onQueued={() => {setQueued(true); setAddOpen(false)}} />}{queued && <span role="status">Cluster maintenance queued</span>}{open && current.spec.mode==='multi' && <MultiClusterSettingsEditor references={references} structuralDisabled={structuralDisabled} resource={current} session={session} onClose={()=>setOpen(false)} onQueued={() => {setQueued(true); setOpen(false)}} onSaved={value=>{setSaved(value);setOpen(false)}}/>}{open && current.spec.mode!=='multi' && <MaintenanceEditor references={references} structuralDisabled={structuralDisabled} onSaved={value=>{setSaved(value);setOpen(false)}} spec={spec} resource={current} session={session} onClose={() => setOpen(false)} onQueued={() => {setQueued(true); setOpen(false)}} />}{componentsOpen && <ComponentsEditor resource={current} session={session} onClose={() => setComponentsOpen(false)} onQueued={() => {setQueued(true); setComponentsOpen(false)}} />}</>
}

function MaintenanceEditor({spec, resource, session, onClose, onQueued, onSaved, structuralDisabled,references}: {references:Record<string,string>;onSaved:(value:ManagedResource)=>void; structuralDisabled:boolean; spec: ClusterSpec; resource: ManagedResource; session: Session; onClose: () => void; onQueued: () => void}) {
  const formId = useId()
  const [edited, setEdited] = useState<ClusterSpec>(() => ({...structuredClone(spec), applicationPools: structuredClone(spec.applicationPools ?? []), machineNodes: {...spec.machineNodes}}))
  const pools = edited.applicationPools
  const setPools = (change: (items: Pool[]) => Pool[]) => setEdited(current => ({...current, applicationPools: change(current.applicationPools)}))
  const [allocation, setAllocation] = useState<NewAllocation>({newVMIDStart: '', newAddressStart: ''})
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const [confirmed, setConfirmed] = useState(false)
  const [displayName, setDisplayName] = useState(resource.name)
  const renamed = displayName.trim() !== resource.name
  const change = topologyChange(spec, edited)
  const {names, added, removed, structural: structuralChanges} = change
  const settingsChanged = changedPoolSettings(spec, edited)
  const poolsChanged = structuralChanges || JSON.stringify(pools) !== JSON.stringify(spec.applicationPools ?? [])
  const changed = poolsChanged || renamed
  const updatePool = (index: number, change: Partial<Pool>) => {setConfirmed(false); setPools(items => items.map((item, position) => position === index ? {...item, ...change} : item))}
  const submit = async (event: React.FormEvent) => {
    event.preventDefault(); setPending(true); setError('')
    try {
      let current = resource
      if (renamed) current = await renameCluster(resource, displayName, session)
      if (!poolsChanged) onSaved(current)
      else if(!structuralChanges) {
        const updated=await request<ManagedResource>(`/kubernetes-clusters/${resource.id}/reconfigure`,{method:'POST',body:JSON.stringify({updatedAt:current.updatedAt,poolSettings:pools.map(pool=>({pool:pool.name,labels:pool.labels??{},taints:pool.taints??[]}))})},session.csrfToken)
        onSaved(updated)
      } else {
        await request(`/kubernetes-clusters/${resource.id}/reconfigure`, {method: 'POST', body: JSON.stringify(topologyBody(spec, edited, allocation))}, session.csrfToken)
        onQueued()
      }
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not queue cluster maintenance.')} finally {setPending(false)}
  }
  return <Dialog open presentation="page" title="Edit cluster" onClose={pending?undefined:onClose} className="cluster-maintenance-modal"><WizardForm id={formId} onSubmit={event=>void submit(event)} onCancel={onClose} pending={pending} error={error} submitLabel="Save changes" submitDisabled={(!changed&&!error)||structuralDisabled&&structuralChanges||names.length>12||removed.length>0&&!confirmed}>
   <WizardStep title="General"><DisplayNameField value={displayName} onChange={setDisplayName} /><ClusterGeneralReadout spec={spec as unknown as Record<string,unknown>} references={references}/></WizardStep><WizardStep title="Node pools"><ClusterPoolsReadout spec={{...spec,applicationPools:pools}} references={references}
    actions={<button type="button" className="button secondary compact" disabled={structuralDisabled} onClick={()=>{setPools(items=>[...items,{name:`pool-${items.length+1}`,count:1,zones:['zone-a'],capacity:{cores:4,memoryMiB:8192,diskGiB:80}}]);setConfirmed(false)}}>Add pool</button>}
    renderPool={(value,index)=>{const pool=value as unknown as Pool;
        const existing = (spec.applicationPools ?? []).some(item => item.name === pool.name)
        return <section className="maintenance-pool-card" key={index} aria-label={`Pool ${pool.name}`}>

          <PoolPlacementFields key={index} actions={<button type="button" className="button secondary compact" disabled={structuralDisabled} onClick={() => {setPools(items => items.filter((_, position) => position !== index));setConfirmed(false)}}>Remove pool {pool.name}</button>} properties={<div className="maintenance-fields">
            <label>Name<ValidatedInput aria-label={`Pool ${index + 1} name`} value={pool.name} readOnly={existing} pattern="[a-z0-9][a-z0-9-]{0,31}" required onChange={event => updatePool(index, {name: event.target.value})} /></label>
            <label>Nodes<input aria-label={`${pool.name} nodes`} disabled={structuralDisabled} type="number" min={1} max={12} required value={pool.count} onChange={event => updatePool(index, {count: Number(event.target.value)})} /></label>
            {!existing && <><label>Zones<input aria-label={`${pool.name} zones`} required value={pool.zones.join(', ')} onChange={event => updatePool(index, {zones: event.target.value.split(',').map(value => value.trim())})} /></label>{(['cores', 'memoryMiB', 'diskGiB'] as const).map(key => <label key={key}>{({cores: 'CPU (cores)', memoryMiB: 'Memory (MiB)', diskGiB: 'Disk (GiB)'})[key]}<input aria-label={`${pool.name} ${key}`} type="number" min={key === 'cores' ? 1 : key === 'memoryMiB' ? 1024 : 8} max={key === 'cores' ? 32 : key === 'memoryMiB' ? 131072 : 2048} value={pool.capacity[key]} required onChange={event => updatePool(index, {capacity: {...pool.capacity, [key]: Number(event.target.value)}})} /></label>)}</>}
          </div>} disclosure={false} defaults={{clusterName:spec.name,name:pool.name,role:'application',zones:pool.zones,count:pool.count,networking:spec.networking}} name={pool.name} labels={pool.labels} taints={pool.taints} onChange={change => updatePool(index,change)} />
        </section>
      }}/></WizardStep>
    <WizardStep title="VM resources"><fieldset disabled={pending||structuralDisabled} className="maintenance-section"><PoolCapacityFields saved={spec} edited={edited} onChange={value => {setEdited(value); setConfirmed(false)}} /></fieldset></WizardStep>
    <WizardStep title="VM placement"><fieldset disabled={pending||structuralDisabled} className="maintenance-section"><ClusterPlacementFields saved={spec} edited={edited} onChange={value => {setEdited(value); setConfirmed(false)}} /></fieldset>
    {added.length > 0 && <NewVMAllocationFields value={allocation} onChange={setAllocation} />}
    </WizardStep><WizardStep title="Review"><section className="maintenance-review" aria-label="Maintenance summary"><h3>Review changes</h3><TopologyChangeCounts changes={[change]} settings={settingsChanged} />
      {names.length > 12 && <ErrorFeedback message="Maximum: 12 nodes."/>}
      {removed.length > 0 && <RemovedNodesConfirmation names={removed} confirmed={confirmed} onConfirm={setConfirmed} disabled={pending} />}
    </section>
    </WizardStep>
  </WizardForm></Dialog>
}

// How many existing application pools have other labels or taints.
function changedPoolSettings(saved: ClusterSpec, edited: ClusterSpec) {
  return edited.applicationPools.filter(pool => {
    const old = saved.applicationPools?.find(item => item.name === pool.name)
    return old && (JSON.stringify(old.labels ?? {}) !== JSON.stringify(pool.labels ?? {}) || JSON.stringify(old.taints ?? []) !== JSON.stringify(pool.taints ?? []))
  }).length
}

// Changing components reinstalls only the managed platform; machines and Kubernetes stay.
function ComponentsEditor({resource, session, onClose, onQueued}: {resource: ManagedResource; session: Session; onClose: () => void; onQueued: () => void}) {
  const formId = useId()
  const initial = Array.isArray(resource.spec.components) ? resource.spec.components.map(String) : undefined
  const [original, setOriginal] = useState(initial)
  const [selected, setSelected] = useState<string[]>()
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const report = useCallback((components: string[]) => {setSelected(components); setOriginal(current => current ?? components)}, [])
  const changed = Boolean(original && selected) && JSON.stringify(selected) !== JSON.stringify(original)
  const submit = async (event: React.FormEvent) => {
    event.preventDefault(); setPending(true); setError('')
    try {
      await request(`/kubernetes-clusters/${resource.id}/components`, {method: 'POST', body: JSON.stringify({components: selected})}, session.csrfToken)
      onQueued()
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not change the cluster components.')} finally {setPending(false)}
  }
  return <Dialog open presentation="page" title="Change components" onClose={pending?undefined:onClose} className="cluster-maintenance-modal"><WizardForm id={formId} onSubmit={event=>void submit(event)} onCancel={onClose} pending={pending} error={error} submitLabel="Save changes" submitDisabled={!changed}>
    <WizardStep title="Components"><ClusterComponentsFields networking={resource.spec.networking === 'cilium' ? 'cilium' : 'flannel'} initial={initial} onChange={report} /></WizardStep>
  </WizardForm></Dialog>
}

function MultiClusterSettingsEditor({resource,session,onClose,onSaved,onQueued,structuralDisabled,references}: {references:Record<string,string>;resource:ManagedResource;session:Session;structuralDisabled:boolean;onClose:()=>void;onSaved:(resource:ManagedResource)=>void;onQueued:()=>void}) {
  const formId = useId()
  const original = resource.spec.members as unknown as ClusterSpec[]
  const [members, setMembers] = useState(() => structuredClone(original))
  const [allocations, setAllocations] = useState<Record<string, NewAllocation>>({})
  const [confirmed, setConfirmed] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const [displayName, setDisplayName] = useState(resource.name)
  const renamed = displayName.trim() !== resource.name
  const changes = members.map((member, index) => topologyChange(original[index], member))
  const structural = changes.some(change => change.structural)
  const settings = members.reduce((total, member, index) => total + changedPoolSettings(original[index], member), 0)
  const removed = changes.flatMap(change => change.removed)
  const tooMany = changes.some(change => change.names.length > 12)
  const allocationOf = (name: string) => allocations[name] ?? {newVMIDStart: '', newAddressStart: ''}
  const update = (index: number, value: ClusterSpec) => {setConfirmed(false); setMembers(items => items.map((item, position) => position === index ? value : item))}
  const updatePool = (index: number, poolIndex: number, value: Partial<Pool>) => update(index, {...members[index], applicationPools: members[index].applicationPools.map((pool, position) => position === poolIndex ? {...pool, ...value} : pool)})
  const save = async (event: React.FormEvent) => {
    event.preventDefault(); setPending(true); setError('')
    try {
      const current = renamed ? await renameCluster(resource, displayName, session) : resource
      if (structural) {
        const body = {members: members.flatMap((member, index) => changes[index].structural || changedPoolSettings(original[index], member) ? [{name: member.name, ...topologyBody(original[index], member, allocationOf(member.name))}] : [])}
        await request(`/kubernetes-clusters/${resource.id}/reconfigure`, {method: 'POST', body: JSON.stringify(body)}, session.csrfToken)
        onQueued()
      } else if (settings) {
        onSaved(await request<ManagedResource>(`/kubernetes-clusters/${resource.id}/reconfigure`, {method: 'POST', body: JSON.stringify({updatedAt: current.updatedAt, poolSettings: members.flatMap(member => member.applicationPools.map(pool => ({member: member.name, pool: pool.name, labels: pool.labels ?? {}, taints: pool.taints ?? []})))})}, session.csrfToken))
      } else onSaved(current)
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not save the clusters.')} finally {setPending(false)}
  }
  const memberTabs = (label: string, render: (member: ClusterSpec, index: number) => React.ReactNode) => <FormTabs label={label} items={members.map((member, index) => ({id: member.name, title: member.name, content: render(member, index)}))} />
  return <Dialog open presentation="page" title="Edit cluster" className="cluster-maintenance-modal" onClose={pending ? undefined : onClose}>
    <WizardForm id={formId} onSubmit={event => void save(event)} onCancel={onClose} pending={pending} error={error} submitLabel="Save changes" submitDisabled={!structural && !settings && !renamed && !error || structuralDisabled && structural || tooMany || removed.length > 0 && !confirmed}>
      <WizardStep title="General"><DisplayNameField value={displayName} onChange={setDisplayName} />{memberTabs('Cluster settings', member => <ClusterGeneralReadout spec={member as unknown as Record<string, unknown>} references={references} />)}</WizardStep>
      <WizardStep title="Node pools">{memberTabs('Cluster pools', (member, index) => <ClusterPoolsReadout references={references} spec={{...member, networking: 'cilium'}} renderPool={(_, poolIndex) => {
        const pool = member.applicationPools[poolIndex]
        return <PoolPlacementFields key={pool.name} properties={<div className="form-stack"><label className="field-short">Nodes<input aria-label={`${member.name} ${pool.name} nodes`} disabled={structuralDisabled} type="number" min={1} max={12} required value={pool.count} onChange={event => updatePool(index, poolIndex, {count: Number(event.target.value)})} /></label><PoolPropertiesReadout value={{...pool, count: undefined} as unknown as Record<string, unknown>} spec={{networking: 'cilium'}} references={references} /></div>} disclosure={false} name={pool.name} defaults={{clusterName: member.name, name: pool.name, role: 'application', networking: 'cilium', count: pool.count}} labels={pool.labels} taints={pool.taints} onChange={value => updatePool(index, poolIndex, value)} />
      }} />)}</WizardStep>
      <WizardStep title="VM resources"><fieldset disabled={pending || structuralDisabled} className="maintenance-section">{memberTabs('Cluster VM resources', (member, index) => <PoolCapacityFields saved={original[index]} edited={member} onChange={value => update(index, value)} />)}</fieldset></WizardStep>
      <WizardStep title="VM placement"><fieldset disabled={pending || structuralDisabled} className="maintenance-section">{memberTabs('Cluster VM placement', (member, index) => <><ClusterPlacementFields saved={original[index]} edited={member} onChange={value => update(index, value)} />{changes[index].added.length > 0 && <NewVMAllocationFields prefix={`${member.name} `} value={allocationOf(member.name)} onChange={value => setAllocations(items => ({...items, [member.name]: value}))} />}</>)}</fieldset></WizardStep>
      <WizardStep title="Review"><section className="maintenance-review" aria-label="Maintenance summary"><h3>Review changes</h3><TopologyChangeCounts changes={changes} settings={settings} />
        {structural && <p>One cluster changes at a time, then the mesh is connected and verified again. The other clusters keep running.</p>}
        {tooMany && <ErrorFeedback message="Maximum: 12 nodes per cluster." />}
        {removed.length > 0 && <RemovedNodesConfirmation names={removed} confirmed={confirmed} onConfirm={setConfirmed} disabled={pending} />}
      </section></WizardStep>
    </WizardForm>
  </Dialog>
}

// Only the shown name changes: VMs, Kubernetes nodes, Cilium and kubeconfig
// contexts keep the name the cluster was created with.
async function renameCluster(resource: ManagedResource, name: string, session: Session) {
  return request<ManagedResource>(`/kubernetes-clusters/${resource.id}/rename`, {method: 'POST', body: JSON.stringify({name: name.trim()})}, session.csrfToken)
}

function DisplayNameField({value, onChange}: {value: string; onChange: (value: string) => void}) {
  return <label className="field-short">Name<ValidatedInput aria-label="Cluster name" value={value} onChange={event => onChange(event.target.value)} pattern="[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?" maxLength={32} required /><small>Changes the name shown in KubePhos. VMs, nodes, Cilium and kubeconfig contexts keep the name the cluster was created with.</small></label>
}
