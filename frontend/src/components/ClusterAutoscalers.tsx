import {useEffect, useState, type FormEvent} from 'react'
import {request} from '../api'
import type {Session} from '../types'
import {Dialog} from './Dialog'
import {ResourceListAction} from './ResourceListHeading'
import {ResourceListTable} from './ResourceListTable'
import {ResourceAction} from './ResourceAction'
import {ValidatedInput} from './ValidatedInput'
import {ErrorFeedback, useErrorState, useNotifications} from './ToastRegion'
import {useDeleteConfirmation} from './ConfirmationDialog'

export interface ClusterAutoscalerPolicy {
 id: string; name: string; kind: 'pending-pods'|'custom-image'; image?: string; parameters: Record<string,unknown>
 createdAt: string; updatedAt: string; createdBy?: string; modifiedBy?: string
}
const path='/catalog/cluster-autoscalers'
export function ClusterAutoscalers({session}:{session:Session}) {
 const [items,setItems]=useState<ClusterAutoscalerPolicy[]>()
 const [editing,setEditing]=useState<ClusterAutoscalerPolicy>()
 const [error,setError]=useErrorState()
 const notifications=useNotifications()
 const {confirmAction,confirmationDialog}=useDeleteConfirmation()
 const load=async(signal?:AbortSignal)=>{
  try {const result=await request<{items:ClusterAutoscalerPolicy[]}>(path,{},undefined,signal);if(!signal?.aborted)setItems(result.items)}
  catch(cause){if(!signal?.aborted)setError(cause instanceof Error?cause.message:'Could not load cluster autoscalers.')}
 }
 useEffect(()=>{const controller=new AbortController();void load(controller.signal);return()=>controller.abort()},[])
 const remove=async(policy:ClusterAutoscalerPolicy)=>{
  if(!await confirmAction(`Delete cluster autoscaler “${policy.name}”?`,{title:'Delete cluster autoscaler',label:'Delete'}))return
  try{await request(path+'/'+policy.id,{method:'DELETE'},session.csrfToken);await load();notifications?.notify('Cluster autoscaler deleted.','success')}
  catch(cause){setError(cause instanceof Error?cause.message:'Could not delete the policy.')}
 }
 return <>{confirmationDialog}<ErrorFeedback message={error}/>
  {session.user?.role==='admin'&&<ResourceListAction><ResourceAction action="create" label="New cluster autoscaler" onClick={()=>setEditing({id:'',name:'',kind:'custom-image',image:'',parameters:{},createdAt:'',updatedAt:''})}/></ResourceListAction>}
  {!items&&!error&&<p role="status">Loading cluster autoscalers…</p>}
  {items&&<ResourceListTable items={items} label="Cluster autoscalers" editable searchText={p=>p.name} empty="No cluster autoscalers." columns={[{label:'Name',render:p=>p.name},{label:'Type',render:p=>p.kind==='pending-pods'?'Pending pods':'Custom image'},{label:'Image',render:p=>p.image||'—'}]} actions={p=>session.user?.role==='admin'?<>{p.kind==='custom-image'&&<ResourceAction action="edit" label={`Edit ${p.name}`} onClick={()=>setEditing(structuredClone(p))}/>}<ResourceAction action="delete" label={`Delete ${p.name}`} onClick={()=>void remove(p)}/></>:null}/>}
  {editing&&<PolicyForm key={editing.id} initial={editing} session={session} close={()=>setEditing(undefined)} saved={async()=>{setEditing(undefined);await load();notifications?.notify('Cluster autoscaler saved.','success')}}/>}
 </>
}
function PolicyForm({initial,session,close,saved}:{initial:ClusterAutoscalerPolicy;session:Session;close:()=>void;saved:()=>Promise<void>}){
 const [value,setValue]=useState(initial)
 const [parameters,setParameters]=useState(JSON.stringify(initial.parameters,null,2))
 const [pending,setPending]=useState(false)
 const [error,setError]=useErrorState()
 let params:Record<string,unknown>={};let validation=''
 try{const parsed=JSON.parse(parameters);if(!parsed||Array.isArray(parsed)||typeof parsed!=='object')throw new Error();params=parsed}catch{validation='Use a JSON object.'}
 const submit=async(event:FormEvent)=>{
  event.preventDefault();if(pending||validation)return;setPending(true);setError('')
  try{await request(path+(value.id?'/'+value.id:''),{method:value.id?'PUT':'POST',body:JSON.stringify({...value,name:value.name.trim(),kind:'custom-image',image:value.image?.trim(),parameters:params})},session.csrfToken);await saved()}
  catch(cause){setError(cause instanceof Error?cause.message:'Could not save the policy.')}finally{setPending(false)}
 }
 return <Dialog open title={initial.id?'Edit cluster autoscaler':'New cluster autoscaler'} onClose={pending?undefined:close}><form className="form-stack" onSubmit={submit} aria-busy={pending}><fieldset disabled={pending} className="form-stack">
  <label className="field-name">Name<ValidatedInput required maxLength={120} value={value.name} onChange={event=>setValue({...value,name:event.target.value})}/></label>
  <label>Image<ValidatedInput required value={value.image??''} placeholder="registry.example/policy:v1" onChange={event=>setValue({...value,image:event.target.value})}/></label>
  <label>Parameters<textarea rows={4} value={parameters} maxLength={16384} aria-invalid={!!validation} onChange={event=>setParameters(event.target.value)}/>{validation&&<span className="field-validation-error">{validation}</span>}</label>
 </fieldset><ErrorFeedback message={error}/><div className="dialog-actions"><button type="button" className="button secondary" disabled={pending} onClick={close}>Cancel</button><button className="button primary" disabled={pending||!!validation}>{pending?'Saving…':'Save'}</button></div></form></Dialog>
}
