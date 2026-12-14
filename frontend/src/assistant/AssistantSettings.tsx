import {useEffect, useState} from 'react'
import {request} from '../api'
import type {Connection, ManagedResource, Session, User} from '../types'
import {ErrorFeedback, useErrorState, useNotifications} from '../components/ToastRegion'
import {ResourceListHeading} from '../components/ResourceListHeading'
import {useDeleteConfirmation} from '../components/ConfirmationDialog'
import {AccessCard} from './AccessCard'
import {AngeloLogo} from './AngeloLogo'
import {ServerCard} from './ServerCard'
import {ServerDialog} from './ServerDialog'
import {ServiceForm} from './ServiceForm'
import {settingsPath, type AssistantState} from './settings'
import './assistant.css'

// While the AI server is being prepared, the page follows its setup.
const followEveryMs = 5000

// Administration of Angelo's model server: create an AI server on Proxmox for it, or connect
// an OpenAI-compatible model server that already runs. The page then follows that connection,
// and lets administrators choose who can chat with Angelo.
export function AssistantSettings({session, connections, templates, users}: {session: Session; connections: Connection[]; templates: ManagedResource[]; users: User[]}) {
  const [state, setState] = useState<AssistantState | null>(null)
  const [existing, setExisting] = useState(false)
  const [creating, setCreating] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useErrorState()
  const notifications = useNotifications()
  const {confirmAction, confirmationDialog} = useDeleteConfirmation()
  const preparing = state?.status === 'preparing'
  useEffect(() => {
    const controller = new AbortController()
    request<AssistantState>(settingsPath, {}, undefined, controller.signal).then(setState).catch(cause => {if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : 'Could not load the assistant settings.')})
    return () => controller.abort()
  }, [])
  useEffect(() => {
    if (!preparing) return
    const controller = new AbortController()
    const timer = window.setInterval(() => {request<AssistantState>(settingsPath, {}, undefined, controller.signal).then(setState).catch(() => {})}, followEveryMs)
    return () => {controller.abort(); window.clearInterval(timer)}
  }, [preparing])

  const run = async (work: () => Promise<void>) => {
    setBusy(true); setError('')
    try {await work()} catch (cause) {setError(cause instanceof Error ? cause.message : 'The assistant settings could not be updated.')} finally {setBusy(false)}
  }
  const enable = (enabled: boolean) => run(async () => setState(await request<AssistantState>(`${settingsPath}/enabled`, {method: 'PUT', body: JSON.stringify({enabled})}, session.csrfToken)))
  const disconnect = async () => {
    if (!await confirmAction('Angelo will stop answering until it is connected again.', {title: 'Disconnect the model server', label: 'Disconnect'})) return
    void run(async () => {
      await request(settingsPath, {method: 'DELETE'}, session.csrfToken)
      setState({configured: false, status: 'disconnected', enabled: false}); setExisting(false)
    })
  }
  // A retry removes what the failed setup left and sets the server up again with the same
  // settings; the page then follows it like a new setup.
  const retryServer = (id: string) => run(async () => {
    await request(`/infrastructure-services/${encodeURIComponent(id)}/retry`, {method: 'POST', body: '{}'}, session.csrfToken)
    setState(await request<AssistantState>(settingsPath))
    notifications?.notify('The AI server is being set up again.', 'success')
  })
  const deleteServer = async (id: string) => {
    if (!await confirmAction('KubePhos deletes the AI server machine, its model and its keys. Angelo stops answering.', {title: 'Delete AI server', label: 'Delete'})) return
    void run(async () => {
      await request(`/infrastructure-services/${encodeURIComponent(id)}`, {method: 'DELETE'}, session.csrfToken)
      await request(settingsPath, {method: 'DELETE'}, session.csrfToken)
      setState({configured: false, status: 'disconnected', enabled: false})
      notifications?.notify('The AI server is being deleted.', 'success')
    })
  }

  if (!state) return <><ResourceListHeading title="Angelo-AI" icon="assistant" /><article className="detail-page-card"><ErrorFeedback message={error} />{!error && <p role="status">Loading assistant settings…</p>}</article></>
  const summary = {
    disconnected: ['Angelo is not connected', 'Create an AI server on Proxmox, or connect a model server you already run.'],
    preparing: ['Your AI server is being prepared', `KubePhos is creating the machine, installing the model server and downloading ${state.model}. This takes a while; you can leave this page.`],
    failed: ['The AI server setup failed', 'Angelo cannot answer until it has a working server.'],
    connected: ['Angelo is online', `It answers with ${state.model} on ${state.server ? `the AI server ${state.server.name}` : 'your model server'}.`],
    disabled: ['Angelo is turned off', 'Its connection is saved, but users cannot chat with it.'],
  }[state.status]

  return <>{confirmationDialog}<ResourceListHeading title="Angelo-AI" icon="assistant" /><article className="detail-page-card assistant-settings">
    <div className="assistant-summary" data-status={state.status} role="status">
      <span className="assistant-avatar"><AngeloLogo /></span>
      <span><strong>{summary[0]}</strong><span>{summary[1]}</span></span>
    </div>
    <ErrorFeedback message={error} />

    {state.server && <ServerCard server={state.server} model={state.model} enabled={state.enabled} busy={busy} onEnable={enabled => void enable(enabled)} onRetry={() => void retryServer(state.server!.id)} onDelete={() => void deleteServer(state.server!.id)} />}

    {state.configured && !state.server && <>
      <ServiceForm state={state} csrfToken={session.csrfToken} onError={setError} onSaved={value => {setState(value); notifications?.notify('Angelo is connected to the model server.', 'success')}} />
      <div className="dialog-actions">
        <label className="checkbox-field"><input type="checkbox" checked={state.enabled} disabled={busy} onChange={event => void enable(event.target.checked)} />Let users chat with Angelo</label>
        <button type="button" className="button danger" disabled={busy} onClick={() => void disconnect()}>Disconnect</button>
      </div>
    </>}

    {state.configured && <AccessCard session={session} users={users} />}

    {!state.configured && <div className="assistant-paths">
      <section className="assistant-path" data-suggested="">
        <em className="assistant-badge">Suggested</em>
        <strong>Create an AI server</strong>
        <p>KubePhos creates a dedicated machine on Proxmox, installs an open-source model server with the model that suits it, and connects Angelo. Reachable only by KubePhos.</p>
        <button type="button" className="button primary" disabled={!connections.length} onClick={() => setCreating(true)}>Create AI server</button>
        {!connections.length && <small className="muted">Add a Proxmox connection and a VM template first.</small>}
      </section>
      <section className="assistant-path">
        <strong>Connect an existing model server</strong>
        <p>Angelo uses an OpenAI-compatible model server you already run, with one of its models.</p>
        <button type="button" className="button secondary" aria-expanded={existing} onClick={() => setExisting(value => !value)}>Connect a server</button>
      </section>
    </div>}
    {!state.configured && existing && <ServiceForm state={state} csrfToken={session.csrfToken} onError={setError} onSaved={value => {setState(value); notifications?.notify('Angelo is connected to the model server.', 'success')}} />}

    {creating && <ServerDialog connections={connections} templates={templates} csrfToken={session.csrfToken} close={() => setCreating(false)} onCreated={value => {setState(value); setCreating(false); notifications?.notify('The AI server is being created.', 'success')}} />}
  </article></>
}
