import {ExplainedError} from '../errors/ExplainedError'
import {ErrorFeedback, useErrorState} from './ToastRegion'
import {ValidatedInput} from './ValidatedInput'
import {ResourceListAction} from './ResourceListHeading'
import {FormDisclosure} from './FormDisclosure'
import {ResourceListTable} from './ResourceListTable'
import {ResourceAttribution} from './ResourceAttribution'
import {useDeleteConfirmation} from './ConfirmationDialog'
import {useEffect, useState, type FormEvent} from 'react'
import {request} from '../api'
import {useDetailRoute} from '../detailRoute'
import type {CatalogStrategy, Plugin, Session, Workspace} from '../types'
import {readSchemaValues} from '../lib'
import {buildsFromRepository, runsStrategyImage, strategyPlugins, strategySettingsSchema} from '../strategies'
import {readSource, sourcePermissionLabels, StrategySourceFields, type StrategySourceInspection} from './StrategySourceFields'
import {SchemaFields} from './SchemaFields'
import {DetailBreadcrumb} from './DetailBreadcrumb'
import {Dialog} from './Dialog'
import {InputData, hasInputData} from './InputData'
import {ResourceAction} from './ResourceAction'

interface Props {
  kind: CatalogStrategy['kind']
  items: CatalogStrategy[]
  plugins: Plugin[]
  workspaces: Workspace[]
  session: Session
  isAdmin: boolean
  changed: () => Promise<void>
  openOperation: (id: string) => void
}

export function StrategyCatalog(props: Props) {
  const {confirmDelete, confirmationDialog} = useDeleteConfirmation()
  const detail = useDetailRoute('catalog')
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<CatalogStrategy>()
  const [error, setError] = useErrorState()
  const catalogItems = props.items.filter(item => item.kind === props.kind)
  const kindPlugins = strategyPlugins(props.plugins, props.kind)
  const importPlugins = kindPlugins.filter(plugin => props.kind !== 'autoscaler' || runsStrategyImage(plugin))
  const pluginName = (item: CatalogStrategy) => kindPlugins.find(plugin => plugin.id === item.pluginId)?.name ?? item.kind
  const remove = async (item: CatalogStrategy) => {
    if (!await confirmDelete(`Remove ${item.name} from the catalog? Previous experiment results will be retained.`)) return
    setError('')
    try {
      await request(`/catalog/strategies/${encodeURIComponent(item.id)}`, {method: 'DELETE'}, props.session.csrfToken)
      await props.changed()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not remove the catalog image.')
    }
  }
  const edit = (item: CatalogStrategy) => { setEditing(item); setOpen(true) }
  const editor = <StrategyDialog key={editing?.id ?? 'new'} editing={editing} open={open} kind={props.kind} plugins={editing ? kindPlugins : importPlugins} close={() => setOpen(false)} workspaces={props.workspaces} session={props.session} changed={props.changed} failed={setError} />
  const selected = detail.route?.kind === 'strategy' ? props.items.find(item => item.id === detail.route?.id) : undefined
  if (selected) return <>{editor}{error && <ErrorFeedback message={error} />}<div className="detail-page"><header className="page-header"><DetailBreadcrumb parent="Catalog" current={selected.name} back={detail.close} /><div className="detail-page-heading"><div><h2>{selected.name}</h2></div></div></header><ResourceAttribution resource={selected} editable /><article className="detail-page-card">
    <div className="details-summary"><div><span>Status</span><strong>{strategyStatus(selected.status)}</strong></div><div><span>Type</span><strong>{pluginName(selected)}</strong></div>{selected.sourceImage && <div><span>Image</span><strong>{selected.sourceImage}</strong></div>}</div>
    {selected.source && <StrategySourceSummary strategy={selected} />}
    {hasInputData(selected.defaultConfiguration) && <section className="details-section"><div className="details-heading"><strong>Default settings</strong></div><StrategyDefaults value={selected.defaultConfiguration} /></section>}
    {selected.error && <div className="error-notice" role="alert"><ExplainedError message={selected.error} /></div>}
    <div className="managed-actions">{props.isAdmin && <button className="button secondary compact" disabled={!['succeeded', 'failed', 'canceled'].includes(selected.status)} onClick={() => edit(selected)}>Edit settings</button>}{selected.operationId && <button className="button secondary compact" onClick={() => props.openOperation(selected.operationId!)}>Activity</button>}</div>
  </article></div></>
  return <>
    {confirmationDialog}
    {props.isAdmin && <ResourceListAction><ResourceAction action="create" label={`Add ${props.kind}`} disabled={!importPlugins.length} onClick={() => { setEditing(undefined); setOpen(true) }} /></ResourceListAction>}
    {error && <ErrorFeedback message={error} />}
    <ResourceListTable open={item => detail.open('strategy', item.id)} items={catalogItems} label={`${props.kind.charAt(0).toUpperCase()}${props.kind.slice(1)}s`} editable searchText={item => `${item.name} ${item.sourceImage} ${item.source?.repositoryURL ?? ''}`} columns={[
      {label: 'Name', render: item => <h3>{item.name}</h3>},
      ...(kindPlugins.length > 1 ? [{label: 'Type', render: (item: CatalogStrategy) => pluginName(item)}] : []),
      {label: 'Status', render: item => <span className={`status ${item.status}`}>{strategyStatus(item.status)}</span>}
    ]} actions={item => <><ResourceAction action="view" label={`View ${item.name} details`} onClick={() => detail.open('strategy', item.id)} />{props.isAdmin && <ResourceAction action="edit" label={`Edit ${item.name} settings`} disabled={!['succeeded', 'failed', 'canceled'].includes(item.status)} onClick={() => edit(item)} />}{props.isAdmin && <ResourceAction action="delete" label={`Delete ${item.name}`} disabled={!['succeeded', 'failed', 'canceled'].includes(item.status)} onClick={() => void remove(item)} />}</>} />
    {editor}
  </>
}

function strategyStatus(status: string) {
  return status === 'succeeded' ? 'Ready' : status.charAt(0).toUpperCase() + status.slice(1)
}

function StrategySourceSummary({strategy}: {strategy: CatalogStrategy}) {
  const source = strategy.source!
  const access = !strategy.sourcePrivate ? 'Public' : strategy.sourceTokenOwned ? 'Private, with your access token' : 'Private, with the access token of another user'
  return <section className="details-section"><div className="details-heading"><strong>Git repository</strong></div>
    <div className="details-summary"><div><span>Repository</span><strong>{source.repositoryURL}</strong></div><div><span>Runs</span><strong>{source.commit ? <>Pinned commit <code>{source.commit.slice(0, 12)}</code></> : `Latest commit of ${source.branch}`}</strong></div><div><span>Access</span><strong>{access}</strong></div></div>
    <div className="details-heading"><strong>Approved permissions</strong></div>
    {source.permissions.length ? <ul>{source.permissions.map(permission => <li key={permission}>{sourcePermissionLabels[permission] ?? permission}</li>)}</ul> : <p className="field-help">None.</p>}
  </section>
}

function StrategyDefaults({value}: {value: Record<string, unknown>}) {
  const {configFile, parameters, requiredReplicas: _requiredReplicas, startupEvent: _startupEvent, ...settings} = value
  return <div className="form-stack"><InputData value={settings} />{hasInputData(configFile ?? parameters) && <FormDisclosure title="Configuration"><InputData value={configFile ?? parameters} /></FormDisclosure>}</div>
}

function StrategyDialog({editing, open, kind, plugins, close, workspaces, session, changed, failed}: {editing?: CatalogStrategy; open: boolean; kind: CatalogStrategy['kind']; plugins: Plugin[]; close: () => void; workspaces: Workspace[]; session: Session; changed: () => Promise<void>; failed: (value: string) => void}) {
  const [workspaceId, setWorkspaceId] = useState(workspaces[0]?.id ?? '')
  const [pluginId, setPluginId] = useState(editing?.pluginId ?? (plugins.find(runsStrategyImage) ?? plugins[0])?.id ?? '')
  const plugin = plugins.find(item => item.id === pluginId)
  const runsImage = runsStrategyImage(plugin)
  const repositoryCapable = buildsFromRepository(plugin)
  // The autoscaler controller passes replica bounds only when they are set; others need them.
  const boundsRequired = Boolean(plugin?.schema.required?.includes('minReplicas'))
  const [origin, setOrigin] = useState<'image' | 'repository'>(editing?.source ? 'repository' : 'image')
  const fromRepository = repositoryCapable && origin === 'repository'
  // Defaults read from the descriptor of a new repository entry.
  const [inspection, setInspection] = useState<StrategySourceInspection>()
  const defaults = !editing && fromRepository && inspection ? {...inspection.descriptor.spec.defaults, parameters: JSON.stringify(Object.fromEntries(Object.entries(inspection.descriptor.spec.parameters ?? {}).map(([name, parameter]) => [name, parameter.default])), null, 2)} : editing?.defaultConfiguration
  const [pending, setPending] = useState(false)
  useEffect(() => {
    if (!open) return
    setWorkspaceId(current => workspaces.some(item => item.id === current) ? current : workspaces[0]?.id ?? '')
  }, [open, workspaces])
  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const values = new FormData(event.currentTarget)
    let configuration: Record<string, unknown> = editing?.defaultConfiguration ?? {}
    if (plugin && !runsImage) configuration = readSchemaValues(event.currentTarget, strategySettingsSchema(plugin), 'settings')
    else if (kind === 'scheduler') configuration = {configFile: values.get('configFile')}
    else if (kind === 'descheduler') configuration = {configFile: values.get('configFile'), intervalSeconds: Number(values.get('intervalSeconds'))}
    else if (kind === 'autoscaler') {
      try {
        const parameters = JSON.parse(String(values.get('parameters') ?? '{}'))
        if (!parameters || Array.isArray(parameters) || typeof parameters !== 'object') throw new Error()
        const bound = (name: string) => values.get(name) ? {[name]: Number(values.get(name))} : {}
        configuration = {intervalSeconds: Number(values.get('intervalSeconds')), ...bound('minReplicas'), ...bound('maxReplicas'), parameters: JSON.stringify(parameters, null, 2)}
      } catch {
        failed('Autoscaler parameters must be a JSON object.')
        return
      }
    }
    setPending(true)
    failed('')
    try {
      const source = fromRepository ? {source: readSource(event.currentTarget, editing)} : {}
      await request(editing ? `/catalog/strategies/${encodeURIComponent(editing.id)}` : '/catalog/strategies', {method: editing ? 'PUT' : 'POST', body: JSON.stringify({workspaceId, name: values.get('name'), kind, pluginId, sourceImage: runsImage && !fromRepository ? values.get('sourceImage') : '', ...source, defaultConfiguration: configuration})}, session.csrfToken)
      close()
      await changed()
    } catch (cause) {
      failed(cause instanceof Error ? cause.message : 'Could not import the custom image.')
    } finally {
      setPending(false)
    }
  }
  return <Dialog open={open} onClose={close} title={editing ? `Edit ${editing.name}` : `Add ${kind}`} className="template-modal" presentation="page">
    <form className="form-stack" key={`${open}-${editing?.sourceImage ?? 'new'}`} onSubmit={submit}>
      <label>Name<ValidatedInput defaultValue={editing?.name} name="name" pattern="[a-z0-9][a-z0-9-]{0,62}" placeholder={`my-${kind}`} required /></label>
      {plugins.length > 1 && <label>Type<select value={pluginId} disabled={!!editing} onChange={event => setPluginId(event.target.value)}>{plugins.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select>{plugin?.description && <small>{plugin.description}</small>}</label>}
      {repositoryCapable && <label>Source<select value={origin} onChange={event => setOrigin(event.target.value as typeof origin)}><option value="image">Published image</option><option value="repository">Git repository, built at every run</option></select></label>}
      {runsImage && !fromRepository && <label>Image<input name="sourceImage" defaultValue={editing?.sourceImage} placeholder={`ghcr.io/team/${kind}:v1.2.0`} required autoFocus /></label>}
      {fromRepository && <StrategySourceFields editing={editing} session={session} inspected={setInspection} failed={failed} />}
      {plugin && !runsImage ? <SchemaFields schema={strategySettingsSchema(plugin)} prefix="settings" values={editing?.defaultConfiguration ?? {}} applications={[]} artifacts={[]} connections={[]} credentials={[]} /> : <details className="advanced-fields" open={!!editing || !!inspection} key={inspection?.commit ?? 'defaults'}><summary>Default settings</summary>
        {kind === 'scheduler' && <label>Configuration<textarea className="strategy-config-editor" name="configFile" rows={20} defaultValue={String(editing?.defaultConfiguration.configFile ?? schedulerConfiguration)} spellCheck={false} required /></label>}
        {kind === 'descheduler' && <><label>Configuration<textarea className="strategy-config-editor" name="configFile" rows={20} defaultValue={String(editing?.defaultConfiguration.configFile ?? deschedulerConfiguration)} spellCheck={false} required /></label><label>Interval (s)<input name="intervalSeconds" type="number" min={5} max={86400} defaultValue={Number(editing?.defaultConfiguration.intervalSeconds ?? 60)} required /></label></>}
        {kind === 'autoscaler' && <><div className="field-row"><label>Interval (s)<input name="intervalSeconds" type="number" min={5} max={3600} defaultValue={Number(defaults?.intervalSeconds ?? 15)} required /></label><label>Minimum replicas<input name="minReplicas" type="number" min={1} max={1000} defaultValue={boundsRequired ? Number(defaults?.minReplicas ?? 1) : defaults?.minReplicas as number | undefined} placeholder={boundsRequired ? undefined : 'Not set'} required={boundsRequired} /></label><label>Maximum replicas<input name="maxReplicas" type="number" min={1} max={1000} defaultValue={boundsRequired ? Number(defaults?.maxReplicas ?? 10) : defaults?.maxReplicas as number | undefined} placeholder={boundsRequired ? undefined : 'Not set'} required={boundsRequired} /></label></div>{!boundsRequired && <p className="field-help">The replica bounds are optional: leave them empty when the autoscaler keeps bounds of its own, and they are not passed to it.</p>}<label>Configuration{plugin?.schema.properties?.parameters?.description && <small>{plugin.schema.properties.parameters.description}</small>}<textarea className="strategy-config-editor" name="parameters" rows={20} defaultValue={typeof defaults?.parameters === 'string' ? defaults.parameters : JSON.stringify(defaults?.parameters ?? {}, null, 2)} spellCheck={false} required /></label></>}
      </details>}
      <div className="modal-actions"><button type="button" className="button secondary" onClick={close}>Cancel</button><button className="button primary" disabled={pending}>{pending ? 'Validating…' : 'Validate and save'}</button></div>
    </form>
  </Dialog>
}

const schedulerConfiguration = `apiVersion: kubescheduler.config.k8s.io/v1
kind: KubeSchedulerConfiguration
profiles:
  - schedulerName: kubephos-managed
leaderElection:
  leaderElect: false`

const deschedulerConfiguration = `apiVersion: descheduler/v1alpha2
kind: DeschedulerPolicy
profiles:
  - name: network-aware
    pluginConfig:
      - name: DefaultEvictor
        args:
          podProtections:
            defaultDisabled:
              - PodsWithLocalStorage
      - name: NetworkAware
        args:
          minPodAgeSeconds: 10
          minPodIndex: 0
          minCommunicationCost: 0
          minCostImprovement: 0
          maxPodsToEvict: 1
          latencyWeight: 1
          bandwidthWeight: 1
          packetLossWeight: 1
          ignoreSameZoneNetworkCost: true
    plugins:
      deschedule:
        enabled:
          - NetworkAware`
