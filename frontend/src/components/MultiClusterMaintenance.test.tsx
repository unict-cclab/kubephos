import {fireEvent, render, screen, waitFor, within} from '@testing-library/react'
import {beforeAll, beforeEach, expect, it, vi} from 'vitest'
import {request} from '../api'
import {continuesFailedChange} from '../clusterRetry'
import type {ManagedResource, PipelineRun, Session} from '../types'
import {ClusterMaintenance} from './ClusterMaintenance'
import {latencyLinks, latencyValues, parseLatency} from './MultiClusterDialogs'

beforeAll(() => {HTMLDialogElement.prototype.showModal = function() {this.setAttribute('open', '')}; HTMLDialogElement.prototype.close = function() {this.removeAttribute('open')}})
vi.mock('../api', () => ({request: vi.fn()}))
beforeEach(() => {vi.mocked(request).mockReset(); vi.mocked(request).mockResolvedValue({} as never)})

const small = {cores: 2, memoryMiB: 4096, diskGiB: 20}
const member = (name: string, connectionId: string) => ({name, connectionId, clusterId: 1, controlPlanes: 1, controlPlaneCapacity: small, managementPool: {name: 'management', count: 1, zones: [name], capacity: small}, applicationPools: [{name: 'app', count: 1, zones: [name], capacity: small}], machineNodes: {[`${name}-control-plane-1`]: 'minis05', [`${name}-management-1`]: 'minis05', [`${name}-app-1`]: 'minis05'}})
const fleet = {id: 'fleet', name: 'fleet', kind: 'kubernetes-cluster', status: 'ready', updatedAt: '2026-12-22T10:00:00Z', spec: {mode: 'multi', networking: 'cilium', name: 'fleet', members: [member('milano', 'minis'), member('roma', 'minis'), member('cloud', 'polo')], latency: {links: [{clusters: ['roma', 'milano'], rttMilliseconds: 10}], crossConnectionRttMilliseconds: 0.9}}} as unknown as ManagedResource
const session = {user: {role: 'admin'}, csrfToken: 'csrf'} as Session
const lastRequest = () => {const [path, options] = vi.mocked(request).mock.calls.at(-1)!; return {path, method: options?.method, body: options?.body ? JSON.parse(String(options.body)) : undefined}}

it('changes the server, storage and resources of one cluster of an environment', async () => {
  render(<ClusterMaintenance resource={fleet} runs={[]} session={session} />)
  fireEvent.click(screen.getByRole('button', {name: 'Edit'}))
  fireEvent.click(screen.getByRole('button', {name: 'VM resources'}))
  fireEvent.click(screen.getByRole('tab', {name: 'roma'}))
  fireEvent.change(screen.getByLabelText('roma app cores'), {target: {value: '8'}})
  fireEvent.change(screen.getByLabelText('roma app diskGiB'), {target: {value: '32'}})
  fireEvent.click(screen.getByRole('button', {name: 'VM placement'}))
  fireEvent.click(screen.getByRole('tab', {name: 'roma'}))
  fireEvent.change(screen.getByLabelText('roma-app-1 Proxmox server'), {target: {value: 'minis02'}})
  fireEvent.change(screen.getByLabelText('roma-app-1 Disk storage'), {target: {value: 'local-disk'}})
  fireEvent.click(screen.getByRole('button', {name: 'Review'}))
  const summary = within(screen.getByRole('region', {name: 'Maintenance summary'}))
  expect(summary.getByText(/VMs to migrate/)).toHaveTextContent('1 VMs to migrate')
  expect(summary.getByText(/disks to move/)).toHaveTextContent('1 disks to move')
  expect(summary.getByText(/VMs to resize/)).toHaveTextContent('1 VMs to resize and restart')
  fireEvent.click(screen.getByRole('button', {name: 'Save changes'}))
  await waitFor(() => expect(request).toHaveBeenCalled())
  expect(lastRequest()).toEqual({path: '/kubernetes-clusters/fleet/reconfigure', method: 'POST', body: {members: [{
    name: 'roma', applicationPools: [{name: 'app', count: 1, zones: ['roma'], capacity: {cores: 8, memoryMiB: 4096, diskGiB: 32}}],
    machineNodes: {'roma-control-plane-1': 'minis05', 'roma-management-1': 'minis05', 'roma-app-1': 'minis02'}, machineStorages: {'roma-app-1': 'local-disk'}, newVMIDStart: 0, newAddressStart: ''
  }]}})
  expect(await screen.findByText('Cluster maintenance queued')).toBeInTheDocument()
})

it('refuses smaller disks and asks to confirm removed nodes', () => {
  render(<ClusterMaintenance resource={{...fleet, spec: {...fleet.spec, members: [{...member('milano', 'minis'), applicationPools: [{name: 'app', count: 2, zones: ['milano'], capacity: small}]}, member('roma', 'minis')]}} as unknown as ManagedResource} runs={[]} session={session} />)
  fireEvent.click(screen.getByRole('button', {name: 'Edit'}))
  expect(screen.getByLabelText('milano app diskGiB')).toHaveAttribute('min', '20')
  fireEvent.change(screen.getByLabelText('milano app nodes'), {target: {value: '1'}})
  fireEvent.click(screen.getByRole('button', {name: 'Review'}))
  expect(screen.getByText('milano-app-2')).toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Save changes'})).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox', {name: /Confirm removal/}))
  expect(screen.getByRole('button', {name: 'Save changes'})).toBeEnabled()
})

it('removes one cluster only after a confirmation', async () => {
  render(<ClusterMaintenance resource={fleet} runs={[]} session={session} />)
  fireEvent.click(screen.getByRole('button', {name: 'Remove cluster'}))
  const dialog = within(screen.getByRole('combobox', {name: 'Cluster'}).closest('form')!)
  expect(dialog.getByRole('button', {name: 'Remove cluster'})).toBeDisabled()
  fireEvent.change(dialog.getByRole('combobox', {name: 'Cluster'}), {target: {value: 'cloud'}})
  expect(dialog.getByRole('button', {name: 'Remove cluster'})).toBeDisabled()
  fireEvent.click(dialog.getByRole('checkbox', {name: 'Delete cloud and its data'}))
  fireEvent.click(dialog.getByRole('button', {name: 'Remove cluster'}))
  await waitFor(() => expect(lastRequest()).toEqual({path: '/kubernetes-clusters/fleet/members/cloud', method: 'DELETE', body: undefined}))
})

it('offers no removal when only two clusters are left', () => {
  render(<ClusterMaintenance resource={{...fleet, spec: {...fleet.spec, members: [member('milano', 'minis'), member('roma', 'minis')]}} as unknown as ManagedResource} runs={[]} session={session} />)
  expect(screen.queryByRole('button', {name: 'Remove cluster'})).toBeNull()
})

it('shows one cell per pair and sends those with a number', async () => {
  render(<ClusterMaintenance resource={fleet} runs={[]} session={session} />)
  fireEvent.click(screen.getByRole('button', {name: 'Latency'}))
  const table = within(screen.getByRole('table', {name: 'Round trip time between clusters (ms)'}))
  expect(table.getAllByRole('spinbutton')).toHaveLength(3)
  // The saved pair was written as roma, milano.
  expect(table.getByLabelText('milano – roma (ms)')).toHaveValue(10)
  fireEvent.change(table.getByLabelText('milano – cloud (ms)'), {target: {value: '2.5'}})
  fireEvent.click(screen.getByRole('button', {name: 'Apply latency'}))
  await waitFor(() => expect(lastRequest()).toEqual({path: '/kubernetes-clusters/fleet/latency', method: 'PUT', body: {links: [{clusters: ['milano', 'roma'], rttMilliseconds: 10}, {clusters: ['milano', 'cloud'], rttMilliseconds: 2.5}], crossConnectionRttMilliseconds: 0.9}}))
})

it('fills the table from a pasted list and keeps the other cells', () => {
  render(<ClusterMaintenance resource={fleet} runs={[]} session={session} />)
  fireEvent.click(screen.getByRole('button', {name: 'Latency'}))
  fireEvent.click(screen.getByText('Paste a list'))
  fireEvent.change(screen.getByLabelText('List of latencies'), {target: {value: 'cloud milano 2\nroma, cloud, 11\n'}})
  fireEvent.click(screen.getByRole('button', {name: 'Fill the table'}))
  expect(screen.getByText('2 pairs filled in the table.')).toBeInTheDocument()
  expect(['milano – roma', 'milano – cloud', 'roma – cloud'].map(pair => (screen.getByLabelText(`${pair} (ms)`) as HTMLInputElement).value)).toEqual(['10', '2', '11'])
  fireEvent.change(screen.getByLabelText('List of latencies'), {target: {value: 'milano torino 3'}})
  fireEvent.click(screen.getByRole('button', {name: 'Fill the table'}))
  expect(screen.getAllByText('Line 1: the environment has no cluster torino.').length).toBeGreaterThan(0)
  expect(request).not.toHaveBeenCalled()
})

it('stops adding latency to a pair whose cell is cleared', () => {
  const names = ['milano', 'roma', 'cloud']
  const values = latencyValues(names, [{clusters: ['roma', 'milano'], rttMilliseconds: 10}, {clusters: ['roma', 'gone'], rttMilliseconds: 5}])
  expect(values).toEqual({'milano roma': '10'})
  expect(latencyLinks(names, {...values, 'milano roma': ''})).toEqual([])
})

it('explains which line of a pasted list is wrong', () => {
  const names = ['milano', 'roma', 'cloud']
  for (const [text, message] of [['milano torino 3', 'Line 1: the environment has no cluster torino.'], ['milano roma 3\nroma milano 4', 'Line 2: roma and milano are already above.'], ['milano roma x', 'Line 1: the round trip time must be between 0 and 10000 ms.'], ['milano milano 1', 'Line 1: write two different clusters.'], ['milano', 'Line 1: write two clusters and the milliseconds, for example milano roma 10.']]) {
    expect(() => parseLatency(text, names)).toThrow(message)
  }
})

it('tells a change that continues from a creation that starts over', () => {
  const failed = {...fleet, status: 'maintenance-failed', recreationPipelineRunId: 'run'} as ManagedResource
  const run = (name: string) => [{id: 'run', name} as PipelineRun]
  for (const name of ['Maintain fleet: change roma', 'Maintain fleet: remove cloud (retry)', 'Maintain fleet: change latency', 'Maintain fleet: discard cloud']) expect(continuesFailedChange(failed, run(name))).toBe(true)
  for (const name of ['Maintain fleet: add cloud', 'Maintain fleet', 'Recreate fleet']) expect(continuesFailedChange(failed, run(name))).toBe(false)
  expect(continuesFailedChange(fleet, run('Maintain fleet: change roma'))).toBe(false)
})

it('keeps autoscaling independent for identically named pools in different members',async()=>{
 const state={items:[],events:[],pools:(fleet.spec.members as unknown as {name:string}[]).map(member=>({member:member.name,pool:'app',count:1,maximum:10}))}
 vi.mocked(request).mockImplementation(async(path,options)=>{
  if(path==='/catalog/cluster-autoscalers')return {items:[{id:'policy',name:'Pending pods',kind:'pending-pods',parameters:{}}]} as never
  if(path==='/cluster-components')return {items:[],defaults:{flannel:[],cilium:[]}} as never
  if(options?.method==='PUT')return {...state,items:[{...JSON.parse(String(options.body)),revision:1}]} as never
  return state as never
 })
 render(<ClusterMaintenance resource={fleet} runs={[]} session={session}/>)
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'roma'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Autoscaling'}))
 fireEvent.click(await screen.findByRole('checkbox',{name:'Autoscaling'}))
 fireEvent.change(screen.getByRole('combobox',{name:'Policy'}),{target:{value:'policy'}})
 fireEvent.click(screen.getByRole('tab',{name:'milano'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Autoscaling'}))
 expect(screen.getByRole('checkbox',{name:'Autoscaling'})).not.toBeChecked()
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 expect(screen.getByRole('table',{name:'Autoscaling changes'})).toHaveTextContent('roma · app')
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.filter(([,options])=>options?.method==='PUT')).toHaveLength(1))
 const call=vi.mocked(request).mock.calls.find(([,options])=>options?.method==='PUT')!
 expect(JSON.parse(String(call[1]!.body))).toMatchObject({member:'roma',pool:'app',enabled:true,policyId:'policy'})
})

it('allows adding and removing member pools with an autoscaling draft',async()=>{
 const state={items:[],events:[],pools:(fleet.spec.members as unknown as {name:string}[]).map(member=>({member:member.name,pool:'app',count:1,maximum:10}))}
 vi.mocked(request).mockImplementation(async path=>(path==='/catalog/cluster-autoscalers'?{items:[]}:path==='/cluster-components'?{items:[],defaults:{flannel:[],cilium:[]}}:state) as never)
 render(<ClusterMaintenance resource={fleet} runs={[]} session={session}/>)
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Autoscaling'}))
 fireEvent.click(await screen.findByRole('checkbox',{name:'Autoscaling'}))
 expect(screen.getByRole('button',{name:'Add pool'})).toBeEnabled()
 expect(screen.getByRole('button',{name:'Remove pool app'})).toBeEnabled()
 fireEvent.click(screen.getByRole('button',{name:'Add pool'}))
 expect(screen.getByRole('tab',{name:'pool-2'})).toHaveAttribute('aria-selected','true')
 fireEvent.click(screen.getByRole('button',{name:'Remove pool pool-2'}))
 expect(screen.queryByRole('tab',{name:'pool-2'})).not.toBeInTheDocument()
})
