import {useEffect, useState} from 'react'
import {request} from '../api'
import type {Session, User} from '../types'
import {ErrorFeedback, useErrorState, useNotifications} from '../components/ToastRegion'
import {accessPath, type AssistantAccess} from './settings'

// Who may chat with Angelo: administrators always; other users when the administrators let
// everyone, or chose them here. The others do not see Angelo at all.
export function AccessCard({session, users}: {session: Session; users: User[]}) {
  const [saved, setSaved] = useState<AssistantAccess | null>(null)
  const [access, setAccess] = useState<AssistantAccess | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useErrorState()
  const notifications = useNotifications()
  const loaded = (value: AssistantAccess) => {setSaved(value); setAccess(value)}
  useEffect(() => {
    const controller = new AbortController()
    request<AssistantAccess>(accessPath, {}, undefined, controller.signal).then(loaded).catch(cause => {if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : 'Could not load who can chat with Angelo.')})
    return () => controller.abort()
  }, [])

  const save = async () => {
    if (!access) return
    setSaving(true); setError('')
    try {
      loaded(await request<AssistantAccess>(accessPath, {method: 'PUT', body: JSON.stringify(access)}, session.csrfToken))
      notifications?.notify('Saved who can chat with Angelo.', 'success')
    } catch (cause) {setError(cause instanceof Error ? cause.message : 'Could not save who can chat with Angelo.')}
    finally {setSaving(false)}
  }
  const members = users.filter(user => user.role !== 'admin' && user.enabled !== false)
  const choose = (id: string, chosen: boolean) => setAccess(value => value && {...value, userIds: chosen ? [...value.userIds, id] : value.userIds.filter(other => other !== id)})

  return <section className="assistant-access" aria-labelledby="assistant-access-title">
    <header>
      <strong id="assistant-access-title">Who can chat with Angelo</strong>
      <span>Administrators always can. Users who cannot do not see Angelo.</span>
    </header>
    <ErrorFeedback message={error} />
    {!access ? !error && <p role="status">Loading…</p> : <>
      <label>Access<select value={access.everyone ? 'everyone' : 'chosen'} disabled={saving} onChange={event => setAccess({...access, everyone: event.target.value === 'everyone'})}>
        <option value="everyone">All users</option>
        <option value="chosen">Only the users chosen</option>
      </select></label>
      {!access.everyone && <fieldset className="sharing-recipients" disabled={saving}>
        <legend>Users who can chat with Angelo</legend>
        <div className="sharing-recipient-list">{members.length
          ? members.map(user => <label className="checkbox-field" key={user.id}><input type="checkbox" checked={access.userIds.includes(user.id)} onChange={event => choose(user.id, event.target.checked)} /><span>{user.username}</span></label>)
          : <p>There are no users other than administrators.</p>}</div>
        {members.length > 0 && !access.userIds.length && <small className="muted">With nobody chosen, only administrators can chat with Angelo.</small>}
      </fieldset>}
      <div className="dialog-actions">
        <button type="button" className="button primary" disabled={saving || accessKey(access) === accessKey(saved!)} onClick={() => void save()}>{saving ? 'Saving…' : 'Save'}</button>
      </div>
    </>}
  </section>
}

// The users chosen count only when not everyone may chat.
function accessKey({everyone, userIds}: AssistantAccess) {
  return everyone ? 'everyone' : [...userIds].sort().join(',')
}
