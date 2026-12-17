import {cleanup, fireEvent, render, screen, waitFor} from '@testing-library/react'
import {afterEach, expect, it, vi} from 'vitest'
import axe from 'axe-core'
import {AlertRulesView} from './AlertRulesView'
import {request} from '../api'
import type {Session} from '../types'
vi.mock('../api', () => ({request: vi.fn()}))
const session: Session = {authenticated: true, setupRequired: false, csrfToken: 'csrf', user: {id: 'admin', username: 'admin', role: 'admin'}}
const path='/administration/alert-rules'
afterEach(() => {cleanup(); vi.resetAllMocks()})
function mockOptions(recipients: {id: string; name: string}[] = [{id:'alice',name:'Alice'}]) {
 vi.mocked(request).mockImplementation(async url => (url===path+'/options' ? {targets:[{id:'pve',kind:'proxmox-connection',name:'PVE'},{id:'vm1',kind:'vm',name:'VM one'}],recipients} : url===path ? {items:[]} : {id:'rule'}) as never)
}
async function create() {
 render(<main><h1>KubePhos</h1><AlertRulesView session={session}/></main>)
 await waitFor(() => expect(screen.getByRole('button',{name:'New alert rule'})).toBeEnabled())
 fireEvent.click(screen.getByRole('button',{name:'New alert rule'}))
 fireEvent.change(screen.getByRole('textbox',{name:'Name'}),{target:{value:'Infrastructure availability'}})
}
it('creates an extensible availability rule with states, threshold, duration and eligible Telegram recipients',async()=>{
 mockOptions();await create()
 fireEvent.click(screen.getByRole('tab',{name:'Condition'}))
 fireEvent.change(screen.getByRole('combobox',{name:'Resource threshold'}),{target:{value:'at-least'}})
 fireEvent.change(screen.getByRole('spinbutton',{name:'Resource count'}),{target:{value:'2'}})
 fireEvent.change(screen.getByRole('spinbutton',{name:'Condition duration'}),{target:{value:'2'}})
 fireEvent.click(screen.getByRole('checkbox',{name:'Unknown'}))
 fireEvent.click(screen.getByRole('tab',{name:'Recipients'}))
 fireEvent.click(screen.getByRole('checkbox',{name:'Alice'}))
 fireEvent.click(screen.getByRole('button',{name:'Save'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([url,options])=>url===path&&options?.method==='POST')).toBe(true))
 const call=vi.mocked(request).mock.calls.find(([url,options])=>url===path&&options?.method==='POST')!
 expect(JSON.parse(call[1]!.body as string)).toEqual({name:'Infrastructure availability',enabled:true,notifyRecovery:true,selectors:[{kind:'proxmox-connection',ids:[]}],recipientIds:['alice'],condition:{type:'availability',forSeconds:120,availability:{states:['unreachable','unavailable','access-denied','unknown'],match:'at-least',minimumAffected:2}}})
})
it('validates missing Telegram recipients inline without submitting',async()=>{
 mockOptions([]);await create()
 fireEvent.click(screen.getByRole('button',{name:'Save'}))
 expect(screen.getByRole('tabpanel',{name:'Recipients'})).toBeVisible()
 expect(screen.getByText('No users have Telegram connected and notifications enabled.')).toBeVisible()
 expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='POST')).toBe(false)
})
it('selects and searches individual resources and has accessible controls',async()=>{
 mockOptions();await create()
 fireEvent.click(screen.getByRole('radio',{name:'Selected resources'}))
 fireEvent.change(screen.getByRole('searchbox',{name:'Search resources'}),{target:{value:'PVE'}})
 fireEvent.click(screen.getByRole('checkbox',{name:'PVE'}))
 const result=await axe.run(document.body,{runOnly:{type:'tag',values:['wcag2a','wcag2aa','wcag21aa','wcag22aa']},rules:{'color-contrast':{enabled:false}}})
 expect(result.violations.map(v=>v.id)).toEqual([])
 fireEvent.click(screen.getByRole('tab',{name:'Recipients'}));fireEvent.click(screen.getByRole('checkbox',{name:'Alice'}));fireEvent.click(screen.getByRole('button',{name:'Save'}))
 await waitFor(()=>expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='POST')).toBe(true))
 const call=vi.mocked(request).mock.calls.find(([,options])=>options?.method==='POST')!
 expect(JSON.parse(call[1]!.body as string).selectors).toEqual([{kind:'proxmox-connection',ids:['pve']}])
})
it('returns to the resource type with an incomplete selection',async()=>{
 mockOptions();await create()
 fireEvent.click(screen.getByRole('radio',{name:'Selected resources'}))
 fireEvent.click(screen.getByRole('checkbox',{name:'Standalone VMs'}))
 fireEvent.click(screen.getByRole('tab',{name:'Standalone VMs'}))
 fireEvent.click(screen.getByRole('tab',{name:'Recipients'}))
 fireEvent.click(screen.getByRole('checkbox',{name:'Alice'}))
 fireEvent.click(screen.getByRole('button',{name:'Save'}))
 expect(screen.getByRole('tab',{name:'Resources'})).toHaveAttribute('aria-selected','true')
 expect(screen.getByRole('tab',{name:'Proxmox connections'})).toHaveAttribute('aria-selected','true')
 expect(screen.getByText('Select at least one resource in Proxmox connections.')).toBeVisible()
 expect(vi.mocked(request).mock.calls.some(([,options])=>options?.method==='POST')).toBe(false)
})
it('tests a saved rule once while the request is pending, including disabled rules',async()=>{
 let finish: (value: never) => void = () => {}
 vi.mocked(request).mockImplementation(async (url,options) => {
  if (url===path+'/options') return {targets:[],recipients:[{id:'alice',name:'Alice'}]} as never
  if (options?.method==='POST') return await new Promise(resolve => {finish=resolve}) as never
  return {items:[{id:'rule',name:'Availability',enabled:false,active:false,selectors:[],recipientIds:['alice']}]} as never
 })
 render(<AlertRulesView session={session}/>)
 fireEvent.click(await screen.findByRole('button',{name:'Test'}))
 expect(screen.getByRole('button',{name:'Testing…'})).toBeDisabled()
 expect(request).toHaveBeenCalledWith(path+'/rule/test',{method:'POST'},'csrf')
 finish({queued:true,recipients:1} as never)
 await waitFor(()=>expect(screen.getByRole('button',{name:'Test'})).toBeEnabled())
 expect(vi.mocked(request).mock.calls.filter(([,options])=>options?.method==='POST')).toHaveLength(1)
})
