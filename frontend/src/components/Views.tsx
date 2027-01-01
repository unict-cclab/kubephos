import {ClusterAutoscalers} from './ClusterAutoscalers'
import {clusterConnectionNames} from '../clusterConnections'
import {parseDetailRoute} from '../detailRoute'
import {ApplicationDeploymentsView} from './ApplicationDeploymentsView'
import {ComparisonsView} from './ComparisonsView'
import type {ClusterAction} from '../clusterActions'
import {Status, statusLabel} from './Status'
export {Status} from './Status'
import {ResourceStatus} from './ResourceConnectivity'
import {resourceStatus} from '../connectivity'
import {ResourceListAction, ResourceListHeading, ResourceListPage} from './ResourceListHeading'
import {ActionIcon} from './ActionIcon'
import {lazy, Suspense, useEffect, useState} from 'react'
import {formatDate, formatRelativeTime} from '../lib'
import {useDetailRoute} from '../detailRoute'
import type {AdminRequest, Application, Artifact, AuditEvent, CatalogStrategy, ClusterUserAssignment, Connection, Credential, Experiment, ExperimentConfiguration, InfrastructureResource, ManagedResource, Operation, Pipeline, PipelineRun, Plugin, PluginImportJob, PluginPackage, PluginRuntimeStatus, Session, SystemStatus, OverviewData, User, View, Workspace} from '../types'
import {ExperimentConfigurationsView} from './ExperimentConfigurationsView'
import {ExperimentsHistoryView} from './ExperimentsHistoryView'
import {ResourceDetailsPage} from './ResourceDetailsDialog'
import {StrategyCatalog} from './StrategyCatalog'
import {ModelCatalogContent, useCatalogModels} from './ModelCatalog'
import {ResourceListTable} from './ResourceListTable'
import {ApplicationDetailsPage} from './ApplicationDetailsDialog'
import {ConnectionDetailsPage} from './ConnectionDetailsPage'
import type {SectionIconKind} from './SectionIcon'
import {SetupJourney, setupSteps} from './SetupJourney'
import {ResourceAction} from './ResourceAction'
import {UsersView} from '../users/UsersView'
import {RequestsView} from './RequestsView'
const TelegramAdministration = lazy(() => import('./TelegramSettings').then(module => ({default: module.TelegramAdministration})))
const AlertRulesView = lazy(() => import('./AlertRulesView').then(module => ({default: module.AlertRulesView})))
const SimulatorView = lazy(() => import('../simulator/SimulatorView').then(module => ({default: module.SimulatorView})))
const AssistantSettings = lazy(() => import('../assistant/AssistantSettings').then(module => ({default: module.AssistantSettings})))
import {AdministrationView} from './AdministrationView'

interface ViewProps {
  overview?: OverviewData | null
  view: View
  system: SystemStatus | null
  pluginRuntime: PluginRuntimeStatus | null
  workspaces: Workspace[]
  pipelines: Pipeline[]
  pipelineRuns: PipelineRun[]
  operations: Operation[]
  artifacts: Artifact[]
  experiments: Experiment[]
  experimentConfigurations: ExperimentConfiguration[]
  plugins: Plugin[]
  pluginPackages: PluginPackage[]
  pluginImports: PluginImportJob[]
  applications: Application[]
  strategies: CatalogStrategy[]
  credentials: Credential[]
  connections: Connection[]
  machineTemplates: ManagedResource[]
  infrastructureServices: ManagedResource[]
  deployments?: ManagedResource[]
  kubernetesClusters: ManagedResource[]
  resources: InfrastructureResource[]
  audit: AuditEvent[]
  users: User[]
  clusterAssignments: ClusterUserAssignment[]
  adminRequests: AdminRequest[]
  session: Session
  changed: (message?: string) => Promise<void>
  isAdmin: boolean
  navigate: (view: View) => void
  openOperation: (id: string) => void
  openPipelineRun?: (id: string) => void
  importApplication: () => void
  deleteApplication: (application: Application) => Promise<boolean>
  addConnection: () => void
  addMachineTemplate: () => void
  addInfrastructureService: (kind: 'harbor' | 'nfs' | 'vm') => void
  deleteConnection: (id: string, name: string) => Promise<void>
  deleteMachineTemplate: (id: string, name: string) => Promise<void>
  retryMachineTemplate: (template: ManagedResource) => Promise<void>
  deleteInfrastructureService: (id: string, name: string) => Promise<void>
  addKubernetesCluster: () => void
  deleteKubernetesCluster: (id: string, name: string) => Promise<void>
  recreateKubernetesCluster: (id: string, name: string) => Promise<void>
  clusterActions: Record<string, ClusterAction>
}

export function Views(props: ViewProps) {
  return <>
    {props.view === 'deployments' && <section className="view active"><ApplicationDeploymentsView {...props} /></section>}
    {props.view === 'overview' && <section className="view active">
      <Overview {...props} />
    </section>}
    {props.view === 'results' && <section className="view active">
      <ExperimentsHistoryView experiments={props.experiments} configurations={props.experimentConfigurations} artifacts={props.artifacts} operations={props.operations} workspaces={props.workspaces} session={props.session} changed={props.changed} openOperation={props.openOperation} openPipelineRun={props.openPipelineRun} />
    </section>}
    {props.view === 'comparisons' && <section className="view active"><ComparisonsView experiments={props.experiments} artifacts={props.artifacts} operations={props.operations} workspaces={props.workspaces} session={props.session} changed={props.changed} openOperation={props.openOperation} openPipelineRun={props.openPipelineRun} /></section>}
    {props.view === 'catalog' && <section className="view active">
      <CatalogView {...props} />
    </section>}
    {props.view === 'infrastructure' && <section className="view active">
      <Infrastructure {...props} />
    </section>}
    {props.view === 'kubernetes' && <section className="view active">
      <Kubernetes {...props} />
    </section>}
    {props.view === 'experiments' && <section className="view active">
      <ExperimentConfigurationsView items={props.experimentConfigurations} experiments={props.experiments} artifacts={props.artifacts} operations={props.operations} clusters={props.kubernetesClusters} workspaces={props.workspaces} applications={props.applications} plugins={props.plugins} strategies={props.strategies} session={props.session} isAdmin={props.isAdmin} changed={props.changed} openOperation={props.openOperation} openExperiment={id => {window.location.hash = `results/instance/${encodeURIComponent(id)}`} } />
    </section>}
    {props.view === 'notifications' && props.isAdmin && <section className="view active"><Suspense fallback={<p role="status">Loading notifications…</p>}><TelegramAdministration session={props.session}/></Suspense></section>}
    {props.view === 'alert-rules' && props.isAdmin && <section className="view active"><Suspense fallback={<p role="status">Loading alert rules…</p>}><AlertRulesView session={props.session}/></Suspense></section>}
    {props.view === 'simulator' && props.isAdmin && <section className="view active"><Suspense fallback={<p role="status">Loading the simulator…</p>}><SimulatorView session={props.session}/></Suspense></section>}
    {props.view === 'assistant' && props.isAdmin && <section className="view active"><Suspense fallback={<p role="status">Loading assistant settings…</p>}><AssistantSettings session={props.session} connections={props.connections} templates={props.machineTemplates} users={props.users}/></Suspense></section>}
    {props.view === 'administration' && props.isAdmin && <section className="view active"><AdministrationView session={props.session} changed={props.changed} /></section>}
    {props.view === 'requests' && <section className="view active"><RequestsView requests={props.adminRequests} isAdmin={props.isAdmin} session={props.session} changed={props.changed} /></section>}
    {props.view === 'users' && <section className="view active">
      {props.isAdmin && <UsersView users={props.users} assignments={props.clusterAssignments} clusters={props.kubernetesClusters} session={props.session} changed={props.changed} />}
    </section>}
  </>
}

const todayLabel = new Intl.DateTimeFormat('en', {weekday: 'long', day: 'numeric', month: 'long'})

function Overview(props: ViewProps) {
  const configurations = props.overview?.configurationCount ?? props.experimentConfigurations.length
  const clusters = props.kubernetesClusters.filter(item => resourceStatus(item) === 'ready').length
  const active = props.overview?.activeExperiments ?? props.experiments.filter(item => ['queued', 'running', 'initializing', 'initialized'].includes(item.status)).length
  const completed = props.overview?.completedExperiments ?? props.experiments.filter(item => item.status === 'succeeded').length
  const activity = buildRecentActivity({experiments: props.overview?.recentExperiments ?? props.experiments, configurations: props.overview?.recentConfigurations ?? props.experimentConfigurations, connections: props.connections, resources: [...props.machineTemplates, ...props.infrastructureServices, ...props.kubernetesClusters], applications: props.applications, ownedBy: props.isAdmin ? undefined : props.session.user?.id ?? ''})
  const username = props.session.user?.username
  const steps = setupSteps({isAdmin: props.isAdmin, connections: props.connections.length, readyClusters: clusters, configurations, completedExperiments: completed})
  const setupComplete = steps.every(step => step.done)
  return <div className="overview">
    <div className="overview-main">
      <header className="overview-greeting">
        <p className="page-eyebrow">{todayLabel.format(new Date())}</p>
        <h2>{username ? `Welcome back, ${username}` : 'Welcome to KubePhos'}</h2>
        <p>{setupComplete ? 'Your workspace is ready. Here is where things stand.' : 'Follow the steps below to run your first experiment.'}</p>
      </header>
      <SetupJourney steps={steps} navigate={props.navigate} />
      <div className="stats-grid">
        <Stat label="Ready clusters" value={clusters} open={() => props.navigate('kubernetes')} />
        <Stat label="Configurations" value={configurations} open={() => props.navigate('experiments')} />
        <Stat label="In progress" value={active} open={() => props.navigate('results')} />
        <Stat label="Completed" value={completed} open={() => props.navigate('results')} />
      </div>
    </div>
    <aside className="overview-activity" aria-labelledby="overview-activity-title">
      <h2 id="overview-activity-title">Activity</h2>
      <RecentActivity items={activity} />
    </aside>
  </div>
}

function Stat({label, value, open}: {label: string; value?: number; open: () => void}) {
  return <button type="button" className="stat-card" onClick={open}>
    <span className="stat-label">{label}</span>
    <span className="stat-arrow"><ActionIcon name="right" /></span>
    <strong className="stat-value">{value ?? '—'}</strong>
  </button>
}

function Heading({title, action, icon}: {title: string; action?: React.ReactNode; icon: SectionIconKind}) {
  return <ResourceListHeading title={title} icon={icon} action={action} />
}

export interface RecentActivityItem {
  id: string
  title: string
  detail: string
  status: string
  createdAt: string
  href: string
}

// With ownedBy set (other users), the feed shows only that user's experiments and
// configurations plus the resources the API already limits them to, such as assigned clusters.
export function buildRecentActivity({experiments, configurations, connections, resources, applications, ownedBy}: {experiments: Pick<Experiment, 'id' | 'ownerUserId' | 'name' | 'status' | 'createdAt' | 'updatedAt'>[]; configurations: Pick<ExperimentConfiguration, 'id' | 'ownerUserId' | 'name' | 'validation' | 'createdAt' | 'updatedAt'>[]; connections: Connection[]; resources: ManagedResource[]; applications: Application[]; ownedBy?: string}): RecentActivityItem[] {
  if (ownedBy !== undefined) {
    experiments = experiments.filter(item => item.ownerUserId === ownedBy)
    configurations = configurations.filter(item => item.ownerUserId === ownedBy)
    applications = []
  }
  const experimentTitles: Record<string, string> = {queued: 'Experiment queued', running: 'Experiment in progress', succeeded: 'Experiment completed', failed: 'Experiment failed', canceled: 'Experiment stopped', cancelled: 'Experiment stopped'}
  const resourceTitles: Record<string, (label: string) => string> = {
    pending: label => `Preparing ${label.toLowerCase()}`,
    provisioning: label => `Creating ${label.toLowerCase()}`,
    ready: label => `${label} ready`,
    maintaining: label => `Maintaining ${label.toLowerCase()}`,
    'maintenance-failed': label => `${label} maintenance failed`,
    recreating: label => `Recreating ${label.toLowerCase()}`,
    deleting: label => `Deleting ${label.toLowerCase()}`,
    failed: label => `${label} failed`,
    'recreation-failed': label => `${label} recreation failed`
  }
  const resourceLabels: Record<string, string> = {'machine-template': 'VM template', harbor: 'Harbor registry', nfs: 'NFS server', 'kubernetes-cluster': 'Kubernetes cluster'}
  const values: RecentActivityItem[] = [
    ...experiments.map(item => ({id: `experiment-${item.id}`, title: experimentTitles[item.status] ?? 'Experiment updated', detail: item.name, status: item.status, createdAt: item.updatedAt || item.createdAt, href: `results/instance/${encodeURIComponent(item.id)}`})),
    ...resources.map(item => {
      const label = resourceLabels[item.kind] ?? 'Resource'
      return {id: `resource-${item.id}`, title: (resourceTitles[item.status] ?? ((value: string) => `${value} updated`))(label), detail: item.name, status: item.status, createdAt: item.updatedAt || item.createdAt, href: `${item.kind === 'kubernetes-cluster' ? 'kubernetes' : 'infrastructure'}/resource/${encodeURIComponent(item.id)}`}
    }),
    ...configurations.map(item => ({id: `configuration-${item.id}`, title: 'Experiment configuration updated', detail: item.name, status: item.validation.valid ? 'validated' : 'invalid', createdAt: item.updatedAt || item.createdAt, href: `experiments/configuration/${encodeURIComponent(item.id)}`})),
    ...connections.map(item => ({id: `connection-${item.id}`, title: 'Proxmox connection added', detail: item.name, status: 'ready', createdAt: item.updatedAt || item.createdAt, href: `infrastructure/connection/${encodeURIComponent(item.id)}`})),
    ...applications.filter(item => item.updatedAt || item.createdAt).map(item => ({id: `application-${item.reference}`, title: 'Application added to library', detail: item.name, status: 'ready', createdAt: item.updatedAt || item.createdAt || '', href: `catalog/application/${encodeURIComponent(item.reference)}`}))
  ]
  return values.filter(item => item.createdAt).sort((left, right) => Date.parse(right.createdAt) - Date.parse(left.createdAt)).slice(0, 6)
}

function RecentActivity({items}: {items: RecentActivityItem[]}) {
  if (!items.length) return <Empty title="No activity yet">Changes to clusters, configurations and experiments appear here.</Empty>
  return <ol className="activity-feed">{items.map(item => <li key={item.id}>
    <button type="button" className="activity-item" onClick={() => {window.location.hash = item.href}}>
      <span className="activity-copy"><strong>{item.title}</strong><span>{item.detail}</span></span>
      <span className="activity-meta"><Status value={item.status} /><time dateTime={item.createdAt} title={formatDate(item.createdAt)}>{formatRelativeTime(item.createdAt)}</time></span>
    </button>
  </li>)}</ol>
}

function CatalogView(props: ViewProps) {
  const modelCatalog = useCatalogModels()
  const detail = useDetailRoute('catalog')
  const [activeTab, setActiveTab] = useState<'application' | 'model' | 'cluster-autoscalers' | CatalogStrategy['kind']>(window.location.hash==='#catalog/cluster-autoscalers'?'cluster-autoscalers':'application')
  const visibleApplications = props.applications.filter(item => item.origin !== 'generated').filter((item, index, items) => items.findIndex(candidate => candidate.id === item.id) === index)
  const application = detail.route?.kind === 'application' ? props.applications.find(item => item.reference === detail.route?.id) : undefined
  const selectedStrategy = detail.route?.kind === 'strategy' ? props.strategies.find(item => item.id === detail.route?.id) : undefined
  useEffect(() => {
    if (application) setActiveTab('application')
    if (detail.route?.kind === 'model') setActiveTab('model')
    if (selectedStrategy) setActiveTab(selectedStrategy.kind)
  }, [application?.reference, selectedStrategy?.id, selectedStrategy?.kind, detail.route?.kind])
  if (application) return <ApplicationDetailsPage application={application} close={detail.close} canDelete={props.isAdmin} remove={async item => {const removed = await props.deleteApplication(item); if (removed) detail.close(); return removed}} />
  const strategies = <StrategyCatalog kind={selectedStrategy?.kind ?? (activeTab === 'application' || activeTab === 'model' || activeTab === 'cluster-autoscalers' ? 'scheduler' : activeTab)} items={props.strategies} plugins={props.plugins} workspaces={props.workspaces} session={props.session} isAdmin={props.isAdmin} changed={props.changed} openOperation={props.openOperation} />
  if (detail.route?.kind === 'strategy') return strategies
  if (detail.route?.kind === 'model') return <ModelCatalogContent catalog={modelCatalog} session={props.session} isAdmin={props.isAdmin} changed={props.changed} />
  return <ResourceListPage title="Catalog" icon="catalog"><nav className="resource-tabs" aria-label="Catalog items">{([['application', 'Applications', visibleApplications.length], ['scheduler', 'Schedulers', props.strategies.filter(item => item.kind === 'scheduler').length], ['descheduler', 'Deschedulers', props.strategies.filter(item => item.kind === 'descheduler').length], ['autoscaler', 'Autoscalers', props.strategies.filter(item => item.kind === 'autoscaler').length], ['cluster-autoscalers', 'Cluster autoscalers', null], ['model', 'AI models', modelCatalog.loading ? '…' : modelCatalog.error ? '?' : modelCatalog.models.length]] as const).map(([tab, label, count]) => <button key={tab} className={activeTab === tab ? 'active' : ''} aria-current={activeTab === tab ? 'page' : undefined} onClick={() => setActiveTab(tab)}>{label}{count !== null && <span>{count}</span>}</button>)}</nav>{activeTab === 'application' && props.isAdmin && <ResourceListAction><ResourceAction action="create" label="Import application" onClick={props.importApplication} /></ResourceListAction>}{activeTab === 'application' ? <ApplicationTable items={visibleApplications} isAdmin={props.isAdmin} remove={props.deleteApplication} open={item => detail.open('application', item.reference)} /> : activeTab === 'cluster-autoscalers' ? <ClusterAutoscalers session={props.session}/> : activeTab === 'model' ? <ModelCatalogContent catalog={modelCatalog} session={props.session} isAdmin={props.isAdmin} changed={props.changed} /> : strategies}</ResourceListPage>
}

function ApplicationTable({items, isAdmin, remove, open}: {items: Application[]; isAdmin: boolean; remove: (application: Application) => Promise<boolean>; open: (application: Application) => void}) {
  return <ResourceListTable open={open} editable items={items.map(item => ({...item, createdAt: item.createdAt ?? '', updatedAt: item.updatedAt ?? ''}))} label="Applications" searchText={item => `${item.name} ${item.description}`} columns={[
    {label: 'Name', render: item => <h3>{item.name}</h3>},
    {label: 'Source', render: item => item.origin === 'built-in' ? 'Included' : 'Imported'},
    {label: 'Services', render: item => item.descriptor.spec?.valuesSchema?.['x-kubephos-dynamic-topology'] ? 'Configurable' : item.descriptor.spec?.interface?.components?.length ?? 0}
  ]} actions={item => <><ResourceAction action="view" label={`View ${item.name} details`} onClick={() => open(item)} />{isAdmin && <ResourceAction action="delete" label={`Delete ${item.name}`} onClick={() => void remove(item)} />}</>} />
}


function Infrastructure(props: ViewProps) {
  const detail = useDetailRoute('infrastructure')
  const requestedTab=()=>{const tab=window.location.hash.split('/')[1];return ['connections','templates','harbor','nfs','vm'].includes(tab)?tab as 'connections'|'templates'|'harbor'|'nfs'|'vm':'connections'}
  const [activeTab,setActiveTab]=useState(requestedTab)
  useEffect(()=>{const update=()=>{if(!parseDetailRoute(window.location.hash,'infrastructure'))setActiveTab(requestedTab())};window.addEventListener('hashchange',update);return()=>window.removeEventListener('hashchange',update)},[])
  const closeResource=()=>{detail.close();window.location.hash=`infrastructure/${activeTab}`}
  const selectedConnection = detail.route?.kind === 'connection' ? props.connections.find(item => item.id === detail.route?.id) : undefined
  const managedResources = [...props.machineTemplates, ...props.infrastructureServices, ...props.kubernetesClusters]
  const selectedServices = props.infrastructureServices.filter(item => item.kind === activeTab)
  const resource = detail.route?.kind === 'resource' ? managedResources.find(item => item.id === detail.route?.id) : undefined
  useEffect(() => {
    if (selectedConnection) setActiveTab('connections')
    if (resource?.kind === 'machine-template') setActiveTab('templates')
    if (resource?.kind === 'harbor' || resource?.kind === 'nfs' || resource?.kind === 'vm') setActiveTab(resource.kind)
  }, [selectedConnection?.id, resource?.id, resource?.kind])
  if (selectedConnection) return <ConnectionDetailsPage connection={selectedConnection} session={props.session} close={closeResource} />
  if (resource) return <ResourceDetailsPage resource={resource} close={closeResource} connections={props.connections} workspaces={props.workspaces} resources={managedResources} runs={props.pipelineRuns} pipelines={props.pipelines} session={props.session} openOperation={props.openOperation} openPipelineRun={props.openPipelineRun} />
  return <>
    <Heading title={{connections:"Proxmox connections",templates:"VM templates",harbor:"Harbor",nfs:"NFS",vm:"VMs"}[activeTab]} icon="infrastructure" action={props.isAdmin && (activeTab === 'connections' ? <ResourceAction action="create" label="New Proxmox connection" onClick={props.addConnection} /> : activeTab === 'templates' ? <ResourceAction action="create" label="New VM template" disabled={!props.connections.length} onClick={props.addMachineTemplate} /> : <ResourceAction action="create" label={activeTab === 'vm' ? 'New VM' : activeTab === 'harbor' ? 'New Harbor' : 'New NFS'} disabled={!props.machineTemplates.some(item => item.status === 'ready')} onClick={() => props.addInfrastructureService(activeTab)} />)} />

    {activeTab === 'connections' && (props.connections.length ? <ResourceListTable open={item => detail.open('connection', item.id)} editable items={props.connections} label="Proxmox connections" searchText={item => `${item.name} ${statusLabel(resourceStatus(item))}`} columns={[{label: 'Name', render: item => <h3>{item.name}</h3>}, {label: 'Status', render: item => <ResourceStatus resource={item} />}]} actions={item => <><ResourceAction action="view" label={`View ${item.name} details`} onClick={() => detail.open('connection', item.id)} />{props.isAdmin && <ResourceAction action="delete" label={`Delete ${item.name}`} onClick={() => void props.deleteConnection(item.id,item.name)} />}</>} /> : <Empty title="No Proxmox connections">Add a connection to provision machines.</Empty>)}
    {activeTab === 'templates' && (props.machineTemplates.length ? <ResourceListTable open={item => detail.open('resource', item.id)} editable items={props.machineTemplates} label="VM templates" searchText={item => `${item.name} ${statusLabel(resourceStatus(item))}`} columns={[{label: 'Name', render: item => <h3>{item.name}</h3>}, {label: 'Proxmox connection', render: item => props.connections.find(connection => connection.id === item.connectionId)?.name ?? '—'}, {label: 'Status', render: item => <ResourceStatus resource={item} />}]} actions={item => <><ResourceAction action="view" label={`View ${item.name} details`} onClick={() => detail.open('resource',item.id)} />{props.isAdmin && ['failed', 'canceled'].includes(item.status) && <ResourceAction action="retry" label={`Retry ${item.name}`} onClick={() => void props.retryMachineTemplate(item)} />}{props.isAdmin && <ResourceAction action="delete" label={`Delete ${item.name}`} disabled={!canDeleteManagedResource(item.status)} onClick={() => void props.deleteMachineTemplate(item.id,item.name)} />}</>} /> : <Empty title="No VM templates">Create a template to provision clusters.</Empty>)}
    {(activeTab === 'harbor' || activeTab === 'nfs' || activeTab === 'vm') && (selectedServices.length ? <ResourceListTable open={item => detail.open('resource', item.id)} editable items={selectedServices} label={activeTab === 'vm' ? 'VMs' : activeTab === 'harbor' ? 'Harbor registries' : 'NFS servers'} searchText={item => `${item.name} ${statusLabel(resourceStatus(item))}`} columns={[{label: 'Name', render: item => <h3>{item.name}</h3>}, {label: 'Proxmox connection', render: item => props.connections.find(connection => connection.id === item.connectionId)?.name ?? '—'}, ...(activeTab === 'vm' ? [{label: 'Proxmox server', render: (item: ManagedResource) => String(item.spec.node ?? '—')}, {label: 'IP address', render: (item: ManagedResource) => String(item.spec.address ?? '—')}] : []), {label: 'Status', render: item => <ResourceStatus resource={item} />}]} actions={item => <><ResourceAction action="view" label={`View ${item.name} details`} onClick={() => detail.open('resource',item.id)} />{props.isAdmin && <ResourceAction action="delete" label={`Delete ${item.name}`} disabled={!canDeleteManagedResource(item.status)} onClick={() => void props.deleteInfrastructureService(item.id,item.name)} />}</>} /> : <Empty title={`No ${activeTab === 'vm' ? 'VMs' : activeTab === 'harbor' ? 'Harbor registries' : 'NFS servers'}`}>Create one from a VM template.</Empty>)}

  </>
}

function Kubernetes(props: ViewProps) {
  const detail = useDetailRoute('kubernetes')
  const readyServices = props.infrastructureServices.filter(item => item.status === 'ready')
  const canCreate = props.machineTemplates.some(item => item.status === 'ready') && readyServices.some(item => item.kind === 'harbor') && readyServices.some(item => item.kind === 'nfs')
  const resource = detail.route?.kind === 'resource' ? props.kubernetesClusters.find(item => item.id === detail.route?.id) : undefined
  if (resource) return <ResourceDetailsPage resource={resource} close={detail.close} connections={props.connections} workspaces={props.workspaces} resources={[...props.machineTemplates, ...props.infrastructureServices, ...props.kubernetesClusters]} runs={props.pipelineRuns} pipelines={props.pipelines} session={props.session} openOperation={props.openOperation} openPipelineRun={props.openPipelineRun} recreate={() => props.recreateKubernetesCluster(resource.id, resource.name)} action={props.clusterActions[resource.id]} />
  return <>
    <Heading title="Kubernetes clusters" icon="kubernetes" action={props.isAdmin && <ResourceAction action="create" label="New cluster" disabled={!canCreate} onClick={props.addKubernetesCluster} />} />
    {props.kubernetesClusters.length ? <ResourceListTable open={item => detail.open('resource', item.id)} editable items={props.kubernetesClusters} label="Kubernetes clusters" searchText={item => [item.name, statusLabel(props.clusterActions[item.id] ?? resourceStatus(item)), props.connections.find(connection => connection.id === item.connectionId)?.name].filter(Boolean).join(' ')} columns={[
      {label: 'Name', render: item => <h3>{item.name}</h3>},
      {label: 'Proxmox connection', render: item => clusterConnectionNames(item, props.connections)},
      {label: 'Type', render: item => item.spec.mode === 'multi' ? 'Multi' : 'Single'},
      {label: 'Nodes', render: item => clusterNodeCount(item)},
      {label: 'Status', render: item => <ResourceStatus resource={item} override={props.clusterActions[item.id]} />},
    ]} actions={item => <><ResourceAction action="view" label={`View ${item.name} details`} onClick={() => detail.open('resource', item.id)} />{props.isAdmin && <ResourceAction action="delete" label={`Delete ${item.name}`} disabled={Boolean(props.clusterActions[item.id]) || !canDeleteKubernetesCluster(item.status)} onClick={() => void props.deleteKubernetesCluster(item.id, item.name)} />}</>} /> : props.isAdmin
      ? <Empty title="No Kubernetes cluster">Prepare a ready Harbor registry and NFS server in Infrastructure, then create your first cluster.</Empty>
      : <Empty title="No cluster assigned to you"><p>Clusters are created by administrators. Ask one to assign you a cluster.</p><button type="button" className="button secondary compact" onClick={() => props.navigate('requests')}>Ask an admin</button></Empty>}

  </>
}

// A template or a service can be deleted once its last workflow ended, failed ones included.
export function canDeleteManagedResource(status: string): boolean {
  return ['ready', 'failed', 'canceled', 'deletion-failed'].includes(status)
}

export function canDeleteKubernetesCluster(status: string): boolean {
  return ['ready', 'failed', 'recreation-failed', 'maintenance-failed', 'deletion-failed'].includes(status)
}

function poolCount(resource: ManagedResource, field: string): number {
  const pool = resource.spec?.[field]
  return pool && typeof pool === 'object' && 'count' in pool && typeof pool.count === 'number' ? pool.count : 0
}

function applicationPoolCount(resource: ManagedResource): number {
  const pools = resource.spec?.applicationPools
  return Array.isArray(pools) ? pools.reduce((total, pool) => total + (pool && typeof pool === 'object' && typeof pool.count === 'number' ? pool.count : 0), 0) : 0
}

function clusterNodeCount(resource: ManagedResource): number {
 if (resource.spec?.mode === 'multi' && Array.isArray(resource.spec.members)) return resource.spec.members.reduce((total: number, member) => total + (member && typeof member === 'object' ? clusterNodeCount({...resource, spec: member}) : 0), 0)
  const controlPlanes = Number(resource.spec?.controlPlanes ?? 0)
  return controlPlanes + poolCount(resource, 'managementPool') + applicationPoolCount(resource)
}


function Empty({title, children}: {title: string; children: React.ReactNode}) {
  return <div className="empty-state"><div><strong>{title}</strong>{children}</div></div>
}
