import {request} from '../api'
import {fireEvent, render, screen, waitFor, within} from '@testing-library/react'
import {beforeAll, describe, expect, it, vi} from 'vitest'
import {ClusterMaintenance} from './ClusterMaintenance'
import type {ManagedResource, Session, PipelineRun} from '../types'
beforeAll(() => {HTMLDialogElement.prototype.showModal = function() {this.setAttribute('open', '')}; HTMLDialogElement.prototype.close = function() {this.removeAttribute('open')}})
vi.mock('../api', () => ({request: vi.fn()}))
const resource = {updatedAt:'2026-11-05T10:00:00Z',id: 'cluster', name: 'k3s', kind: 'kubernetes-cluster', status: 'ready', spec: {name: 'k3s', controlPlanes: 1, managementPool: {name: 'management', count: 1}, applicationPools: [{name: 'edge', count: 2, zones: ['zone-a'], capacity: {cores: 2, memoryMiB: 4096, diskGiB: 80}}], machineNodes: {'k3s-control-plane-1': 'pve', 'k3s-management-1': 'pve', 'k3s-edge-1': 'pve', 'k3s-edge-2': 'pve'}}} as unknown as ManagedResource
const session = {user: {role: 'admin'}} as Session
describe('Cluster maintenance', () => {
  it('keeps protected pool sizes fixed while allowing migration and application scaling', () => {
    render(<ClusterMaintenance resource={resource} runs={[]} session={session} />)
    fireEvent.click(screen.getByRole('button', {name: 'Edit'}))
    fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
    fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
    expect(screen.queryByLabelText('management nodes')).toBeNull()
    expect(screen.queryByLabelText('control-plane nodes')).toBeNull()
    expect(screen.getByLabelText('k3s-control-plane-1 Proxmox server')).toBeEnabled()
    fireEvent.change(screen.getByLabelText('edge nodes'), {target: {value: '3'}})
    expect(screen.getByLabelText('k3s-edge-3 Proxmox server')).toBeInTheDocument()
    expect(screen.getByLabelText('First new VMID')).toBeRequired()
    fireEvent.click(screen.getByRole('button', {name: 'Remove pool edge'}))
    expect(screen.getByText(/Confirm removal of these nodes/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button',{name:'Review'}))
    expect(screen.getByRole('button', {name: 'Save changes'})).toBeDisabled()
  })
  it('blocks maintenance while an experiment is queued', () => {
    render(<ClusterMaintenance resource={resource} runs={[{id: 'run', clusterResourceId: 'cluster', status: 'queued'} as PipelineRun]} session={session} />)
    fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
    expect(screen.getByLabelText('edge nodes')).toBeDisabled()
    expect(screen.getByLabelText('k3s-edge-1 Proxmox server')).toBeDisabled()
    expect(screen.getByRole('button',{name:'Add pool'})).toBeDisabled()
  })
})

it('edits an existing label while an experiment runs using only pool settings',async()=>{
 const current={...resource,spec:{...resource.spec,applicationPools:[{...(resource.spec.applicationPools as Record<string,unknown>[])[0],labels:{hardware:'cpu'}}]}}
 vi.mocked(request).mockResolvedValue({...current,updatedAt:'2026-11-05T10:01:00Z'})
 render(<ClusterMaintenance resource={current} runs={[{clusterResourceId:'cluster',status:'running'} as PipelineRun]} session={session}/>)
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 expect(screen.getByLabelText('edge nodes')).toBeDisabled()
 fireEvent.change(screen.getByLabelText('Label value 1'),{target:{value:'gpu'}})
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 await waitFor(()=>expect(request).toHaveBeenCalled())
 const options=vi.mocked(request).mock.calls.at(-1)![1]!
 const body=JSON.parse(String(options.body))
 expect(body).toEqual({updatedAt:current.updatedAt,poolSettings:[{pool:'edge',labels:{hardware:'gpu'},taints:[]}]})
 expect(body.applicationPools).toBeUndefined()
})

it('keeps protected-pool labels and taints inside the selected pool without duplicate disclosure panels',()=>{
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 expect(screen.getByRole('tab',{name:'Master'})).toHaveAttribute('aria-selected','true')
 fireEvent.click(screen.getByRole('tab',{name:'Labels'}))
 expect(screen.getByRole('table',{name:'Default labels'})).toHaveTextContent('control-plane')
 expect(screen.queryByRole('button',{name:'Labels and taints'})).not.toBeInTheDocument()
 fireEvent.click(screen.getByRole('tab',{name:'Management'}))
 fireEvent.click(screen.getByRole('tab',{name:'Labels'}))
 expect(screen.getAllByRole('table',{name:'Default labels'})).toHaveLength(1)
 expect(screen.getByRole('table',{name:'Default labels'})).toHaveTextContent('management')
 fireEvent.click(screen.getByRole('tab',{name:'Taints'}))
 expect(screen.queryByRole('table',{name:'Default taints'})).not.toBeInTheDocument()
 expect(within(screen.getByRole('tabpanel',{name:'Taints'})).getByText('None')).toBeVisible()
})

it('reveals an invalid label in its wizard step and nested tabs before submitting',()=>{
 const current={...resource,spec:{...resource.spec,applicationPools:[{...(resource.spec.applicationPools as Record<string,unknown>[])[0],labels:{hardware:'cpu'}}]}}
 render(<ClusterMaintenance resource={current} runs={[]} session={session}/>)
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 fireEvent.change(screen.getByLabelText('Label key 1'),{target:{value:'kubephos.dev/role'}})
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 expect(screen.getByRole('tab',{name:'Pools'})).toHaveAttribute('aria-selected','true')
 expect(screen.getByRole('textbox',{name:'Label key 1'})).toBeVisible()
 expect((screen.getByLabelText('Label key 1') as HTMLInputElement).validity.valid).toBe(false)
})

it('keeps the new pool name field focused while its name is typed', () => {
 render(<ClusterMaintenance resource={resource} runs={[]} session={session} />)
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 fireEvent.click(screen.getByRole('button',{name:'Add pool'}))
 const field = screen.getByLabelText('Pool 2 name') as HTMLInputElement
 field.focus()
 for (const value of ['g', 'gp', 'gpu']) fireEvent.change(screen.getByLabelText('Pool 2 name'), {target: {value}})
 // Keying the pool settings by name remounted them on every keystroke and dropped the focus.
 expect(screen.getByLabelText('Pool 2 name')).toBe(field)
 expect(document.activeElement).toBe(field)
 expect(field.value).toBe('gpu')
})

it.each([['single cluster', {}], ['multi cluster environment', {mode: 'multi', networking: 'cilium'}]])('changes the components of a %s', async (_, mode) => {
  const catalog = {items: [{id: 'prometheus', title: 'Prometheus', description: '', core: true}, {id: 'headlamp', title: 'Headlamp', description: '', core: false}, {id: 'jaeger', title: 'Jaeger', description: '', core: false}], defaults: {flannel: ['prometheus', 'headlamp', 'jaeger'], cilium: ['prometheus', 'headlamp', 'jaeger']}}
  vi.mocked(request).mockReset()
  vi.mocked(request).mockImplementation(async path => (path === '/cluster-components' ? catalog : resource) as never)
  render(<ClusterMaintenance resource={{...resource, spec: {...resource.spec, ...mode, components: ['prometheus', 'headlamp']}}} runs={[]} session={session} />)
  fireEvent.click(screen.getByRole('button', {name: 'Edit'}))
  fireEvent.click(screen.getByRole('button', {name: 'Components'}))
  const jaeger = await screen.findByRole('checkbox', {name: /Jaeger/})
  expect(jaeger).not.toBeChecked()
  fireEvent.click(jaeger)
  fireEvent.click(screen.getByRole('button', {name: 'Review'}))
  fireEvent.click(screen.getByRole('button', {name: 'Save changes'}))
  await waitFor(() => expect(request).toHaveBeenCalledWith('/kubernetes-clusters/cluster/components', {method: 'POST', body: JSON.stringify({components: ['prometheus', 'headlamp', 'jaeger']})}, undefined))
  expect(await screen.findByText('Cluster maintenance queued')).toBeInTheDocument()
})


const scalingState={items:[],events:[],pools:[{member:'',pool:'edge',count:2,maximum:10}]}
const scalingPolicy={id:'policy',name:'Pending pods',kind:'pending-pods',parameters:{}}
function mockScaling(){
 vi.mocked(request).mockReset()
 vi.mocked(request).mockImplementation(async(path,options)=>{
  if(path==='/catalog/cluster-autoscalers')return {items:[scalingPolicy]} as never
  if(path==='/cluster-components')return {items:[],defaults:{flannel:[],cilium:[]}} as never
  if(options?.method==='PUT')return {...scalingState,items:[{...JSON.parse(String(options.body)),revision:1}]} as never
  return scalingState as never
 })
}
function openPoolAutoscaling(){
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Autoscaling'}))
}
it('edits autoscaling under the application pool, with one wizard save during experiments',async()=>{
 mockScaling()
 const {container}=render(<ClusterMaintenance resource={resource} runs={[{clusterResourceId:'cluster',status:'running'} as PipelineRun]} session={session}/>)
 expect(screen.queryByRole('button',{name:'Components'})).not.toBeInTheDocument()
 openPoolAutoscaling()
 const checkbox=await screen.findByRole('checkbox',{name:'Autoscaling'})
 expect(checkbox).toBeEnabled()
 expect(container.querySelector('form form')).toBeNull()
 expect(screen.queryByRole('tablist',{name:'Cluster edit sections'})).not.toBeInTheDocument()
 fireEvent.click(checkbox)
 fireEvent.change(screen.getByRole('combobox',{name:'Policy'}),{target:{value:'policy'}})
 expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='PUT')).toBe(false)
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([path,options])=>path==='/kubernetes-clusters/cluster/autoscaling'&&options?.method==='PUT')).toBe(true))
 expect(vi.mocked(request).mock.calls.some(([path])=>path.endsWith('/reconfigure'))).toBe(false)
})
it('keeps unsaved pool changes when switching wizard steps',async()=>{
 mockScaling()
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 fireEvent.click(screen.getByRole('button',{name:'Edit'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 fireEvent.click(screen.getByRole('tab',{name:'Pools'}))
 fireEvent.change(screen.getByLabelText('edge nodes'),{target:{value:'3'}})
 fireEvent.click(screen.getByRole('button',{name:'Components'}))
 fireEvent.click(screen.getByRole('button',{name:'Node pools'}))
 expect(screen.getByLabelText('edge nodes')).toHaveValue(3)
})
it('shows Recreate cluster directly without a More menu',()=>{
 const recreate=vi.fn()
 render(<ClusterMaintenance resource={resource} runs={[]} session={session} recreate={{label:'Recreate cluster',disabled:false,run:recreate}}/>)
 expect(screen.queryByText('More')).not.toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'Recreate cluster'}))
 expect(recreate).toHaveBeenCalledOnce()
})
it('reveals invalid autoscaling bounds in the pool before saving',async()=>{
 mockScaling()
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 openPoolAutoscaling()
 fireEvent.click(await screen.findByRole('checkbox',{name:'Autoscaling'}))
 fireEvent.change(screen.getByRole('spinbutton',{name:'Minimum nodes'}),{target:{value:'0'}})
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 expect(screen.getByRole('spinbutton',{name:/^Minimum nodes/})).toBeVisible()
 expect((screen.getByRole('spinbutton',{name:/^Minimum nodes/}) as HTMLInputElement).validity.valid).toBe(false)
 expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='PUT')).toBe(false)
})

it('does not apply active-pool capacity bounds to a disabled autoscaling policy',async()=>{
 mockScaling()
 vi.mocked(request).mockImplementation(async path=>{
  if(path==='/catalog/cluster-autoscalers')return {items:[scalingPolicy]} as never
  if(path==='/cluster-components')return {items:[],defaults:{flannel:[],cilium:[]}} as never
  return {...scalingState,pools:[{member:'',pool:'edge',count:2,maximum:3}],items:[{member:'',pool:'edge',enabled:false,policyId:'',minNodes:1,maxNodes:12,intervalSeconds:60,cooldownSeconds:300,parameters:{},revision:1}]} as never
 })
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 openPoolAutoscaling()
 const toggle=await screen.findByRole('checkbox',{name:'Autoscaling'})
 expect(screen.queryByRole('spinbutton',{name:'Maximum nodes'})).not.toBeInTheDocument()
 fireEvent.click(toggle)
 expect((screen.getByRole('spinbutton',{name:'Maximum nodes'}) as HTMLInputElement).validity.valid).toBe(false)
})

it('offers Pending Pods (Default) without a catalog policy and keeps pools disabled until saved',async()=>{
 mockScaling()
 vi.mocked(request).mockImplementation(async(path,options)=>{
  if(path==='/catalog/cluster-autoscalers')return {items:[]} as never
  if(path==='/cluster-components')return {items:[],defaults:{flannel:[],cilium:[]}} as never
  if(options?.method==='PUT')return {...scalingState,items:[{...JSON.parse(String(options.body)),revision:1}]} as never
  return scalingState as never
 })
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 openPoolAutoscaling()
 const toggle=await screen.findByRole('checkbox',{name:'Autoscaling'})
 expect(screen.queryByRole('combobox',{name:'Policy'})).not.toBeInTheDocument()
 expect(toggle).not.toBeChecked()
 fireEvent.click(toggle)
 const policy=screen.getByRole('combobox',{name:'Policy'})
 expect(policy).toHaveValue('pending-pods-default')
 expect(screen.getByRole('option',{name:'Pending Pods (Default)'})).toBeInTheDocument()
 expect(screen.queryByText('Current nodes')).not.toBeInTheDocument()
 expect(screen.queryByText('Configured nodes')).not.toBeInTheDocument()
 expect(vi.mocked(request).mock.calls.every(([,options])=>!options?.method)).toBe(true)
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='PUT')).toBe(true))
 const call=vi.mocked(request).mock.calls.find(([,options])=>options?.method==='PUT')!
 expect(JSON.parse(String(call[1]!.body))).toMatchObject({pool:'edge',enabled:true,policyId:'pending-pods-default'})
})

it('keeps add, remove and resize available after enabling autoscaling in the draft',async()=>{
 mockScaling()
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 openPoolAutoscaling()
 fireEvent.click(await screen.findByRole('checkbox',{name:'Autoscaling'}))
 expect(screen.getByRole('button',{name:'Add pool'})).toBeEnabled()
 expect(screen.getByRole('button',{name:'Remove pool edge'})).toBeEnabled()
 fireEvent.click(screen.getByRole('tab',{name:'Properties'}))
 expect(screen.getByLabelText('edge nodes')).toBeEnabled()
 fireEvent.change(screen.getByLabelText('edge nodes'),{target:{value:'3'}})
 fireEvent.click(screen.getByRole('tab',{name:'Autoscaling'}))
 expect(screen.getByRole('checkbox',{name:'Autoscaling'})).toBeEnabled()
 fireEvent.change(screen.getByRole('spinbutton',{name:/^Maximum nodes/}),{target:{value:'4'}})
 fireEvent.click(screen.getByRole('button',{name:'VM placement'}))
 fireEvent.change(screen.getByLabelText('First new VMID'),{target:{value:'200'}})
 fireEvent.change(screen.getByLabelText('First new IPv4 address'),{target:{value:'192.0.2.20'}})
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([path,options])=>path.endsWith('/reconfigure')&&options?.method==='POST')).toBe(true))
 const call=vi.mocked(request).mock.calls.find(([path,options])=>path.endsWith('/reconfigure')&&options?.method==='POST')!
 expect(JSON.parse(String(call[1]!.body))).toMatchObject({applicationPools:[{name:'edge',count:3}],poolAutoscaling:[{pool:'edge',enabled:true,maxNodes:4}]})
 expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='PUT')).toBe(false)
})

it('does not validate hidden autoscaling options after it is disabled',async()=>{
 mockScaling()
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 openPoolAutoscaling()
 const toggle=await screen.findByRole('checkbox',{name:'Autoscaling'})
 fireEvent.click(toggle)
 fireEvent.change(screen.getByRole('spinbutton',{name:'Minimum nodes'}),{target:{value:'0'}})
 fireEvent.click(toggle)
 expect(screen.queryByRole('spinbutton',{name:/Minimum nodes/})).not.toBeInTheDocument()
 expect(screen.queryByRole('combobox',{name:'Policy'})).not.toBeInTheDocument()
 fireEvent.click(screen.getByRole('tab',{name:'Properties'}))
 fireEvent.change(screen.getByLabelText('edge nodes'),{target:{value:'1'}})
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('checkbox',{name:/Confirm removal/}))
 expect(screen.getByRole('button',{name:'Save changes'})).toBeEnabled()
})

it('raises a pool minimum above its current size and adjusts the maximum without a manual resize',async()=>{
 mockScaling()
 render(<ClusterMaintenance resource={resource} runs={[]} session={session}/>)
 openPoolAutoscaling()
 fireEvent.click(await screen.findByRole('checkbox',{name:'Autoscaling'}))
 fireEvent.change(screen.getByRole('spinbutton',{name:'Minimum nodes'}),{target:{value:'3'}})
 expect(screen.getByRole('spinbutton',{name:'Maximum nodes'})).toHaveValue(3)
 expect((screen.getByRole('spinbutton',{name:'Minimum nodes'}) as HTMLInputElement).validity.valid).toBe(true)
 fireEvent.click(screen.getByRole('button',{name:'Review'}))
 fireEvent.click(screen.getByRole('button',{name:'Save changes'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='PUT')).toBe(true))
 const call=vi.mocked(request).mock.calls.find(([,options])=>options?.method==='PUT')!
 expect(JSON.parse(String(call[1]!.body))).toMatchObject({pool:'edge',enabled:true,minNodes:3,maxNodes:3})
 expect(vi.mocked(request).mock.calls.some(([path])=>path.endsWith('/reconfigure'))).toBe(false)
})
