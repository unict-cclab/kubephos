import {fireEvent, render, screen, within} from '@testing-library/react'
import {createElement} from 'react'
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {request} from '../api'
import type {ManagedResource, Pipeline, PipelineRun, Session} from '../types'
import {ResourceDetailsPage} from './ResourceDetailsDialog'

vi.mock('../api', () => ({request: vi.fn()}))

const componentCatalog = {defaults: {}, items: [{id: 'prometheus', dashboards: [{name: 'Grafana', port: 32000}]}, {id: 'headlamp', dashboards: [{name: 'Headlamp', port: 30003}]}]}
// Serves the cluster component catalog and the given responses by path.
function serve(responses: Record<string, unknown> = {}) {
  vi.mocked(request).mockImplementation((async (path: string) => path === '/cluster-components' ? componentCatalog : responses[path]) as typeof request)
}

const resource: ManagedResource = {
  id: 'cluster_01',
  workspaceId: 'ws_01',
  name: 'Research cluster',
  kind: 'kubernetes-cluster',
  provider: 'proxmox',
  status: 'ready',
  validation: {valid: true, issues: []},
  spec: {
    name: 'k3s', scrapeInterval: '5s', retention: '7d', managedProfile: 'managed', addressStart: '192.0.2.10', controlPlanes: 1,
    controlPlaneZones: ['zone-a'], controlPlaneCapacity: {cores: 4, memoryMiB: 8192, diskGiB: 80},
    managementPool: {name: 'management', count: 1, zones: ['zone-a'], capacity: {cores: 2, memoryMiB: 4096, diskGiB: 40}},
    applicationPools: [{name: 'apps', count: 2, zones: ['zone-b'], capacity: {cores: 4, memoryMiB: 8192, diskGiB: 80}}],
    machineNodes: {'k3s-control-plane-1': 'pve', 'k3s-management-1': 'pve', 'k3s-apps-1': 'pve', 'k3s-apps-2': 'pve-2'},
    customSetting: 'retained', kubeconfig: 'private'
  },
  createdAt: '2026-09-15T00:00:00Z',
  updatedAt: '2026-09-15T00:00:00Z'
}

describe('resource detail', () => {
  beforeEach(() => serve())
  afterEach(() => vi.clearAllMocks())

  it('shows standalone VM resources, activity and protected SSH access consistently', () => {
    const vm={...resource,id:'vm_01',name:'vm-01',kind:'vm',spec:{templateId:'template',node:'pve-2',address:'192.0.2.20',vmid:201,cores:2,memoryMiB:2048,diskGiB:32}}
    const template={...resource,id:'template',kind:'machine-template',spec:{sshUser:'ubuntu'}}
    render(createElement(ResourceDetailsPage,{resource:vm,resources:[template],connections:[],workspaces:[],runs:[],session:{authenticated:true,user:{role:'admin'}} as Session,close:()=>{},openOperation:()=>{}}))
    expect(screen.getByRole('heading',{name:'vm-01'})).toBeInTheDocument()
    expect(screen.getByRole('button',{name:'Activity'})).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button',{name:'Access'}))
    expect(screen.getByText('ubuntu')).toBeInTheDocument()
    expect(screen.getByText('192.0.2.20')).toBeInTheDocument()
    expect(screen.getByRole('link',{name:'Download SSH key'})).toHaveAttribute('href','/api/v1/infrastructure-services/vm_01/ssh-key')
  })

  it('shows only form values for infrastructure resources', () => {
    const template = {...resource, id: 'template_01', name: 'Ubuntu template', kind: 'machine-template', connectionId: 'connection_01', spec: {node: 'pve-1', vmid: 9000, datastore: 'local-lvm', sourceImage: 'ubuntu-24.04'}}
    render(createElement(ResourceDetailsPage, {resource: template, close: () => {}, connections: [{id: 'connection_01', name: 'Lab Proxmox', provider: 'proxmox', pluginId: 'proxmox', createdAt: '', updatedAt: ''}], workspaces: [], resources: [template], runs: [], session: {authenticated: true} as Session, openOperation: () => {}}))

    expect(screen.getByText('Lab Proxmox')).toBeInTheDocument()
    expect(screen.getByText('pve-1')).toBeInTheDocument()
    expect(screen.getByText('9000')).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Overview'})).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Activity'})).toBeInTheDocument()
    expect(screen.queryByText('Dependencies')).not.toBeInTheDocument()
    expect(screen.queryByText('Environment')).not.toBeInTheDocument()
  })

  it('separates dashboards, access, activity and configuration', async () => {
    render(createElement(ResourceDetailsPage, {resource, close: () => {}, connections: [], workspaces: [], resources: [resource], runs: [], session: {authenticated: true} as Session, openOperation: () => {}}))

    expect(await screen.findByRole('link', {name: /Grafana/})).toBeInTheDocument()
    expect(screen.getByRole('link', {name: /Headlamp/})).toHaveAttribute('href', 'http://192.0.2.10:30003')
    expect(screen.getByText('Topology')).toBeInTheDocument()
    const topology = within(screen.getByRole('table', {name: 'Cluster topology'}))
    expect(topology.getByRole('columnheader', {name: 'Memory (MiB)'})).toBeInTheDocument()
    expect(topology.getByRole('cell', {name: 'Control plane'})).toBeInTheDocument()
    expect(topology.getByRole('columnheader', {name: 'Proxmox server'})).toBeInTheDocument()
    expect(topology.getByRole('cell', {name: 'pve, pve-2'})).toBeInTheDocument()
    expect(screen.getByText('Last updated by')).toBeInTheDocument()
    const summary = within(screen.getByRole('region', {name: 'Cluster summary'}))
    expect(summary.getByText('Scraped every 5s · kept 7d')).toBeInTheDocument()
    expect(summary.getByText('1 control plane · 1 management · 2 application')).toBeInTheDocument()
    expect(summary.getByText('Nodes').nextElementSibling).toHaveTextContent('4')
    expect(summary.getByText('CPU').nextElementSibling).toHaveTextContent('14cores')
    expect(summary.getByText('Memory').nextElementSibling).toHaveTextContent('28GiB')
    expect(summary.getByText('pve, pve-2')).toBeInTheDocument()
    expect(screen.queryByText('Entered data')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', {name: 'Access'}))
    expect(screen.queryByRole('link', {name: /Grafana/})).not.toBeInTheDocument()
    expect(screen.getByText('Administrator access required')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', {name: 'Activity'}))
    expect(screen.getByText('Status')).toBeInTheDocument()
    expect(screen.queryByText('No issues')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', {name: 'Configuration'}))
    fireEvent.click(screen.getByRole('button',{name:'VM placement'}))
    const placement = screen.getByRole('table', {name: 'VM placement'})
    expect(within(placement).getByRole('cell', {name: 'k3s-control-plane-1'})).toBeInTheDocument()
    expect(within(placement).getByRole('cell', {name: 'k3s-apps-2'})).toBeInTheDocument()
    expect(within(placement).getByRole('cell', {name: 'pve-2'})).toBeInTheDocument()
    expect(screen.getByRole('button',{name:'General'})).toBeInTheDocument()
    expect(screen.getByRole('button',{name:'Node pools'})).toBeInTheDocument()
 expect(screen.getByText('5s')).toBeInTheDocument()
 expect(screen.getByText('7d')).toBeInTheDocument()
 expect(screen.getByRole('tab',{name:'Master',hidden:true})).toBeInTheDocument()
    expect(screen.getByRole('tab',{name:'Management',hidden:true})).toBeInTheDocument()
    expect(screen.getByText('Pools')).toBeInTheDocument()
    expect(screen.getByText('retained')).toBeInTheDocument()
    expect(screen.getByRole('button',{name:'General'})).toBeInTheDocument()
    expect(screen.getAllByText(/••••••••/)).toHaveLength(1)
  })

  it('keeps cluster recreation and kubeconfig in the detail page', () => {
    const recreate = vi.fn(async () => {})
    render(createElement(ResourceDetailsPage, {resource, close: () => {}, connections: [], workspaces: [], resources: [resource], runs: [], session: {authenticated: true, user: {id: 'admin', username: 'admin', role: 'admin'}} as Session, openOperation: () => {}, recreate}))
    fireEvent.click(screen.getByRole('button', {name: 'Recreate cluster'}))
    expect(recreate).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByRole('button', {name: 'Access'}))
    expect(screen.getByRole('link', {name: 'Download kubeconfig'})).toHaveAttribute('href', `/api/v1/kubernetes-clusters/${resource.id}/kubeconfig`)
  })

  it.each(['failed', 'recreation-failed', 'maintenance-failed'])('offers Retry for %s clusters', status => {
    const recreate = vi.fn(async () => {})
    const failed = {...resource, status, spec: {...resource.spec, mode: 'multi'}}
    render(createElement(ResourceDetailsPage, {resource: failed, close: () => {}, connections: [], workspaces: [], resources: [failed], runs: [], session: {authenticated: true, user: {id: 'admin', username: 'admin', role: 'admin'}} as Session, openOperation: () => {}, recreate}))
    fireEvent.click(screen.getByRole('button', {name: 'Retry'}))
    expect(recreate).toHaveBeenCalledOnce()
    expect(screen.queryByRole('button', {name: 'Recreate cluster'})).not.toBeInTheDocument()
  })

  it('prevents retrying while cluster provisioning is active', () => {
    const provisioning = {...resource, status: 'recreating'}
    render(createElement(ResourceDetailsPage, {resource: provisioning, close: () => {}, connections: [], workspaces: [], resources: [provisioning], runs: [], session: {authenticated: true, user: {id: 'admin', username: 'admin', role: 'admin'}} as Session, openOperation: () => {}, recreate: vi.fn()}))
    expect(screen.getByRole('button', {name: 'Recreate cluster'})).toBeDisabled()
  })

  it('renders credential-free access returned as null without crashing', async () => {
    serve({'/managed-resources/cluster_01/access': {items: [{name: 'Prometheus', url: 'http://192.0.2.10:32090', service: 'prometheus', credentials: null}]}})
    render(createElement(ResourceDetailsPage, {resource, close: () => {}, connections: [], workspaces: [], resources: [resource], runs: [], session: {authenticated: true, csrfToken: 'csrf', user: {id: 'admin', username: 'admin', role: 'admin'}} as Session, openOperation: () => {}}))

    fireEvent.click(screen.getByRole('button', {name: 'Access'}))
    fireEvent.click(screen.getByRole('button', {name: 'Reveal access'}))

    expect(await screen.findByText('No login required')).toBeInTheDocument()
    expect(screen.getByRole('link', {name: 'Open'})).toHaveAttribute('href', 'http://192.0.2.10:32090')
  })

  it('opens provisioning on the interactive lifecycle graph', () => {
    const provisioning = {...resource, status: 'provisioning', pipelineRunId: 'run_01'}
    const run: PipelineRun = {id: 'run_01', pipelineId: 'pipeline_01', workspaceId: resource.workspaceId, name: 'Provision', status: 'running', pipelineHash: 'hash', resultType: 'Cluster', resultVersion: '1', cancelRequested: false, createdAt: resource.createdAt, stages: [
      {id: 'stage_01', runId: 'run_01', position: 1, stageId: 'prepare', pluginId: 'p1', title: 'Prepare VM', status: 'succeeded', operationId: 'op_01'},
      {id: 'stage_02', runId: 'run_01', position: 2, stageId: 'install', pluginId: 'p2', title: 'Install Kubernetes', status: 'running', operationId: 'op_02'}
    ]}
    const pipeline: Pipeline = {id: 'pipeline_01', workspaceId: resource.workspaceId, name: 'Provision', description: '', definition: {stages: [{id: 'prepare', pluginId: 'p1', title: 'Prepare VM', spec: {}}, {id: 'install', pluginId: 'p2', title: 'Install Kubernetes', spec: {}, bindings: [{path: 'cluster', fromStage: 'prepare'}]}], result: {stage: 'install'}}, resolution: {stages: [], result: {type: 'Cluster', version: '1'}}, validation: {valid: true, issues: []}, hash: 'hash', createdAt: resource.createdAt, updatedAt: resource.updatedAt}
    const openPipelineRun = vi.fn()
    render(createElement(ResourceDetailsPage, {resource: provisioning, close: () => {}, connections: [], workspaces: [], resources: [provisioning], runs: [run], pipelines: [pipeline], session: {authenticated: true} as Session, openOperation: () => {}, openPipelineRun}))

    expect(screen.getByRole('button', {name: 'Activity'})).toHaveAttribute('aria-current', 'page')
    expect(screen.getByText('Step 2 of 2')).toBeInTheDocument()
    expect(screen.queryByText('Depends on Prepare VM')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', {name: 'Open logs'}))
    expect(openPipelineRun).toHaveBeenCalledWith('run_01')
  })
})

it('shows deletion validation in the detail status and blocks conflicting maintenance', () => {
  render(createElement(ResourceDetailsPage, {resource, close: () => {}, connections: [], workspaces: [], resources: [resource], runs: [], session: {authenticated: true, user: {id: 'admin', role: 'admin'}} as Session, openOperation: () => {}, recreate: async () => {}, action: 'validating-deletion'}))
  expect(screen.getByText('Validating deletion')).toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Edit'})).toBeDisabled()
  expect(screen.getByRole('button', {name: 'Recreate cluster'})).toBeDisabled()
  expect(screen.queryByText(/Validating cluster health/)).not.toBeInTheDocument()
})

it('opens standalone VM benchmarks in a dedicated Performance tab', async () => {
 const vm={...resource,id:'vm_01',name:'vm-01',kind:'vm',spec:{address:'192.0.2.20',cores:2,memoryMiB:4096,diskGiB:40}} as ManagedResource
 serve({'/infrastructure-services/vm_01/benchmarks':{benchmarks:[],reference:'reference'}})
 render(createElement(ResourceDetailsPage,{resource:vm,close:()=>{},connections:[],workspaces:[],resources:[vm],runs:[],session:{authenticated:true,user:{id:'admin',username:'admin',role:'admin'}} as Session,openOperation:()=>{}}))
 expect(request).not.toHaveBeenCalledWith('/infrastructure-services/vm_01/benchmarks',expect.anything(),expect.anything(),expect.anything())
 fireEvent.click(screen.getByRole('button',{name:'Performance'}))
 expect(await screen.findByText('No benchmark yet')).toBeInTheDocument()
 expect(screen.getByRole('button',{name:'Run benchmark'})).toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'Overview'}))
 expect(screen.queryByText('No benchmark yet')).not.toBeInTheDocument()
})

it('opens cluster benchmarks in a dedicated Performance tab, not in the overview', async () => {
 const cluster={...resource,id:'kc_01',name:'lab',kind:'kubernetes-cluster',status:'ready',spec:{}} as ManagedResource
 serve({'/kubernetes-clusters/kc_01/benchmarks':{benchmarks:[],reference:'reference'}})
 render(createElement(ResourceDetailsPage,{resource:cluster,close:()=>{},connections:[],workspaces:[],resources:[cluster],runs:[],session:{authenticated:true,user:{id:'admin',username:'admin',role:'admin'}} as Session,openOperation:()=>{}}))
 expect(request).not.toHaveBeenCalledWith('/kubernetes-clusters/kc_01/benchmarks',expect.anything(),expect.anything(),expect.anything())
 fireEvent.click(screen.getByRole('button',{name:'Performance'}))
 expect(await screen.findByText('No benchmark yet')).toBeInTheDocument()
 fireEvent.click(screen.getByRole('button',{name:'Overview'}))
 expect(screen.queryByText('No benchmark yet')).not.toBeInTheDocument()
})
