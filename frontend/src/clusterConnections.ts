import type {Connection, ManagedResource} from './types'

// clusterConnectionNames lists the Proxmox connections a cluster runs on. A
// multi cluster environment may place members on other connections than the
// one it was created with; a member that names none uses the environment's.
export function clusterConnectionNames(resource: ManagedResource, connections: Connection[]): string {
  const members = Array.isArray(resource.spec.members) ? resource.spec.members as Array<{connectionId?: unknown}> : []
  const ids = [resource.connectionId, ...members.map(member => typeof member.connectionId === 'string' && member.connectionId ? member.connectionId : resource.connectionId)]
  const names = [...new Set(ids.filter((id): id is string => Boolean(id)).map(id => connections.find(item => item.id === id)?.name ?? id))]
  return names.length ? names.join(', ') : '—'
}
