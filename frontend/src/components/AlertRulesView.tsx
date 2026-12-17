import {useEffect, useState, type FormEvent} from 'react'
import {request} from '../api'
import type {Session} from '../types'
import {Dialog} from './Dialog'
import {FormTabs} from './FormTabs'
import {ValidatedInput} from './ValidatedInput'
import {ResourceListHeading} from './ResourceListHeading'
import {ResourceListTable} from './ResourceListTable'
import {ErrorFeedback, useErrorState, useNotifications} from './ToastRegion'
import {useDeleteConfirmation} from './ConfirmationDialog'
import './AlertRulesView.css'
import './FormChoiceGrid.css'

const kinds = {'proxmox-connection': 'Proxmox connections', 'kubernetes-cluster': 'Kubernetes clusters', vm: 'Standalone VMs', harbor: 'Harbor', nfs: 'NFS'}
type Kind = keyof typeof kinds
const states = {unreachable: 'Not reachable', unavailable: 'Unavailable', 'access-denied': 'Access denied', unknown: 'Unknown', reachable: 'Reachable'}
type Availability = {states: string[]; match: 'any'|'all'|'at-least'; minimumAffected: number}
// Other condition types can extend this union without changing rule editing or delivery.
type Condition = {type: 'availability'; forSeconds: number; availability: Availability}
type Selector = {kind: Kind; ids: string[]}
interface Rule {id: string; name: string; enabled: boolean; notifyRecovery: boolean; selectors: Selector[]; condition: Condition; recipientIds: string[]; createdAt: string; updatedAt: string; createdBy?: string; modifiedBy?: string; active: boolean}
interface Options {targets: {id: string; kind: Kind; name: string}[]; recipients: {id: string; name: string}[]}
const path = '/administration/alert-rules'
const emptyRule = (): Rule => ({id: '', name: '', enabled: true, notifyRecovery: true, selectors: [{kind: 'proxmox-connection', ids: []}], condition: {type: 'availability', forSeconds: 0, availability: {states: ['unreachable', 'unavailable', 'access-denied'], match: 'any', minimumAffected: 1}}, recipientIds: [], createdAt: '', updatedAt: '', active: false})

export function AlertRulesView({session}: {session: Session}) {
 const [rules, setRules] = useState<Rule[]>()
 const [options, setOptions] = useState<Options>()
 const [testing, setTesting] = useState<string>()
 const [editing, setEditing] = useState<Rule>()
 const [error, setError] = useErrorState()
 const notifications = useNotifications()
 const {confirmAction, confirmationDialog} = useDeleteConfirmation()
 const load = async (signal?: AbortSignal) => {
  try {
   const [list, options] = await Promise.all([request<{items: Rule[]}>(path, {}, undefined, signal), request<Options>(path+'/options', {}, undefined, signal)])
   if (!signal?.aborted) {setRules(list.items); setOptions(options)}
  } catch (cause) {if (!signal?.aborted) setError(cause instanceof Error ? cause.message : 'Could not load alert rules.')}
 }
 useEffect(() => {const controller = new AbortController(); void load(controller.signal); return () => controller.abort()}, [])
 const test = async (rule: Rule) => {
  if (testing) return
  setTesting(rule.id)
  try {
   const result = await request<{recipients: number}>(path+'/'+rule.id+'/test', {method: 'POST'}, session.csrfToken)
   notifications?.notify(`Test notification queued for ${result.recipients} ${result.recipients===1 ? 'recipient' : 'recipients'}.`, 'success')
  } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not queue the test notification.')}
  finally {setTesting(undefined)}
 }
 const remove = async (rule: Rule) => {
  if (!await confirmAction(`Delete alert rule “${rule.name}”?`, {title: 'Delete alert rule', label: 'Delete'})) return
  try {await request(path+'/'+rule.id, {method: 'DELETE'}, session.csrfToken); await load(); notifications?.notify('Alert rule deleted.', 'success')}
  catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not delete the alert rule.')}
 }
 return <>{confirmationDialog}<ResourceListHeading title="Alert rules" icon="notifications" action={<button className="button primary" disabled={!options} onClick={() => setEditing(emptyRule())}>New alert rule</button>}/>
  <ErrorFeedback message={error}/>
  {!rules && !error && <p role="status">Loading alert rules…</p>}
  {rules && <ResourceListTable items={rules} label="Alert rules" editable searchText={r => r.name} empty="No alert rules." columns={[
   {label: 'Name', render: r => r.name},
   {label: 'Status', render: r => !r.enabled ? 'Disabled' : r.active ? 'Alerting' : 'Enabled'},
   {label: 'Resources', render: r => r.selectors.map(s => `${kinds[s.kind]}${s.ids.length ? ` (${s.ids.length})` : ' · All'}`).join(', ')},
   {label: 'Condition', render: () => 'Availability'},
   {label: 'Recipients', render: r => r.recipientIds.map(id => options?.recipients.find(u => u.id===id)?.name ?? 'Unavailable recipient').join(', ')},
  ]} actions={r => <><button className="button secondary compact" disabled={!!testing} onClick={() => void test(r)}>{testing===r.id ? 'Testing…' : 'Test'}</button><button className="button secondary compact" onClick={() => {void load(); setEditing(structuredClone(r))}}>Edit</button><button className="button danger compact" onClick={() => void remove(r)}>Delete</button></>}/>}
  {editing && options && <AlertRuleForm initial={editing} options={options} session={session} close={() => setEditing(undefined)} saved={async () => {setEditing(undefined); await load(); notifications?.notify('Alert rule saved.', 'success')}}/>}
 </>
}

function AlertRuleForm({initial, options, session, close, saved}: {initial: Rule; options: Options; session: Session; close: () => void; saved: () => Promise<void>}) {
 const [rule, setRule] = useState(initial)
 const [specific, setSpecific] = useState(new Set(initial.selectors.filter(s => s.ids.length).map(s => s.kind)))
 const [tab, setTab] = useState('resources')
 const [search, setSearch] = useState('')
 const [resourceSearch, setResourceSearch] = useState('')
 const [resourceTab, setResourceTab] = useState<Kind>(initial.selectors[0]?.kind ?? 'proxmox-connection')
 const [unit, setUnit] = useState(initial.condition.forSeconds%60 ? 1 : 60)
 const [pending, setPending] = useState(false)
 const [error, setError] = useErrorState()
 const change = (patch: Partial<Rule>) => setRule(value => ({...value, ...patch}))
 const availability = rule.condition.availability
 const condition = (patch: Partial<Availability>) => change({condition: {...rule.condition, availability: {...availability, ...patch}}})
 const selectKind = (kind: Kind, checked: boolean) => change({selectors: checked ? [...rule.selectors, {kind, ids: []}] : rule.selectors.filter(s => s.kind!==kind)})
 const selectResource = (kind: Kind, id: string, checked: boolean) => change({selectors: rule.selectors.map(s => s.kind===kind ? {...s, ids: checked ? [...s.ids, id] : s.ids.filter(v => v!==id)} : s)})
 const missingResources = rule.selectors.find(s => specific.has(s.kind) && !s.ids.length)
 const unavailableResources = rule.selectors.find(s => s.ids.some(id => !options.targets.some(t => t.id===id && t.kind===s.kind)))
 const countLimit = rule.selectors.every(s => specific.has(s.kind)) ? Math.max(1, rule.selectors.reduce((n, s) => n+s.ids.length, 0)) : 10000
 const resourceError = !rule.selectors.length ? 'Select at least one resource type.' : missingResources ? `Select at least one resource in ${kinds[missingResources.kind]}.` : unavailableResources ? `Remove unavailable resources in ${kinds[unavailableResources.kind]}.` : ''
 const recipientError = !rule.recipientIds.length ? 'Select at least one Telegram recipient.' : rule.recipientIds.some(id => !options.recipients.some(u => u.id===id)) ? 'Remove recipients who no longer have Telegram notifications enabled.' : ''
 const stateError = !availability.states.length ? 'Select at least one availability state.' : ''
 const submit = async (event: FormEvent) => {
  event.preventDefault()
  if (pending) return
  if (resourceError) {setTab('resources'); const invalid=missingResources ?? unavailableResources; if (invalid)setResourceTab(invalid.kind); return}
  if (stateError) {setTab('condition'); return}
  if (recipientError) {setTab('recipients'); return}
  setPending(true); setError('')
  try {await request(path+(rule.id ? '/'+rule.id : ''), {method: rule.id ? 'PUT' : 'POST', body: JSON.stringify({name: rule.name.trim(), enabled: rule.enabled, notifyRecovery: rule.notifyRecovery, selectors: rule.selectors, condition: rule.condition, recipientIds: rule.recipientIds})}, session.csrfToken); await saved()}
  catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not save the alert rule.')}
  finally {setPending(false)}
 }
 const resources = <div className="form-stack" data-alert-step="resources">
  <fieldset><legend>Resource types</legend><div className="form-choice-grid alert-rule-choices">{Object.entries(kinds).map(([kind, label]) => <label className="checkbox-field" key={kind}><input type="checkbox" checked={rule.selectors.some(s => s.kind===kind)} onChange={e => selectKind(kind as Kind, e.target.checked)}/>{label}</label>)}</div></fieldset>
  {rule.selectors.length>0 && <FormTabs label="Resource types" selectedId={resourceTab} onSelect={id => {setResourceTab(id as Kind); setResourceSearch('')}} items={rule.selectors.map(s => ({id: s.kind, title: kinds[s.kind], content: <div className="form-stack">
   <div className="field-row"><label className="checkbox-field"><input type="radio" name={'scope-'+s.kind} checked={!specific.has(s.kind)} onChange={() => {setSpecific(prev => {const next=new Set(prev); next.delete(s.kind); return next}); change({selectors: rule.selectors.map(v => v.kind===s.kind ? {...v, ids: []} : v)})}}/>All resources</label><label className="checkbox-field"><input type="radio" name={'scope-'+s.kind} checked={specific.has(s.kind)} onChange={() => setSpecific(prev => new Set(prev).add(s.kind))}/>Selected resources</label></div>
   {specific.has(s.kind) && <><label>Search resources<input type="search" value={resourceSearch} onChange={e => setResourceSearch(e.target.value)}/></label><div className="form-choice-grid alert-rule-choices">{options.targets.filter(t => t.kind===s.kind && t.name.toLowerCase().includes(resourceSearch.toLowerCase())).map(t => <label className="checkbox-field" key={t.id}><input type="checkbox" checked={s.ids.includes(t.id)} onChange={e => selectResource(s.kind, t.id, e.target.checked)}/>{t.name}</label>)}{!options.targets.some(t => t.kind===s.kind) && <p>No resources available.</p>}</div></>}
   {s.ids.some(id => !options.targets.some(t => t.id===id)) && <button className="button secondary compact" type="button" onClick={() => change({selectors: rule.selectors.map(v => v.kind===s.kind ? {...v, ids: v.ids.filter(id => options.targets.some(t => t.id===id))} : v)})}>Remove unavailable resources</button>}
  </div>}))}/>}
  {resourceError && <p className="field-validation-error" role="status">{resourceError}</p>}
 </div>
 const settings = <div className="form-stack" data-alert-step="condition">
  <label>Condition type<select value={rule.condition.type} onChange={() => {}}><option value="availability">Availability</option></select></label>
  <fieldset><legend>States</legend><div className="form-choice-grid alert-rule-choices">{Object.entries(states).map(([state, label]) => <label className="checkbox-field" key={state}><input type="checkbox" checked={availability.states.includes(state)} onChange={e => condition({states: e.target.checked ? [...availability.states, state] : availability.states.filter(v => v!==state)})}/>{label}</label>)}</div>{stateError && <p className="field-validation-error" role="status">{stateError}</p>}</fieldset>
  <div className="field-row"><label>Resource threshold<select value={availability.match} onChange={e => condition({match: e.target.value as Availability['match']})}><option value="any">At least one</option><option value="all">All resources</option><option value="at-least">At least N</option></select></label>{availability.match==='at-least' && <label>Resource count<ValidatedInput type="number" min="1" max={countLimit} step="1" required value={availability.minimumAffected} onChange={e => condition({minimumAffected: Number(e.target.value)})}/></label>}</div>
  <div className="field-row"><label>Condition duration<ValidatedInput type="number" min="0" max={86400/unit} step={unit===1 ? 1 : "any"} error={Number.isInteger(rule.condition.forSeconds) ? "" : "Use whole seconds."} required value={rule.condition.forSeconds/unit} onChange={e => change({condition: {...rule.condition, forSeconds: Number(e.target.value)*unit}})}/></label><label>Unit<select value={unit} onChange={e => setUnit(Number(e.target.value))}><option value="1">Seconds</option><option value="60">Minutes</option></select></label></div>
  <label className="checkbox-field"><input type="checkbox" checked={rule.notifyRecovery} onChange={e => change({notifyRecovery: e.target.checked})}/>Notify when resolved</label>
 </div>
 const recipients = <div className="form-stack" data-alert-step="recipients">
  <label>Search users<input type="search" value={search} onChange={e => setSearch(e.target.value)}/></label>
  <div className="form-choice-grid alert-rule-choices">{options.recipients.filter(u => u.name.toLowerCase().includes(search.toLowerCase())).map(u => <label className="checkbox-field" key={u.id}><input type="checkbox" checked={rule.recipientIds.includes(u.id)} onChange={e => change({recipientIds: e.target.checked ? [...rule.recipientIds, u.id] : rule.recipientIds.filter(id => id!==u.id)})}/>{u.name}</label>)}</div>
  {!options.recipients.length && <p>No users have Telegram connected and notifications enabled.</p>}
  {recipientError && <p className="field-validation-error" role="status">{recipientError}</p>}
  {rule.recipientIds.some(id => !options.recipients.some(u => u.id===id)) && <button type="button" className="button secondary compact" onClick={() => change({recipientIds: rule.recipientIds.filter(id => options.recipients.some(u => u.id===id))})}>Remove unavailable recipients</button>}
 </div>
 return <Dialog open title={initial.id ? 'Edit alert rule' : 'New alert rule'} onClose={pending ? undefined : close} className="alert-rule-dialog"><form className="form-stack" onSubmit={submit} onInvalidCapture={event => {event.preventDefault(); const target=event.target as HTMLInputElement; const step=target.closest<HTMLElement>("[data-alert-step]")?.dataset.alertStep; if(step)setTab(step); requestAnimationFrame(() => target.focus({preventScroll: true}))}} aria-busy={pending}>
  <fieldset disabled={pending} className="form-stack alert-rule-fields"><div className="field-row"><label>Name<ValidatedInput required maxLength={120} value={rule.name} onChange={e => change({name: e.target.value})}/></label><label className="checkbox-field"><input type="checkbox" checked={rule.enabled} onChange={e => change({enabled: e.target.checked})}/>Enabled</label></div>
  <FormTabs label="Alert rule settings" selectedId={tab} onSelect={setTab} items={[{id: 'resources', title: 'Resources', content: resources}, {id: 'condition', title: 'Condition', content: settings}, {id: 'recipients', title: 'Recipients', content: recipients}]}/></fieldset>
  <ErrorFeedback message={error}/><div className="dialog-actions"><button className="button secondary" type="button" disabled={pending} onClick={close}>Cancel</button><button className="button primary" disabled={pending}>{pending ? 'Saving…' : 'Save'}</button></div>
 </form></Dialog>
}
