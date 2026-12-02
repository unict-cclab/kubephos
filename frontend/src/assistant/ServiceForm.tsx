import {useState, type FormEvent} from 'react'
import {request} from '../api'
import {ValidatedInput} from '../components/ValidatedInput'
import {settingsPath, type AssistantState} from './settings'

const defaultAddress = 'http://localhost:8080/v1'

// Connects Angelo to an OpenAI-compatible model server the administrator already runs: test the address,
// pick one of its models, save. The server tests the service again before saving.
export function ServiceForm({state, csrfToken, onSaved, onError}: {state: AssistantState; csrfToken?: string; onSaved: (state: AssistantState) => void; onError: (message: string) => void}) {
  const saved = state.configured && !state.server
  const [baseUrl, setBaseUrl] = useState(saved ? state.baseUrl ?? '' : defaultAddress)
  const [apiKey, setApiKey] = useState('')
  const [model, setModel] = useState(saved ? state.model ?? '' : '')
  const [models, setModels] = useState<string[] | null>(null)
  const [pending, setPending] = useState<'test' | 'save' | null>(null)
  const run = async (action: 'test' | 'save', work: () => Promise<void>) => {
    setPending(action); onError('')
    try {await work()} catch (cause) {onError(cause instanceof Error ? cause.message : 'The connection could not be updated.')} finally {setPending(null)}
  }
  // A new address or key may reach another service, whose models must be listed again.
  const connect = (change: () => void) => {change(); setModels(null)}
  const test = () => run('test', async () => {
    const value = await request<{models: string[]}>(`${settingsPath}/models`, {method: 'POST', body: JSON.stringify({baseUrl, apiKey})}, csrfToken)
    setModels(value.models)
    setModel(current => value.models.includes(current) ? current : value.models[0] ?? '')
  })
  const save = (event: FormEvent) => {
    event.preventDefault()
    void run('save', async () => {
      onSaved(await request<AssistantState>(settingsPath, {method: 'PUT', body: JSON.stringify({baseUrl, apiKey, model, enabled: true})}, csrfToken))
      setApiKey('')
    })
  }
  const choices = models ?? (model ? [model] : [])
  const busy = pending !== null
  return <form className="form-stack" onSubmit={save}>
    <label>Server address<ValidatedInput aria-label="Server address" type="url" required value={baseUrl} maxLength={2048} onChange={event => connect(() => setBaseUrl(event.target.value))} />
      <small className="muted">KubePhos connects from its own server. When it runs in Docker on the same machine as the model server, use host.docker.internal instead of localhost.</small></label>
    <label>API key (optional)<ValidatedInput aria-label="API key" type="password" autoComplete="new-password" value={apiKey} maxLength={4096} placeholder={saved && state.hasApiKey && baseUrl === state.baseUrl ? 'Unchanged' : 'Only if the server requires one'} onChange={event => connect(() => setApiKey(event.target.value))} /></label>
    <div className="assistant-test">
      <button type="button" className="button secondary" disabled={busy || !baseUrl} onClick={() => void test()}>{pending === 'test' ? 'Testing…' : 'Test connection'}</button>
      {models && <span role="status" data-ok={models.length > 0 || undefined}>{models.length ? `Connected · ${models.length} ${models.length === 1 ? 'model' : 'models'} available` : 'Connected, but the server has no models yet: install one first.'}</span>}
    </div>
    <label>Model<select value={model} required disabled={busy || !choices.length} onChange={event => setModel(event.target.value)}>{!choices.length && <option value="">Test the connection first</option>}{choices.map(choice => <option key={choice}>{choice}</option>)}</select></label>
    <div className="dialog-actions"><button className="button primary" disabled={busy || !model}>{pending === 'save' ? 'Saving…' : saved ? 'Save changes' : 'Connect'}</button></div>
  </form>
}
