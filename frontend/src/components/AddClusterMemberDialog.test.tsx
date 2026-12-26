import {request} from '../api'
import {fireEvent, render, screen, waitFor} from '@testing-library/react'
import {beforeAll, describe, expect, it, vi} from 'vitest'
import {ClusterMaintenance} from './ClusterMaintenance'
import {AddClusterMemberDialog, canAddClusterMember, memberDefaults} from './AddClusterMemberDialog'
import type {Connection, ManagedResource, PipelineRun, Session} from '../types'
beforeAll(() => {HTMLDialogElement.prototype.showModal = function() {this.setAttribute('open', '')}; HTMLDialogElement.prototype.close = function() {this.removeAttribute('open')}})
vi.mock('../api', () => ({request: vi.fn(() => Promise.resolve({}))}))
const members = Array.from({length: 6}, (_, index) => ({name: `ms-01-cluster-0${index + 1}`, clusterId: index + 1, podCIDR: `10.${64 + index}.0.0/16`, serviceCIDR: `10.${128 + index}.0.0/16`, applicationPools: []}))
const environment = {id: 'env', name: 'ms-01', kind: 'kubernetes-cluster', status: 'ready', workspaceId: 'ws', connectionId: 'minis', updatedAt: '2026-12-14T10:00:00Z', spec: {mode: 'multi', name: 'ms-01', connectionId: 'minis', members}} as unknown as ManagedResource
const session = {user: {role: 'admin'}, csrfToken: 'token'} as Session
const connections = [{id: 'minis', name: 'Minis Cluster'}, {id: 'pve', name: 'pve-cluster'}] as Connection[]
const ready = (id: string, kind: string, connectionId: string, spec = {}) => ({id, name: id, kind, connectionId, workspaceId: 'ws', status: 'ready', spec}) as unknown as ManagedResource
const resources = [ready('tpl-minis', 'machine-template', 'minis', {node: 'minis03'}), ready('harbor-minis', 'harbor', 'minis'), ready('nfs-minis', 'nfs', 'minis'), ready('tpl-pve', 'machine-template', 'pve', {node: 'pve3'}), ready('harbor-pve', 'harbor', 'pve'), ready('nfs-pve', 'nfs', 'pve')]

describe('Adding a cluster to a multi cluster environment', () => {
  it('proposes the next free Cilium ID and the fleet networks', () => {
    expect(memberDefaults('ms-01', members)).toEqual({name: 'ms-01-cluster-07', clusterId: 7, podCIDR: '10.70.0.0/16', serviceCIDR: '10.134.0.0/16'})
    expect(canAddClusterMember(environment)).toBe(true)
    expect(canAddClusterMember({...environment, spec: {...environment.spec, members: [...members, members[0], members[1]]}})).toBe(false)
    expect(canAddClusterMember({...environment, spec: {mode: 'single'}})).toBe(false)
  })
  it('places the new cluster on another Proxmox connection', async () => {
    render(<ClusterMaintenance resource={environment} runs={[]} session={session} connections={connections} resources={resources} />)
    fireEvent.click(screen.getByRole('button', {name: 'Add cluster'}))
    fireEvent.change(screen.getByLabelText('Proxmox connection'), {target: {value: 'pve'}})
    expect(screen.getByLabelText('VM template')).toHaveValue('tpl-pve')
    expect(screen.getByLabelText('Harbor registry')).toHaveValue('harbor-pve')
    fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
    fireEvent.change(screen.getByLabelText('First VM ID'), {target: {value: '700'}})
    fireEvent.change(screen.getByLabelText('First node IP'), {target: {value: '192.168.175.20'}})
    fireEvent.change(screen.getByLabelText('Gateway'), {target: {value: '192.168.175.254'}})
    fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
    fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
    expect(screen.getByLabelText('ms-01-cluster-07-app-1 · Proxmox server')).toHaveValue('pve3')
    fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
    fireEvent.click(screen.getAllByRole('button', {name: 'Add cluster'}).at(-1)!)
    await waitFor(() => expect(request).toHaveBeenCalledWith('/kubernetes-clusters/env/members', expect.anything(), 'token'))
    const body = JSON.parse(String(vi.mocked(request).mock.calls.at(-1)![1]!.body))
    expect(body).toMatchObject({name: 'ms-01-cluster-07', clusterId: 7, podCIDR: '10.70.0.0/16', connectionId: 'pve', templateId: 'tpl-pve', harborId: 'harbor-pve', nfsId: 'nfs-pve', baseVMID: 700, addressStart: '192.168.175.20'})
    expect(body.machineNodes['ms-01-cluster-07-control-plane-1']).toBe('pve3')
  })
  it('copies the settings of another cluster and keeps the placement under a new name', async () => {
    vi.mocked(request).mockClear()
    const small = {cores: 2, memoryMiB: 4096, diskGiB: 20}
    const milano = {name: 'ms-01-cloud-it', clusterId: 9, podCIDR: '10.72.0.0/16', serviceCIDR: '10.136.0.0/16', connectionId: 'pve', templateId: 'tpl-pve', controlPlanes: 1, controlPlaneCapacity: small, managementPool: {name: 'management', count: 1, zones: ['ms-01-cloud-it'], capacity: small}, applicationPools: [{name: 'app', count: 1, zones: ['ms-01-cloud-it'], capacity: {cores: 26, memoryMiB: 40960, diskGiB: 100}, labels: {tier: 'cloud'}}], machineNodes: {'ms-01-cloud-it-app-1': 'pve4'}, machineStorages: {'ms-01-cloud-it-app-1': 'fast'}}
    const withCloud = {...environment, spec: {...environment.spec, members: [...members, milano]}} as unknown as ManagedResource
    render(<AddClusterMemberDialog resource={withCloud} session={session} connections={connections} resources={resources} onClose={() => {}} onQueued={() => {}} />)
    fireEvent.change(screen.getByLabelText('Copy settings from'), {target: {value: 'ms-01-cloud-it'}})
    fireEvent.change(screen.getAllByLabelText('Name')[0], {target: {value: 'ms-01-cloud-se'}})
    expect(screen.getByLabelText('Proxmox connection')).toHaveValue('pve')
    fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
    fireEvent.change(screen.getByLabelText('First VM ID'), {target: {value: '700'}})
    fireEvent.change(screen.getByLabelText('First node IP'), {target: {value: '192.168.175.20'}})
    fireEvent.change(screen.getByLabelText('Gateway'), {target: {value: '192.168.175.254'}})
    for (let step = 0; step < 3; step++) fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
    fireEvent.click(screen.getByRole('button', {name: 'Add cluster'}))
    await waitFor(() => expect(request).toHaveBeenCalledWith('/kubernetes-clusters/env/members', expect.anything(), 'token'))
    const body = JSON.parse(String(vi.mocked(request).mock.calls.at(-1)![1]!.body))
    expect(body).toMatchObject({name: 'ms-01-cloud-se', connectionId: 'pve', templateId: 'tpl-pve', baseVMID: 700, machineStorages: {'ms-01-cloud-se-app-1': 'fast'}})
    expect(body.clusterId).not.toBe(9)
    expect(body.podCIDR).not.toBe('10.72.0.0/16')
    expect(body.applicationPools).toHaveLength(1)
    expect(body.applicationPools[0]).toMatchObject({name: 'app', count: 1, capacity: {cores: 26, memoryMiB: 40960, diskGiB: 100}, labels: {tier: 'cloud'}})
    expect(body.machineNodes).toMatchObject({'ms-01-cloud-se-app-1': 'pve4', 'ms-01-cloud-se-control-plane-1': 'pve3'})
  })
  it('offers to discard only a failed addition', () => {
    const failed = {...environment, status: 'maintenance-failed', recreationPipelineRunId: 'run'} as ManagedResource
    const { rerender } = render(<ClusterMaintenance resource={failed} runs={[{id: 'run', name: 'Maintain ms-01: add ms-01-cluster-07', status: 'failed'} as PipelineRun]} session={session} />)
    expect(screen.getByRole('button', {name: 'Discard added cluster'})).toBeEnabled()
    rerender(<ClusterMaintenance resource={failed} runs={[{id: 'run', name: 'Maintain ms-01', status: 'failed'} as PipelineRun]} session={session} />)
    expect(screen.queryByRole('button', {name: 'Discard added cluster'})).toBeNull()
  })
})
