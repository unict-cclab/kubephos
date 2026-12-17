import {ApiError, request} from './api'
import type {ManagedResource} from './types'

// Retrying a failed VM template removes what the failed attempt left on Proxmox, its VM
// included, then creates the template again with the same settings.
export async function retryMachineTemplate(template: ManagedResource, csrfToken?: string, poll = 3000, timeout = 15 * 60_000): Promise<void> {
  await request(`/machine-templates/${encodeURIComponent(template.id)}`, {method: 'DELETE'}, csrfToken)
  await templateRemoved(template.id, poll, timeout)
  const {connectionRef: _connection, name: _name, ...configuration} = template.spec
  await request('/machine-templates', {method: 'POST', body: JSON.stringify({workspaceId: template.workspaceId, connectionId: template.connectionId, name: template.name, configuration})}, csrfToken)
}

async function templateRemoved(id: string, poll: number, timeout: number): Promise<void> {
  const deadline = Date.now() + timeout
  for (;;) {
    try {
      // A deleted template is kept for its history, and its name is free again.
      const current = await request<ManagedResource>(`/machine-templates/${encodeURIComponent(id)}`)
      if (current.status === 'deleted') return
      if (current.status === 'deletion-failed') throw new Error('The failed attempt could not be removed. Open the template activity to see why.')
    } catch (cause) {
      if (cause instanceof ApiError && cause.status === 404) return
      throw cause
    }
    if (Date.now() > deadline) throw new Error('The failed attempt is still being removed. Retry again once it is gone.')
    await new Promise(resolve => setTimeout(resolve, poll))
  }
}
