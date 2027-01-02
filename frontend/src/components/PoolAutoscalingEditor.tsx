import {availableClusterAutoscalers, defaultClusterAutoscaler} from '../clusterAutoscaling'
import {ReadoutTable} from './ReadoutTable'
import {useEffect, useState} from 'react'
import {request} from '../api'
import type {ManagedResource, Session} from '../types'
import type {ClusterAutoscalerPolicy} from './ClusterAutoscalers'
import {ValidatedInput} from './ValidatedInput'

export interface PoolScalingSettings {
  member: string; pool: string; enabled: boolean; policyId: string; minNodes: number; maxNodes: number
  intervalSeconds: number; cooldownSeconds: number; parameters: Record<string,unknown>; revision: number
}
interface Pool {member: string; pool: string; count: number; maximum: number}
interface Result {items: PoolScalingSettings[]; pools: Pool[]}
type Draft = PoolScalingSettings & {parameterText: string}
const keyOf = (member: string, pool: string) => JSON.stringify([member,pool])
const defaults = (pool: Pool): PoolScalingSettings => ({member:pool.member,pool:pool.pool,enabled:false,policyId:defaultClusterAutoscaler.id,minNodes:pool.count,maxNodes:pool.count,intervalSeconds:60,cooldownSeconds:300,parameters:{},revision:0})

// Drafts belong to the cluster wizard. Nothing is written until Save changes.
export function usePoolAutoscalingDraft(resource: ManagedResource, session: Session, plannedSpec: Record<string,unknown> = resource.spec) {
  const [data,setData] = useState<Result>()
  const [policies,setPolicies] = useState<ClusterAutoscalerPolicy[]>([])
  const [drafts,setDrafts] = useState<Record<string,Draft>>({})
  const [error,setError] = useState('')
  const path = `/kubernetes-clusters/${resource.id}/autoscaling`
  useEffect(()=>{
    const controller=new AbortController()
    void Promise.all([request<Result>(path,{},undefined,controller.signal),request<{items:ClusterAutoscalerPolicy[]}>('/catalog/cluster-autoscalers',{},undefined,controller.signal)]).then(([state,catalog])=>{
      if(controller.signal.aborted)return
      if(!Array.isArray(state.items)||!Array.isArray(state.pools)||!Array.isArray(catalog.items))throw new Error('Could not load pool autoscaling.')
      setData(state);setPolicies(availableClusterAutoscalers(catalog.items))
    }).catch(cause=>{if(!controller.signal.aborted)setError(cause instanceof Error?cause.message:'Could not load pool autoscaling.')})
    return()=>controller.abort()
  },[resource.id,session.user?.id])
  type Member = {name:string;controlPlanes?:number;managementPool?:{count?:number};applicationPools?:{name:string;count:number}[]}
  type Topology = Member & {mode?:string;members?:Member[]}
  const root=plannedSpec as unknown as Topology
  const original=resource.spec as unknown as Topology
  const members=root.mode==='multi'?root.members??[]:[root]
  const oldMembers=original.mode==='multi'?original.members??[]:[original]
  const options=members.flatMap(member=>{
    const name=root.mode==='multi'?member.name:''
    const old=oldMembers.find(value=>root.mode!=='multi'||value.name===member.name)
    const structural=JSON.stringify((member.applicationPools??[]).map(pool=>[pool.name,pool.count]))!==JSON.stringify((old?.applicationPools??[]).map(pool=>[pool.name,pool.count]))
    return (member.applicationPools??[]).map(pool=>{
      let maximum=12-(member.controlPlanes??1)-(member.managementPool?.count??1)
      for(const other of member.applicationPools??[]){
        if(other.name===pool.name)continue
        const policy=drafts[keyOf(name,other.name)]??data?.items.find(value=>value.member===name&&value.pool===other.name)
        maximum-=policy?.enabled?Math.max(other.count,policy.maxNodes):other.count
      }
      const saved=data?.pools.find(value=>value.member===name&&value.pool===pool.name)
      return {member:name,pool:pool.name,count:pool.count,maximum:Math.max(1,structural?maximum:Math.min(maximum,saved?.maximum??maximum))}
    })
  })
  const initial = (member: string,pool: string) => {
    const option=options.find(item=>item.member===member&&item.pool===pool)
    if (!option) return undefined
    const saved=data?.items.find(item=>item.member===member&&item.pool===pool)??defaults(option)
    return {...saved,policyId:saved.policyId||defaultClusterAutoscaler.id}
  }
  const changed = Object.entries(drafts).filter(([,draft])=>{
    const saved=initial(draft.member,draft.pool)
    return saved && JSON.stringify({...saved,parameterText:JSON.stringify(saved.parameters,null,2)})!==JSON.stringify(draft)
  }).map(([,draft])=>draft)
  const update=(member:string,pool:string,patch:Partial<Draft>)=>setDrafts(current=>{
    const saved=initial(member,pool)
    if(!saved)return current
    const key=keyOf(member,pool)
    return {...current,[key]:{...(current[key]??{...saved,parameterText:JSON.stringify(saved.parameters,null,2)}),...patch}}
  })
  const rename=(member:string,before:string,after:string)=>setDrafts(current=>{
    const old=keyOf(member,before)
    if(!current[old])return current
    const next={...current,[keyOf(member,after)]:{...current[old],pool:after}}
    delete next[old]
    return next
  })
  const updates=()=>changed.map(draft=>{
    const {parameterText,...value}=draft
    const parameters:unknown=JSON.parse(parameterText)
    if(!parameters||Array.isArray(parameters)||typeof parameters!=='object')throw new Error('Parameters must be a JSON object.')
    return {...value,parameters}
  })
  const save=async()=>{
    for(const value of updates()){
      const response=await request<Result>(path,{method:'PUT',body:JSON.stringify(value)},session.csrfToken)
      if(!Array.isArray(response.items)||!Array.isArray(response.pools))throw new Error('Could not read the saved pool autoscaling.')
      setData(response)
      setDrafts(current=>{const next={...current};delete next[keyOf(value.member,value.pool)];return next})
    }
  }
  const fields=(member:string,pool:string,disabled:boolean)=>{
    const option=options.find(item=>item.member===member&&item.pool===pool)
    const saved=initial(member,pool)
    if(error)return <p className="field-validation-error" role="alert">{error}</p>
    if(!data)return <p role="status">Loading pool autoscaling…</p>
    if(!option||!saved)return <p className="field-hint">Save the pool before configuring autoscaling.</p>
    const value=drafts[keyOf(member,pool)]??{...saved,parameterText:JSON.stringify(saved.parameters,null,2)}
    return <PoolAutoscalingFields value={value} baseline={saved} count={option.count} maximum={option.maximum} policies={policies} disabled={disabled} onChange={patch=>update(member,pool,patch)}/>
  }
  const review=changed.length?<ReadoutTable label="Autoscaling changes" data={{headers:['Pool','Policy','Nodes'],rows:changed.map(value=>[value.member?`${value.member} · ${value.pool}`:value.pool,value.enabled?policies.find(policy=>policy.id===value.policyId)?.name??'Unavailable':'Disabled',`${value.minNodes}–${value.maxNodes}`])}}/>:null
  return {changed:changed.length>0,save,updates,fields,review,rename}
}

function PoolAutoscalingFields({value,baseline,count,maximum,policies,disabled,onChange}:{value:Draft;baseline:PoolScalingSettings;count:number;maximum:number;policies:ClusterAutoscalerPolicy[];disabled:boolean;onChange:(patch:Partial<Draft>)=>void}) {
  const custom=policies.find(policy=>policy.id===value.policyId)?.kind==='custom-image'
  let parameterError=''
  try{const parsed=JSON.parse(value.parameterText);if(!parsed||Array.isArray(parsed)||typeof parsed!=='object')parameterError='Use a JSON object.'}catch{parameterError='Use a JSON object.'}
  const boundsError=value.enabled&&count>value.maxNodes?'Maximum nodes must be at least the current node count.':''
  return <fieldset disabled={disabled} className="maintenance-section pool-autoscaling-form">
    <div className="field-row"><label className="checkbox-field"><input type="checkbox" checked={value.enabled} onChange={event=>onChange(event.target.checked?{enabled:true}:{...baseline,enabled:false,parameterText:JSON.stringify(baseline.parameters,null,2)})}/>Autoscaling</label></div>
    {value.enabled&&<><div className="field-row"><label>Policy<select required={value.enabled} value={value.policyId} onChange={event=>onChange({policyId:event.target.value,parameters:{},parameterText:'{}'})}><option hidden value="">Select a policy</option>{policies.map(policy=><option key={policy.id} value={policy.id}>{policy.name}</option>)}</select></label></div>
    <div className="field-row"><label>Minimum nodes<ValidatedInput type="number" min={1} max={maximum} step={1} required value={value.minNodes} onChange={event=>{const minNodes=Number(event.target.value);onChange({minNodes,maxNodes:Math.max(value.maxNodes,minNodes)})}}/></label><label>Maximum nodes<ValidatedInput type="number" min={Math.max(value.minNodes,count)} max={maximum} step={1} required value={value.maxNodes} error={boundsError} onChange={event=>onChange({maxNodes:Number(event.target.value)})}/></label></div>
    <div className="field-row"><label>Check interval (s)<ValidatedInput type="number" min={30} max={3600} step={1} required value={value.intervalSeconds} onChange={event=>onChange({intervalSeconds:Number(event.target.value)})}/></label><label>Cooldown (s)<ValidatedInput type="number" min={60} max={86400} step={1} required value={value.cooldownSeconds} onChange={event=>onChange({cooldownSeconds:Number(event.target.value)})}/></label></div>
    {custom&&<label>Parameters<textarea rows={4} value={value.parameterText} maxLength={16384} ref={node=>node?.setCustomValidity(parameterError)} aria-invalid={!!parameterError} onChange={event=>onChange({parameterText:event.target.value})}/>{parameterError&&<small className="field-validation-error">{parameterError}</small>}</label>}
    </>}
  </fieldset>
}
