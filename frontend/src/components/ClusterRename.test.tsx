import {request} from '../api'
import {fireEvent, render, screen, waitFor} from '@testing-library/react'
import {beforeAll, describe, expect, it, vi} from 'vitest'
import {ClusterMaintenance} from './ClusterMaintenance'
import type {ManagedResource, Session} from '../types'
beforeAll(() => {HTMLDialogElement.prototype.showModal = function() {this.setAttribute('open', '')}; HTMLDialogElement.prototype.close = function() {this.removeAttribute('open')}})
vi.mock('../api', () => ({request: vi.fn()}))
const session = {user: {role: 'admin'}, csrfToken: 'token'} as Session
const single = {updatedAt: '2026-11-05T10:00:00Z', id: 'cluster', name: 'k3s', kind: 'kubernetes-cluster', status: 'ready', spec: {name: 'k3s', controlPlanes: 1, managementPool: {name: 'management', count: 1}, applicationPools: [{name: 'edge', count: 1, zones: ['zone-a'], capacity: {cores: 2, memoryMiB: 4096, diskGiB: 80}}], machineNodes: {'k3s-control-plane-1': 'pve', 'k3s-management-1': 'pve', 'k3s-edge-1': 'pve'}}} as unknown as ManagedResource
const multi = {updatedAt: '2026-11-05T10:00:00Z', id: 'env', name: 'ms-01', kind: 'kubernetes-cluster', status: 'ready', spec: {mode: 'multi', name: 'ms-01', members: [{name: 'ms-01-a', controlPlanes: 1, managementPool: {name: 'management', count: 1}, applicationPools: [], machineNodes: {}}, {name: 'ms-01-b', controlPlanes: 1, managementPool: {name: 'management', count: 1}, applicationPools: [], machineNodes: {}}]}} as unknown as ManagedResource

describe('Renaming a cluster from Edit', () => {
  it.each([['single cluster', single], ['multi cluster environment', multi]])('renames a %s without other changes', async (_, resource) => {
    vi.mocked(request).mockReset()
    // The API answers with the whole cluster, renamed.
    vi.mocked(request).mockImplementation(() => Promise.resolve({...resource, name: 'renamed', updatedAt: '2026-12-14T11:00:00Z'}))
    render(<ClusterMaintenance resource={resource} runs={[]} session={session} />)
    fireEvent.click(screen.getByRole('button', {name: 'Edit'}))
    fireEvent.change(screen.getByLabelText('Cluster name'), {target: {value: 'renamed'}})
    fireEvent.click(screen.getByRole('button', {name: 'Review'}))
    fireEvent.click(screen.getByRole('button', {name: 'Save changes'}))
    await waitFor(() => expect(request).toHaveBeenCalledWith(`/kubernetes-clusters/${resource.id}/rename`, {method: 'POST', body: JSON.stringify({name: 'renamed'})}, 'token'))
    expect(vi.mocked(request).mock.calls.some(call => String(call[0]).endsWith('/reconfigure'))).toBe(false)
  })
})
