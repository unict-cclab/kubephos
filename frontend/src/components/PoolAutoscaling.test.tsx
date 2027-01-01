import {cleanup,fireEvent,render,screen,waitFor,within} from '@testing-library/react'
import {afterEach,expect,it,vi} from 'vitest'
import axe from 'axe-core'
import {PoolAutoscaling} from './PoolAutoscaling'
import {ClusterAutoscalers} from './ClusterAutoscalers'
import {request} from '../api'
import type {ManagedResource,Session} from '../types'
vi.mock('../api',()=>({request:vi.fn()}))
const session:Session={authenticated:true,setupRequired:false,csrfToken:'csrf',user:{id:'admin',username:'admin',role:'admin'}}
const resource={id:'cluster',kind:'kubernetes-cluster',status:'ready',name:'demo',spec:{name:'demo',applicationPools:[{name:'cloud',count:2},{name:'edge',count:1}]}} as unknown as ManagedResource
const policy={id:'policy',name:'Pending pods',kind:'pending-pods',parameters:{},createdAt:'',updatedAt:''}
afterEach(()=>{cleanup();vi.resetAllMocks()})
function mocks(){vi.mocked(request).mockImplementation(async url=>(url==='/catalog/cluster-autoscalers'?{items:[policy]}:{items:[],events:[]}) as never)}
it('keeps autoscaling disabled by default and saves one independent application pool',async()=>{
 mocks();render(<PoolAutoscaling resource={resource} session={session} editable/>)
 const panel=await screen.findByRole('tabpanel',{name:'cloud'})
 expect(within(panel).getByRole('checkbox',{name:'Autoscaling'})).not.toBeChecked()
 fireEvent.click(within(panel).getByRole('checkbox',{name:'Autoscaling'}))
 fireEvent.change(within(panel).getByRole('combobox',{name:'Policy'}),{target:{value:'policy'}})
 fireEvent.change(within(panel).getByRole('spinbutton',{name:'Maximum nodes'}),{target:{value:'4'}})
 fireEvent.click(within(panel).getByRole('button',{name:'Save changes'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='PUT')).toBe(true))
 const call=vi.mocked(request).mock.calls.find(([,options])=>options?.method==='PUT')!
 expect(JSON.parse(call[1]!.body as string)).toMatchObject({member:'',pool:'cloud',enabled:true,policyId:'policy',minNodes:2,maxNodes:4})
 await waitFor(()=>expect(screen.getByRole('tab',{name:'edge'})).toBeEnabled())
 fireEvent.click(screen.getByRole('tab',{name:'edge'}))
 expect(within(screen.getByRole('tabpanel',{name:'edge'})).getByRole('checkbox',{name:'Autoscaling'})).not.toBeChecked()
 expect(screen.queryByRole('tab',{name:'Master'})).toBeNull()
})
it('validates parameters inline without submitting',async()=>{
 vi.mocked(request).mockImplementation(async url=>(url==='/catalog/cluster-autoscalers'?{items:[{...policy,kind:'custom-image'}]}:{items:[],events:[]}) as never);render(<PoolAutoscaling resource={resource} session={session} editable/>)
 const panel=await screen.findByRole('tabpanel',{name:'cloud'})
 fireEvent.change(within(panel).getByRole('combobox',{name:'Policy'}),{target:{value:'policy'}})
 fireEvent.change(within(panel).getByRole('textbox',{name:'Parameters'}),{target:{value:'[]'}})
 expect(within(panel).getByText('Use a JSON object.')).toBeVisible()
 expect(within(panel).getByRole('button',{name:'Save changes'})).toBeDisabled()
 expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='PUT')).toBe(false)
})
it('names member pools separately and displays blocked or paused reasons',async()=>{
 vi.mocked(request).mockImplementation(async url=>(url==='/catalog/cluster-autoscalers'?{items:[policy]}:{items:[{member:'east',pool:'cloud',enabled:true,policyId:'policy',minNodes:1,maxNodes:3,intervalSeconds:60,cooldownSeconds:300,parameters:{},revision:1,status:'paused',message:'Autoscaling is paused during benchmarks and maintenance.'}],events:[]}) as never)
 const multi={...resource,spec:{mode:'multi',members:[{name:'east',applicationPools:[{name:'cloud',count:2}]},{name:'west',applicationPools:[{name:'cloud',count:1}]}]}} as unknown as ManagedResource
 render(<PoolAutoscaling resource={multi} session={session} editable/>)
 expect(await screen.findByRole('tab',{name:'east · cloud'})).toBeVisible()
 expect(screen.getByRole('tab',{name:'west · cloud'})).toBeVisible()
 expect(screen.getByText('Autoscaling is paused during benchmarks and maintenance.')).toBeVisible()
})
it('adds a custom image policy through the catalog',async()=>{
 mocks();render(<ClusterAutoscalers session={session}/>)
 fireEvent.click(await screen.findByRole('button',{name:'New cluster autoscaler'}))
 fireEvent.change(screen.getByRole('textbox',{name:'Name'}),{target:{value:'Custom capacity'}})
 expect(screen.queryByRole('combobox',{name:'Type'})).not.toBeInTheDocument()
 expect(screen.getByRole('textbox',{name:'Image'})).toBeRequired()
 fireEvent.change(screen.getByRole('textbox',{name:'Image'}),{target:{value:'registry.example/policy:v1'}})
 fireEvent.click(screen.getByRole('button',{name:'Save'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='POST')).toBe(true))
 const call=vi.mocked(request).mock.calls.find(([,options])=>options?.method==='POST')!
 expect(JSON.parse(call[1]!.body as string)).toMatchObject({name:'Custom capacity',kind:'custom-image',image:'registry.example/policy:v1'})
})

it('keeps the pool editor accessible with tabs and labeled inputs',async()=>{
 mocks();render(<main><h1>Cluster autoscaling</h1><PoolAutoscaling resource={resource} session={session} editable/></main>)
 await screen.findByRole('tabpanel',{name:'cloud'})
 const result=await axe.run(document.body,{runOnly:{type:'tag',values:['wcag2a','wcag2aa','wcag21aa','wcag22aa']},rules:{'color-contrast':{enabled:false}}})
 expect(result.violations.map(v=>v.id)).toEqual([])
})

it('shows pool settings and activity read-only outside Edit',async()=>{
 mocks();const {container}=render(<PoolAutoscaling resource={resource} session={session}/>)
 const table=await screen.findByRole('table',{name:'Pool autoscaling'})
 expect(table).toHaveTextContent('Disabled')
 expect(table).toHaveTextContent('Current nodes2')
 expect(container.querySelector('form')).toBeNull()
 expect(screen.queryByRole('checkbox')).not.toBeInTheDocument()
 expect(screen.queryByRole('spinbutton')).not.toBeInTheDocument()
 expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
 expect(screen.queryByRole('button',{name:'Save'})).not.toBeInTheDocument()
 fireEvent.click(screen.getByRole('tab',{name:'edge'}))
 expect(screen.getByRole('table',{name:'Pool autoscaling'})).toHaveTextContent('Current nodes1')
 fireEvent.click(screen.getByRole('tab',{name:'Activity'}))
 expect(screen.getByText('No scaling operations.')).toBeVisible()
 expect(vi.mocked(request).mock.calls.every(([,options])=>!options?.method)).toBe(true)
})
