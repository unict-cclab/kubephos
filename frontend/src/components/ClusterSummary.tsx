import type {ManagedResource} from '../types'
import {ReadoutTable} from './ReadoutTable'
import './ClusterSummary.css'

type Spec = Record<string, unknown>
type Pool = {name: string; role: 'Control plane' | 'Management' | 'Application'; count: number; zones: string[]; cores?: number; memoryMiB?: number; diskGiB?: number; servers: string[]}

const record = (value: unknown): Spec => value && typeof value === 'object' && !Array.isArray(value) ? value as Spec : {}
const number = (value: unknown) => typeof value === 'number' && Number.isFinite(value) ? value : undefined
const members = (spec: Spec): Spec[] => spec.mode === 'multi' && Array.isArray(spec.members) ? spec.members.map(record) : [spec]

// The pools of one cluster in creation order. Each VM is named <cluster>-<pool>-<n>, and
// machineNodes maps it to the Proxmox server that hosts it.
function clusterPools(spec: Spec, fallbackName: string): Pool[] {
  const machineNodes = record(spec.machineNodes)
  const clusterName = String(spec.name ?? fallbackName)
  const pool = (value: Spec, role: Pool['role']): Pool => {
    const name = String(value.name ?? '')
    const count = number(value.count) ?? 0
    const capacity = record(value.capacity)
    const hosts = Array.from({length: count}, (_, index) => machineNodes[`${clusterName}-${name}-${index + 1}`]).filter((host): host is string => typeof host === 'string' && host !== '')
    return {name, role, count, zones: Array.isArray(value.zones) ? value.zones.map(String) : [], cores: number(capacity.cores), memoryMiB: number(capacity.memoryMiB), diskGiB: number(capacity.diskGiB), servers: [...new Set(hosts)]}
  }
  const management = record(spec.managementPool)
  return [
    pool({name: 'control-plane', count: spec.controlPlanes, zones: spec.controlPlaneZones, capacity: spec.controlPlaneCapacity}, 'Control plane'),
    ...(Object.keys(management).length ? [pool(management, 'Management')] : []),
    ...(Array.isArray(spec.applicationPools) ? spec.applicationPools.map(value => pool(record(value), 'Application')) : []),
  ]
}

const total = (pools: Pool[], key: 'cores' | 'memoryMiB' | 'diskGiB') => pools.some(pool => pool[key] === undefined) ? undefined : pools.reduce((sum, pool) => sum + pool.count * pool[key]!, 0)
const gib = (mib?: number) => mib === undefined ? undefined : Number.isInteger(mib / 1024) ? mib / 1024 : Math.round(mib / 102.4) / 10
const plural = (count: number, word: string) => `${count} ${word}${count === 1 ? '' : 's'}`

function Metric({label, value, unit, detail}: {label: string; value?: number; unit?: string; detail: string}) {
  return <div className="cluster-metric"><span>{label}</span><strong>{value === undefined ? '—' : value.toLocaleString('en-US')}{value !== undefined && unit && <small>{unit}</small>}</strong><p>{detail}</p></div>
}

// The overview of a managed cluster: its size at a glance, then where and how it runs.
export function ClusterSummary({resource, connection}: {resource: ManagedResource; connection: string}) {
  const specs = members(resource.spec)
  const pools = specs.flatMap(spec => clusterPools(spec, resource.name))
  const nodes = pools.reduce((sum, pool) => sum + pool.count, 0)
  const byRole = (role: Pool['role']) => pools.filter(pool => pool.role === role).reduce((sum, pool) => sum + pool.count, 0)
  const servers = [...new Set(pools.flatMap(pool => pool.servers))]
  const networking = [...new Set(specs.map(spec => spec.networking === 'cilium' ? 'Cilium' : 'Flannel'))].join(', ')
  const addresses = specs.map(spec => spec.addressStart).filter((value): value is string => typeof value === 'string' && value !== '')
  const setting = (key: string) => String(resource.spec[key] ?? specs.find(spec => spec[key] !== undefined)?.[key] ?? '—')
  const facts: Array<[string, string]> = [
    ['Proxmox connection', connection],
    ['Proxmox servers', servers.length ? servers.join(', ') : '—'],
    ['Networking', networking],
    [addresses.length > 1 ? 'First VM addresses' : 'First VM address', addresses.length ? addresses.join(', ') : '—'],
    ['Metrics', `Scraped every ${setting('scrapeInterval')} · kept ${setting('retention')}`],
  ]
  return <section className="cluster-overview" aria-label="Cluster summary">
    <div className="cluster-metrics">
      <Metric label="Nodes" value={nodes} detail={[`${byRole('Control plane')} control plane`, `${byRole('Management')} management`, `${byRole('Application')} application`].join(' · ')} />
      <Metric label="CPU" value={total(pools, 'cores')} unit="cores" detail={specs.length > 1 ? `Across ${plural(specs.length, 'cluster')}` : `Across ${plural(nodes, 'VM')}`} />
      <Metric label="Memory" value={gib(total(pools, 'memoryMiB'))} unit="GiB" detail="Total allocated to the VMs" />
      <Metric label="Disk" value={total(pools, 'diskGiB')} unit="GiB" detail="Total allocated to the VMs" />
    </div>
    <dl className="cluster-facts">{facts.map(([label, value]) => <div key={label}><dt>{label}</dt><dd>{value}</dd></div>)}</dl>
  </section>
}

export function ClusterTopology({resource}: {resource: ManagedResource}) {
  const specs = members(resource.spec)
  return <>{specs.map((spec, index) => {
    const pools = clusterPools(spec, resource.name)
    const showZones = spec.networking !== 'cilium'
    const showServers = pools.some(pool => pool.servers.length > 0)
    const value = (amount?: number) => amount === undefined ? '—' : String(amount)
    return <section className="details-section cluster-topology" key={index}>
      <div className="details-heading"><strong>{specs.length > 1 ? `Topology · ${String(spec.name)}` : 'Topology'}</strong></div>
      <ReadoutTable label="Cluster topology" data={{
        headers: ['Pool', 'Role', 'Nodes', ...(showServers ? ['Proxmox server'] : []), ...(showZones ? ['Zones'] : []), 'CPU (cores)', 'Memory (MiB)', 'Disk (GiB)'],
        rows: pools.map(pool => [pool.name, pool.role, String(pool.count), ...(showServers ? [pool.servers.join(', ') || '—'] : []), ...(showZones ? [pool.zones.join(', ') || '—'] : []), value(pool.cores), value(pool.memoryMiB), value(pool.diskGiB)]),
      }} />
    </section>
  })}</>
}
