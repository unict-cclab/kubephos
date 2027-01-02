import {availableClusterAutoscalers, defaultClusterAutoscaler} from '../clusterAutoscaling'
import {ReadoutTable} from './ReadoutTable'
import {useCallback,useEffect,useState,type FormEvent} from 'react'
import {request} from '../api'
import type {ManagedResource,Session} from '../types'
import type {ClusterAutoscalerPolicy} from './ClusterAutoscalers'
import {FormTabs} from './FormTabs'
import {Status} from './Status'
import {PaginatedTable} from './PaginatedTable'
import {ValidatedInput} from './ValidatedInput'
import {ErrorFeedback,useErrorState,useNotifications} from './ToastRegion'
import {formatDate} from '../lib'
import './PoolAutoscaling.css'

interface Settings {id?:string;member:string;pool:string;enabled:boolean;policyId:string;minNodes:number;maxNodes:number;intervalSeconds:number;cooldownSeconds:number;parameters:Record<string,unknown>;revision:number;status?:string;message?:string;lastScaledAt?:string}
interface Pool {name:string;count:number;maximum?:number}
interface Member {name:string;applicationPools:Pool[]}
interface Event {id:string;member:string;pool:string;previousNodes:number;desiredNodes:number;reason:string;status:string;pipelineRunId:string;createdAt:string}
interface Result {items:Settings[];events:Event[];pools?:{member:string;pool:string;count:number;maximum:number}[]}
export function PoolAutoscaling({resource,session,editable=false,onPending}:{resource:ManagedResource;session:Session;editable?:boolean;onPending?:(pending:boolean)=>void}){
 const [data,setData]=useState<Result>()
 const [policies,setPolicies]=useState<ClusterAutoscalerPolicy[]>([])
 const [error,setError]=useErrorState()
 const [tab,setTab]=useState('pools')
 const [poolTab,setPoolTab]=useState('')
 const [busy,setBusy]=useState(false)
 const reportPending=useCallback((pending:boolean)=>{setBusy(pending);onPending?.(pending)},[onPending])
 const path=`/kubernetes-clusters/${resource.id}/autoscaling`
 const load=async(signal?:AbortSignal)=>{
  try{const [state,catalog]=await Promise.all([request<Result>(path,{},undefined,signal),request<{items:ClusterAutoscalerPolicy[]}>('/catalog/cluster-autoscalers',{},undefined,signal)]);if(!signal?.aborted){setData(state);setPolicies(availableClusterAutoscalers(catalog.items))}}
  catch(cause){if(!signal?.aborted)setError(cause instanceof Error?cause.message:'Could not load pool autoscaling.')}
 }
 useEffect(()=>{const controller=new AbortController();void load(controller.signal);const timer=setInterval(()=>void load(controller.signal),15000);return()=>{controller.abort();clearInterval(timer)}},[resource.id])
 const root=resource.spec as unknown as Member&{mode?:string;members?:Member[]}
 const members=root.mode==='multi'?root.members??[]:[root]
 const inferred=members.flatMap(member=>(member.applicationPools??[]).map(pool=>({member:root.mode==='multi'?member.name:'',title:root.mode==='multi'?`${member.name} · ${pool.name}`:pool.name,pool})))
 const pools=data?.pools?.map(p=>({member:p.member,title:p.member?`${p.member} · ${p.pool}`:p.pool,pool:{name:p.pool,count:p.count,maximum:p.maximum}}))??inferred
 return <div className="form-stack"><ErrorFeedback message={error}/>{!data&&!error&&<p role="status">Loading pool autoscaling…</p>}{data&&<FormTabs disabled={busy} label="Cluster autoscaling sections" selectedId={tab} onSelect={setTab} items={[
  {id:'pools',title:'Pools',content:<FormTabs disabled={busy} label="Application pools" selectedId={poolTab||pools[0]?.title} onSelect={setPoolTab} items={pools.map(({member,title,pool})=>{
   const settings=data.items.find(s=>s.member===member&&s.pool===pool.name)
   const initial:Settings=settings??{member,pool:pool.name,enabled:false,policyId:defaultClusterAutoscaler.id,minNodes:pool.count,maxNodes:pool.count,intervalSeconds:60,cooldownSeconds:300,parameters:{},revision:0}
   return {id:title,title,content:editable?<PoolAutoscalingForm onPending={reportPending} key={`${member}/${pool.name}/${settings?.revision??0}`} initial={initial} pool={pool} policies={policies} disabled={resource.status!=='ready'||busy} session={session} path={path} saved={load}/>:<PoolAutoscalingReadout value={initial} pool={pool} policies={policies}/>}
  })}/>},
  {id:'activity',title:'Activity',content:data.events.length?<PaginatedTable aria-label="Pool scaling activity"><thead><tr><th>Pool</th><th>Nodes</th><th>Status</th><th>Reason</th><th>Created</th></tr></thead><tbody>{data.events.map(event=><tr key={event.id}><td>{event.member?`${event.member} · `:''}{event.pool}</td><td>{event.previousNodes} → {event.desiredNodes}</td><td>{event.status}</td><td>{event.reason}</td><td>{formatDate(event.createdAt)}</td></tr>)}</tbody></PaginatedTable>:<p>No scaling operations.</p>}
 ]}/>}</div>
}
function PoolAutoscalingForm({initial,pool,policies,disabled,session,path,saved,onPending}:{onPending?:(pending:boolean)=>void;initial:Settings;pool:Pool;policies:ClusterAutoscalerPolicy[];disabled:boolean;session:Session;path:string;saved:()=>Promise<void>}){
 const [value,setValue]=useState({...initial,policyId:initial.policyId||defaultClusterAutoscaler.id})
 const [parameters,setParameters]=useState(JSON.stringify(initial.parameters,null,2))
 const [pending,setPending]=useState(false)
 useEffect(()=>onPending?.(pending),[pending,onPending])
 const [error,setError]=useErrorState()
 const notifications=useNotifications()
 let parsed:Record<string,unknown>={};let parameterError=''
 try{const result=JSON.parse(parameters);if(!result||Array.isArray(result)||typeof result!=='object')throw new Error();parsed=result}catch{parameterError='Use a JSON object.'}
 const custom=policies.find(p=>p.id===value.policyId)?.kind==='custom-image'
 const boundsError=value.maxNodes>(pool.maximum??12)?`Maximum nodes: ${pool.maximum??12}.`:value.enabled&&pool.count>value.maxNodes?'Maximum nodes must be at least the current node count.':''
 const change=(patch:Partial<Settings>)=>setValue(current=>({...current,...patch}))
 const submit=async(event:FormEvent)=>{
  event.preventDefault();if(pending||parameterError||boundsError)return;setPending(true);setError('')
  try{await request(path,{method:'PUT',body:JSON.stringify({...value,parameters:parsed})},session.csrfToken);await saved();notifications?.notify('Pool autoscaling saved.','success')}
  catch(cause){setError(cause instanceof Error?cause.message:'Could not save pool autoscaling.')}finally{setPending(false)}
 }
 return <form className="form-stack pool-autoscaling-form" onSubmit={submit} aria-busy={pending}><fieldset disabled={pending||disabled} className="form-stack">
  <div className="field-row"><label className="checkbox-field"><input type="checkbox" checked={value.enabled} onChange={e=>change({enabled:e.target.checked})}/>Autoscaling</label><label>Policy<select required={value.enabled} value={value.policyId} onChange={e=>{change({policyId:e.target.value});setParameters('{}')}}><option hidden value="">Select a policy</option>{policies.map(p=><option key={p.id} value={p.id}>{p.name}</option>)}</select></label></div>
  <div className="field-row"><label>Minimum nodes<ValidatedInput type="number" min={1} max={pool.maximum??12} step={1} required value={value.minNodes} onChange={e=>{const minNodes=Number(e.target.value);change({minNodes,maxNodes:Math.max(value.maxNodes,minNodes)})}}/></label><label>Maximum nodes<ValidatedInput type="number" min={Math.max(value.minNodes,pool.count)} max={pool.maximum??12} step={1} required value={value.maxNodes} onChange={e=>change({maxNodes:Number(e.target.value)})}/></label></div>
  {boundsError&&<p className="field-validation-error">{boundsError}</p>}
  <div className="field-row"><label>Check interval (s)<ValidatedInput type="number" min={30} max={3600} step={1} required value={value.intervalSeconds} onChange={e=>change({intervalSeconds:Number(e.target.value)})}/></label><label>Cooldown (s)<ValidatedInput type="number" min={60} max={86400} step={1} required value={value.cooldownSeconds} onChange={e=>change({cooldownSeconds:Number(e.target.value)})}/></label></div>
  {custom&&<label>Parameters<textarea rows={4} value={parameters} maxLength={16384} aria-invalid={!!parameterError} onChange={e=>setParameters(e.target.value)}/>{parameterError&&<span className="field-validation-error">{parameterError}</span>}</label>}
 </fieldset>
 <dl className="pool-autoscaling-status"><div><dt>Status</dt><dd><Status value={initial.enabled?initial.status??'idle':'disabled'}/></dd></div>{initial.message&&<div><dt>Details</dt><dd>{initial.message}</dd></div>}{initial.lastScaledAt&&<div><dt>Last scaling</dt><dd>{formatDate(initial.lastScaledAt)}</dd></div>}</dl>
 <ErrorFeedback message={error}/><div className="dialog-actions"><button className="button primary" disabled={pending||disabled||!!parameterError||!!boundsError}>{pending?'Saving…':'Save changes'}</button></div>
 </form>
}

function PoolAutoscalingReadout({value,pool,policies}:{value:Settings;pool:Pool;policies:ClusterAutoscalerPolicy[]}){
 const rows=[
  ['Autoscaling',value.enabled?'Enabled':'Disabled'],
  ['Policy',policies.find(policy=>policy.id===(value.policyId||defaultClusterAutoscaler.id))?.name??'Unavailable'],
  ['Current nodes',String(pool.count)],
  ['Minimum nodes',String(value.minNodes)],
  ['Maximum nodes',String(value.maxNodes)],
  ['Check interval',`${value.intervalSeconds} s`],
  ['Cooldown',`${value.cooldownSeconds} s`],
  ['Status',value.enabled?value.status??'idle':'disabled'],
  ...(value.message?[['Details',value.message]]:[]),
  ...(value.lastScaledAt?[['Last scaling',formatDate(value.lastScaledAt)]]:[]),
  ...(Object.keys(value.parameters).length?[['Parameters',JSON.stringify(value.parameters)]]:[]),
 ]
 return <ReadoutTable label="Pool autoscaling" data={{headers:['Field','Value'],rows}}/>
}
