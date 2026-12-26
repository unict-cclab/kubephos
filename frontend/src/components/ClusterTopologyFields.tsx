import type {NodeTaint} from '../types'
import {NumericInput} from './NumericInput'
import {VMPlacementHeader, VMPlacementRow, chosenStorages} from './VMPlacementRow'

export type Capacity = {cores: number; memoryMiB: number; diskGiB: number}
export type Pool = {labels?: Record<string, string>; taints?: NodeTaint[]; name: string; count: number; zones: string[]; capacity: Capacity}
export type ClusterSpec = {name: string; controlPlanes: number; controlPlaneCapacity?: Capacity; controlPlaneZones?: string[]; networking?: string; managementPool: Pool; applicationPools: Pool[]; machineNodes: Record<string, string>; machineStorages?: Record<string, string>; baseVMID: number; addressStart: string}
export type NewAllocation = {newVMIDStart: number | ''; newAddressStart: string}

export function clusterMachineNames(spec: ClusterSpec, pools: Pool[]) {
  return [{name: 'control-plane', count: spec.controlPlanes}, spec.managementPool, ...pools].flatMap(pool => Array.from({length: Math.max(0, Math.min(12, pool.count || 0))}, (_, index) => `${spec.name}-${pool.name}-${index + 1}`))
}

const defaultNode = (spec: ClusterSpec) => Object.values(spec.machineNodes ?? {})[0] ?? ''
const same = (left: unknown, right: unknown) => JSON.stringify(left ?? null) === JSON.stringify(right ?? null)

// topologyChange compares the edited VMs of a cluster with the saved ones, VM by VM.
export function topologyChange(saved: ClusterSpec, edited: ClusterSpec) {
  const before = clusterMachineNames(saved, saved.applicationPools ?? [])
  const names = clusterMachineNames(edited, edited.applicationPools)
  const kept = names.filter(name => before.includes(name))
  const capacityOf = (spec: ClusterSpec, name: string) => {
    const pool = name.slice(spec.name.length + 1).replace(/-\d+$/, '')
    return pool === 'control-plane' ? spec.controlPlaneCapacity : pool === spec.managementPool.name ? spec.managementPool.capacity : spec.applicationPools?.find(item => item.name === pool)?.capacity
  }
  const added = names.filter(name => !before.includes(name))
  const removed = before.filter(name => !names.includes(name))
  const moved = kept.filter(name => (edited.machineNodes[name] ?? defaultNode(saved)) !== (saved.machineNodes?.[name] ?? defaultNode(saved)))
  const stored = kept.filter(name => edited.machineStorages?.[name]?.trim() && edited.machineStorages[name].trim() !== saved.machineStorages?.[name])
  const resized = kept.filter(name => !same(capacityOf(saved, name), capacityOf(edited, name)))
  return {names, added, removed, moved, stored, resized, structural: added.length + removed.length + moved.length + stored.length + resized.length > 0}
}

export function topologyBody(saved: ClusterSpec, edited: ClusterSpec, allocation: NewAllocation) {
  const {names} = topologyChange(saved, edited)
  return {
    applicationPools: edited.applicationPools,
    ...!same(saved.controlPlaneCapacity, edited.controlPlaneCapacity) && {controlPlaneCapacity: edited.controlPlaneCapacity},
    ...!same(saved.managementPool.capacity, edited.managementPool.capacity) && {managementCapacity: edited.managementPool.capacity},
    // Older clusters may not have saved where a VM is: without a server it stays there.
    machineNodes: Object.fromEntries(names.map(name => [name, edited.machineNodes[name] ?? defaultNode(saved)]).filter(([, node]) => node)),
    machineStorages: chosenStorages(names, edited.machineStorages ?? {}),
    newVMIDStart: allocation.newVMIDStart || 0, newAddressStart: allocation.newAddressStart
  }
}

// The CPU, memory and disk of the pools a cluster already has; new pools set theirs when they are added.
export function PoolCapacityFields({saved, edited, onChange}: {saved: ClusterSpec; edited: ClusterSpec; onChange: (value: ClusterSpec) => void}) {
  const pools = [
    {title: 'Control plane', saved: saved.controlPlaneCapacity, value: edited.controlPlaneCapacity, set: (controlPlaneCapacity: Capacity) => onChange({...edited, controlPlaneCapacity})},
    {title: 'Management', saved: saved.managementPool.capacity, value: edited.managementPool.capacity, set: (capacity: Capacity) => onChange({...edited, managementPool: {...edited.managementPool, capacity}})},
    ...edited.applicationPools.map((pool, index) => ({title: pool.name, saved: saved.applicationPools?.find(item => item.name === pool.name)?.capacity, value: pool.capacity, set: (capacity: Capacity) => onChange({...edited, applicationPools: edited.applicationPools.map((item, position) => position === index ? {...item, capacity} : item)})}))
  ].filter(pool => pool.saved && pool.value)
  return <div className="form-stack"><p>A VM restarts when its resources change, one VM at a time. Disks can only grow.</p>{pools.map(pool => <fieldset className="maintenance-section" key={pool.title}><legend>{pool.title}</legend><div className="capacity-grid">
    {(['cores', 'memoryMiB', 'diskGiB'] as const).map(key => <label key={key}>{({cores: 'CPU (cores)', memoryMiB: 'Memory (MiB)', diskGiB: 'Disk (GiB)'})[key]}<NumericInput aria-label={`${saved.name} ${pool.title} ${key}`} value={pool.value![key]} min={key === 'cores' ? 1 : key === 'memoryMiB' ? 1024 : pool.saved!.diskGiB} max={key === 'cores' ? 64 : key === 'memoryMiB' ? 131072 : 2048} onValueChange={number => pool.set({...pool.value!, [key]: number})} required /></label>)}
  </div></fieldset>)}</div>
}

export function ClusterPlacementFields({saved, edited, onChange}: {saved: ClusterSpec; edited: ClusterSpec; onChange: (value: ClusterSpec) => void}) {
  const {names, added} = topologyChange(saved, edited)
  return <div className="form-stack"><p>A new server moves the running VM. A new disk storage moves its disk; left empty, the disk stays where it is.</p><div><VMPlacementHeader />{names.map(name => <VMPlacementRow key={name} name={name} nodeLabel={`${name} Proxmox server`} node={edited.machineNodes[name] ?? defaultNode(saved)} storage={edited.machineStorages?.[name] ?? ''} emptyStorage={added.includes(name) ? undefined : 'Unchanged'} nodeRequired={added.includes(name) || Boolean(saved.machineNodes?.[name] ?? defaultNode(saved))} onNode={value => onChange({...edited, machineNodes: {...edited.machineNodes, [name]: value}})} onStorage={value => onChange({...edited, machineStorages: {...edited.machineStorages, [name]: value}})} />)}</div></div>
}

export function NewVMAllocationFields({value, onChange, prefix = ''}: {value: NewAllocation; onChange: (value: NewAllocation) => void; prefix?: string}) {
  return <fieldset className="maintenance-section"><legend>New VM allocation</legend><div className="maintenance-fields">
    <label>First new VMID<input aria-label={`${prefix}First new VMID`} type="number" min={100} max={999999999} required value={value.newVMIDStart} onChange={event => onChange({...value, newVMIDStart: event.target.value === '' ? '' : Number(event.target.value)})} /></label>
    <label>First new IPv4 address<input aria-label={`${prefix}First new IPv4 address`} required value={value.newAddressStart} onChange={event => onChange({...value, newAddressStart: event.target.value})} /></label>
  </div></fieldset>
}

export function TopologyChangeCounts({changes, settings}: {changes: ReturnType<typeof topologyChange>[]; settings: number}) {
  const count = (key: 'added' | 'removed' | 'moved' | 'stored' | 'resized') => changes.reduce((total, change) => total + change[key].length, 0)
  return <div className="maintenance-change-counts"><span><strong>{count('added')}</strong> nodes to add</span><span><strong>{count('removed')}</strong> nodes to remove</span><span><strong>{count('moved')}</strong> VMs to migrate</span>{count('stored') > 0 && <span><strong>{count('stored')}</strong> disks to move</span>}{count('resized') > 0 && <span><strong>{count('resized')}</strong> VMs to resize and restart</span>}{settings > 0 && <span><strong>{settings}</strong> pool settings to update</span>}</div>
}

export function RemovedNodesConfirmation({names, confirmed, onConfirm, disabled}: {names: string[]; confirmed: boolean; onConfirm: (value: boolean) => void; disabled?: boolean}) {
  return <div className="maintenance-removal"><ul>{names.map(name => <li key={name}><code>{name}</code></li>)}</ul><label className="checkbox-field"><input type="checkbox" checked={confirmed} onChange={event => onConfirm(event.target.checked)} required disabled={disabled} /><span>Confirm removal of these nodes and their ephemeral data</span></label></div>
}
