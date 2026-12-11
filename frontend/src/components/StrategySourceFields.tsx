import {useState} from 'react'
import {request} from '../api'
import type {CatalogStrategy, Session, StrategySourceDescriptor} from '../types'
import {RepositoryPreparationGuide} from './RepositoryPreparationGuide'

// The permissions a repository autoscaler may ask for in its kubephos-autoscaler.yaml.
export const sourcePermissionLabels: Record<string, string> = {
  'scale-workloads': 'Scale Deployments and StatefulSets',
  'resize-pods': 'Resize pods in place',
  'manage-hpas': 'Manage HorizontalPodAutoscalers',
  'read-metrics': 'Read pod metrics',
}

export interface StrategySourceInspection {
  commit: string
  descriptor: StrategySourceDescriptor
}

// sourceLocked tells whether the reader may not change the repository of the entry: its
// access token belongs to the person who added it.
export function sourceLocked(editing?: CatalogStrategy): boolean {
  return Boolean(editing?.sourcePrivate && !editing.sourceTokenOwned)
}

// readSource returns the repository fields of the form, or undefined when the entry keeps
// a repository its reader may not change.
export function readSource(form: HTMLFormElement, editing?: CatalogStrategy) {
  if (sourceLocked(editing)) return undefined
  const values = new FormData(form)
  return {
    repositoryURL: String(values.get('repositoryURL') ?? ''),
    branch: String(values.get('branch') ?? ''),
    commit: String(values.get('commit') ?? ''),
    token: String(values.get('token') ?? ''),
    removeToken: values.get('removeToken') === 'on',
  }
}

// StrategySourceFields connects a Catalog autoscaler to a Git repository whose commits
// carry kubephos-autoscaler.yaml. Each run builds the latest commit of the branch, or the
// pinned one. The token of a private repository is never shown again: only the person who
// added it may replace or remove it, or point the entry to another repository.
export function StrategySourceFields({editing, session, inspected, failed}: {editing?: CatalogStrategy; session: Session; inspected: (value: StrategySourceInspection) => void; failed: (value: string) => void}) {
  const [checking, setChecking] = useState(false)
  const [inspection, setInspection] = useState<StrategySourceInspection>()
  const locked = sourceLocked(editing)
  const source = editing?.source
  const check = async (button: HTMLButtonElement) => {
    const form = button.form
    if (!form) return
    setChecking(true)
    failed('')
    try {
      const value = await request<StrategySourceInspection>('/catalog/strategy-sources/inspect', {method: 'POST', body: JSON.stringify({...readSource(form, editing), strategyId: editing?.id})}, session.csrfToken)
      setInspection(value)
      inspected(value)
    } catch (cause) {
      failed(cause instanceof Error ? cause.message : 'Could not read the repository.')
    } finally {
      setChecking(false)
    }
  }
  return <fieldset className="form-stack" disabled={locked}>
    <legend>Git repository</legend>
    {!locked && <RepositoryPreparationGuide />}
    {locked && <p className="field-help" role="note">Another user added the access token of this private repository: only they can change the repository, the branch or the token. The other settings stay editable.</p>}
    <label>Repository URL<input name="repositoryURL" type="url" defaultValue={source?.repositoryURL} placeholder="https://github.com/team/autoscaler" pattern="https://.+" required autoFocus /></label>
    <div className="field-row">
      <label>Branch<input name="branch" defaultValue={source?.branch ?? 'main'} required /></label>
      <label>Pinned commit<input name="commit" defaultValue={source?.commit} pattern="[0-9a-fA-F]{40}" placeholder="Latest commit of the branch" /><small>Leave empty to run the latest commit; pin one for the final comparisons.</small></label>
    </div>
    <label>Access token<input name="token" type="password" autoComplete="off" placeholder={editing?.sourceTokenOwned ? 'Saved: leave empty to keep it' : 'Only for a private repository'} />
      <small>On GitHub: Settings → Developer settings → Personal access tokens → Fine-grained tokens → Generate new token. Under Repository access choose Only select repositories and this repository; under Permissions give Contents read-only access. KubePhos stores it encrypted and never shows it: only you can replace or remove it.</small>
    </label>
    {editing?.sourceTokenOwned && <label className="checkbox-field"><input type="checkbox" name="removeToken" /><span>Remove the saved access token</span></label>}
    <div className="managed-actions"><button type="button" className="button secondary compact" disabled={checking} onClick={event => void check(event.currentTarget)}>{checking ? 'Reading…' : 'Check repository'}</button></div>
    {inspection && <SourceInspection value={inspection} />}
    <p className="field-help">Every run reads <code>kubephos-autoscaler.yaml</code> from the commit it builds. Saving approves the permissions the descriptor asks for now; a later commit that asks for more stops its run until the entry is saved again.</p>
  </fieldset>
}

function SourceInspection({value}: {value: StrategySourceInspection}) {
  const {descriptor} = value
  const parameters = Object.entries(descriptor.spec.parameters ?? {})
  return <section className="details-section" aria-label="Repository descriptor">
    <div className="details-summary">
      <div><span>Autoscaler</span><strong>{descriptor.metadata.name}</strong></div>
      <div><span>Commit</span><strong><code>{value.commit.slice(0, 12)}</code></strong></div>
      <div><span>Build</span><strong>{descriptor.spec.build.context}/{descriptor.spec.build.dockerfile}</strong></div>
    </div>
    {descriptor.metadata.description && <p className="field-help">{descriptor.metadata.description}</p>}
    <div className="details-heading"><strong>Permissions it asks for</strong></div>
    {descriptor.spec.permissions.length ? <ul>{descriptor.spec.permissions.map(permission => <li key={permission}>{sourcePermissionLabels[permission] ?? permission}</li>)}</ul> : <p className="field-help">None.</p>}
    {parameters.length > 0 && <><div className="details-heading"><strong>Parameters</strong></div><ul>{parameters.map(([name, parameter]) => <li key={name}><code>{name}</code> = <code>{parameter.default}</code>{parameter.title && ` — ${parameter.title}`}</li>)}</ul></>}
  </section>
}
