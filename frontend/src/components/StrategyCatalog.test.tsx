import {fireEvent, render, screen, waitFor} from '@testing-library/react'
import {beforeEach, describe, expect, it, vi} from 'vitest'
import type {CatalogStrategy, Plugin} from '../types'
import {StrategyCatalog} from './StrategyCatalog'

const imagePlugin = (kind: CatalogStrategy['kind']): Plugin => ({id: `${kind}-image`, name: `Image ${kind}`, version: '1', description: '', schema: {properties: {image: {type: 'string', format: 'kubephos-strategy-image'}}}, capabilities: [`${kind}.kubernetes.install`], runtime: {kind: 'process'}})
const hpa: Plugin = {id: 'hpa', name: 'Horizontal Pod Autoscaler', version: '1', description: '', schema: {properties: {clusterConnectionRef: {type: 'string', format: 'kubephos-artifact-ref'}, minReplicas: {type: 'integer', title: 'Minimum replicas', minimum: 1, default: 1}, cpuUtilization: {type: 'integer', title: 'Target CPU (%)', minimum: 1, maximum: 500, default: 70}, targetOverrides: {type: 'string'}}}, capabilities: ['autoscaler.kubernetes.install'], runtime: {kind: 'process'}}
const plugins = [imagePlugin('scheduler'), imagePlugin('descheduler'), imagePlugin('autoscaler')]
const strategy = (kind: CatalogStrategy['kind'], name: string): CatalogStrategy => ({id: name, workspaceId: 'workspace', harborResourceId: 'harbor', name, kind, pluginId: `${kind}-image`, sourceImage: `example.org/${name}:v1`, defaultConfiguration: {}, operationId: 'operation', status: 'ready', createdAt: '', updatedAt: ''})
const items = [strategy('scheduler', 'sample-scheduler'), strategy('descheduler', 'sample-descheduler'), strategy('autoscaler', 'sample-autoscaler')]

describe('catalog categories', () => {
  beforeEach(() => {window.location.hash = '#catalog'; HTMLDialogElement.prototype.showModal = function () { this.setAttribute('open', '') }; HTMLDialogElement.prototype.close = function () { this.removeAttribute('open') }})


  it.each([['scheduler', 'sample-scheduler'], ['descheduler', 'sample-descheduler'], ['autoscaler', 'sample-autoscaler']] as const)('shows only %s entries in its tab', (kind, name) => {
    render(<StrategyCatalog kind={kind} items={items} plugins={plugins} workspaces={[]} session={{authenticated: true}} isAdmin={false} changed={async () => {}} openOperation={() => {}} />)
    expect(screen.getByText(name)).toBeInTheDocument()
    for (const item of items.filter(item => item.kind !== kind)) expect(screen.queryByText(item.name)).not.toBeInTheDocument()
    expect(screen.queryByText(/strategy images/i)).not.toBeInTheDocument()
  })

  it('offers view, settings edit and guarded delete actions on an imported image', () => {
    render(<StrategyCatalog kind="scheduler" items={[{...items[0], status: 'succeeded'}]} plugins={plugins} workspaces={[]} session={{authenticated: true}} isAdmin changed={async () => {}} openOperation={() => {}} />)
    expect(screen.getByRole('button', {name: 'View sample-scheduler details'})).toBeInTheDocument()
    expect(screen.getByRole('button', {name: 'Delete sample-scheduler'})).toBeEnabled()
    expect(screen.getByText('Ready')).toBeInTheDocument()
    expect(screen.queryByText('succeeded')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', {name: 'Activity'})).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', {name: 'View sample-scheduler details'}))
    expect(screen.getByText('Ready')).toBeInTheDocument()
  })

  it('keeps the public image form free of an explicit Harbor selection', () => {
    render(<StrategyCatalog kind="scheduler" items={[]} plugins={plugins} workspaces={[]} session={{authenticated: true}} isAdmin changed={async () => {}} openOperation={() => {}} />)

    fireEvent.click(screen.getByRole('button', {name: 'Add scheduler'}))

    expect(screen.getByRole('textbox', {name: 'Name'})).toBeInTheDocument()
    expect(screen.getByRole('textbox', {name: 'Image'})).toHaveAttribute('placeholder', 'ghcr.io/team/scheduler:v1.2.0')
    expect(screen.getByRole('textbox', {name: 'Configuration'})).toBeInTheDocument()
    expect(screen.queryByRole('combobox', {name: 'Harbor registry'})).not.toBeInTheDocument()
  })

  it('enables NetworkAware without storing experiment-specific selectors', () => {
    render(<StrategyCatalog kind="descheduler" items={[]} plugins={plugins} workspaces={[]} session={{authenticated: true}} isAdmin changed={async () => {}} openOperation={() => {}} />)
    fireEvent.click(screen.getByRole('button', {name: 'Add descheduler'}))
    const policy = (screen.getByRole('textbox', {name: 'Configuration'}) as HTMLTextAreaElement).value
    expect(policy).toContain('name: NetworkAware')
    expect(policy).toContain('maxPodsToEvict: 1')
    expect(policy).not.toContain('namespaces:')
    expect(policy).not.toContain('labelSelector:')
  })
  it.each(['scheduler', 'descheduler', 'autoscaler'] as const)('updates the %s image while preserving the catalog entry and defaults', async kind => {
    const item = {...strategy(kind, `sample-${kind}`), status: 'succeeded', defaultConfiguration: kind === 'autoscaler' ? {intervalSeconds: 30, minReplicas: 2, maxReplicas: 20, parameters: '{\"threshold\":42}'} : kind === 'descheduler' ? {configFile: 'saved policy', intervalSeconds: 90} : {configFile: 'saved configuration'}}
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(item), {status: 200, headers: {'Content-Type': 'application/json'}}))
    vi.stubGlobal('fetch', fetch)
    const changed = vi.fn().mockResolvedValue(undefined)
    render(<StrategyCatalog kind={kind} items={[item]} plugins={plugins} workspaces={[]} session={{authenticated: true, csrfToken: 'csrf'}} isAdmin changed={changed} openOperation={() => {}} />)
    fireEvent.click(screen.getByRole('button', {name: `Edit ${item.name} settings`}))
    const image = screen.getByRole('textbox', {name: 'Image'})
    expect(image).toHaveValue(item.sourceImage)
    fireEvent.change(image, {target: {value: `example.org/sample-${kind}:v2`}})
    fireEvent.click(screen.getByRole('button', {name: 'Validate and save'}))
    await waitFor(() => expect(changed).toHaveBeenCalledOnce())
    expect(fetch).toHaveBeenCalledWith(`/api/v1/catalog/strategies/${item.id}`, expect.objectContaining({method: 'PUT', body: JSON.stringify({workspaceId: '', name: item.name, kind, pluginId: `${kind}-image`, sourceImage: `example.org/sample-${kind}:v2`, defaultConfiguration: kind === 'autoscaler' ? {...item.defaultConfiguration, parameters: JSON.stringify({threshold: 42}, null, 2)} : item.defaultConfiguration})}))
    vi.unstubAllGlobals()
  })

  it.each(['scheduler', 'descheduler', 'autoscaler'] as const)('saves edited %s settings', async kind => {
    const defaults = kind === 'autoscaler' ? {intervalSeconds: 30, minReplicas: 2, maxReplicas: 20, parameters: '{"threshold":42}'} : kind === 'descheduler' ? {configFile: 'saved policy', intervalSeconds: 90} : {configFile: 'saved configuration'}
    const item = {...strategy(kind, `sample-${kind}`), status: 'succeeded', defaultConfiguration: defaults}
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(item), {status: 200, headers: {'Content-Type': 'application/json'}}))
    vi.stubGlobal('fetch', fetch)
    const changed = vi.fn().mockResolvedValue(undefined)
    render(<StrategyCatalog kind={kind} items={[item]} plugins={plugins} workspaces={[]} session={{authenticated: true}} isAdmin changed={changed} openOperation={() => {}} />)
    fireEvent.click(screen.getByRole('button', {name: `Edit ${item.name} settings`}))
    expect(screen.getByRole('textbox', {name: 'Name'})).toHaveValue(item.name)
    fireEvent.change(screen.getByRole('textbox', {name: 'Name'}), {target: {value: 'renamed-strategy'}})
    let expected: Record<string, unknown>
    if (kind === 'autoscaler') {
      expect(screen.getByRole('spinbutton', {name: 'Minimum replicas'})).toHaveValue(2)
      fireEvent.change(screen.getByRole('spinbutton', {name: 'Minimum replicas'}), {target: {value: '4'}})
      fireEvent.change(screen.getByRole('textbox', {name: 'Configuration'}), {target: {value: '{"threshold":70}'}})
      expected = {intervalSeconds: 30, minReplicas: 4, maxReplicas: 20, parameters: JSON.stringify({threshold: 70}, null, 2)}
    } else {
      const config = screen.getByRole('textbox', {name: 'Configuration'})
      expect(config).toHaveValue(defaults.configFile)
      fireEvent.change(config, {target: {value: 'updated configuration'}})
      expected = {configFile: 'updated configuration'}
      if (kind === 'descheduler') {
        fireEvent.change(screen.getByRole('spinbutton', {name: 'Interval (s)'}), {target: {value: '120'}})
        expected.intervalSeconds = 120
      }
    }
    fireEvent.click(screen.getByRole('button', {name: 'Validate and save'}))
    await waitFor(() => expect(changed).toHaveBeenCalledOnce())
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toMatchObject({name: 'renamed-strategy', sourceImage: item.sourceImage, defaultConfiguration: expected})
    vi.unstubAllGlobals()
  })

  it('offers only custom autoscalers when adding to the catalog', () => {
    render(<StrategyCatalog kind="autoscaler" items={[]} plugins={[...plugins, hpa]} workspaces={[]} session={{authenticated: true}} isAdmin changed={async () => {}} openOperation={() => {}} />)
    fireEvent.click(screen.getByRole('button', {name: 'Add autoscaler'}))
    expect(screen.queryByRole('combobox', {name: 'Type'})).not.toBeInTheDocument()
    expect(screen.queryByRole('option', {name: 'Horizontal Pod Autoscaler'})).not.toBeInTheDocument()
    expect(screen.getByRole('textbox', {name: 'Image'})).toBeRequired()
    expect(screen.queryByRole('spinbutton', {name: /Target CPU/})).not.toBeInTheDocument()
  })

  it('disables catalog creation when only HPA is installed', () => {
    render(<StrategyCatalog kind="autoscaler" items={[]} plugins={[hpa]} workspaces={[]} session={{authenticated: true}} isAdmin changed={async () => {}} openOperation={() => {}} />)
    expect(screen.getByRole('button', {name: 'Add autoscaler'})).toBeDisabled()
  })

  const controller: Plugin = {id: 'controller', name: 'Autoscaler controller', version: '1', description: '', schema: {properties: {image: {type: 'string', format: 'kubephos-strategy-image'}, buildRef: {type: 'string', format: 'kubephos-artifact-ref'}, parameters: {type: 'string'}}}, capabilities: ['autoscaler.kubernetes.install'], runtime: {kind: 'process'}}
  const json = (value: unknown) => new Response(JSON.stringify(value), {status: 200, headers: {'Content-Type': 'application/json'}})

  it('connects an autoscaler to a Git repository after reading its descriptor', async () => {
    const descriptor = {metadata: {name: 'cb-autoscaler'}, spec: {build: {context: 'manifests', dockerfile: 'Dockerfile'}, defaults: {intervalSeconds: 30, minReplicas: 2, maxReplicas: 8}, parameters: {TARGET: {title: 'Target', default: '0.7'}}, permissions: ['scale-workloads']}}
    const fetch = vi.fn().mockResolvedValueOnce(json({commit: '0123456789abcdef0123456789abcdef01234567', descriptor})).mockResolvedValueOnce(json(strategy('autoscaler', 'cb')))
    vi.stubGlobal('fetch', fetch)
    const changed = vi.fn().mockResolvedValue(undefined)
    render(<StrategyCatalog kind="autoscaler" items={[]} plugins={[controller]} workspaces={[]} session={{authenticated: true}} isAdmin changed={changed} openOperation={() => {}} />)
    fireEvent.click(screen.getByRole('button', {name: 'Add autoscaler'}))
    fireEvent.change(screen.getByRole('combobox', {name: 'Source'}), {target: {value: 'repository'}})
    expect(screen.queryByRole('textbox', {name: 'Image'})).not.toBeInTheDocument()
    expect(screen.getByText('How to prepare your repository')).toBeInTheDocument()
    expect(screen.getByLabelText('descriptor template')).toHaveTextContent('kind: Autoscaler')
    expect(screen.getByRole('region', {name: 'How the image is built'})).toHaveTextContent('Its own Harbor project and robot')
    expect(screen.getByRole('region', {name: 'How the image is built'})).toHaveTextContent('The 3 latest images of each repository')
    fireEvent.click(screen.getByRole('tab', {name: 'kubephos-entrypoint.sh'}))
    expect(screen.getByRole('button', {name: 'Copy entrypoint template'})).toBeInTheDocument()
    fireEvent.change(screen.getByRole('textbox', {name: 'Name'}), {target: {value: 'cb'}})
    fireEvent.change(screen.getByRole('textbox', {name: 'Repository URL'}), {target: {value: 'https://github.com/team/autoscaler'}})
    fireEvent.change(screen.getByLabelText(/Access token/), {target: {value: 'secret'}})
    fireEvent.click(screen.getByRole('button', {name: 'Check repository'}))
    expect(await screen.findByText('Scale Deployments and StatefulSets')).toBeInTheDocument()
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toMatchObject({repositoryURL: 'https://github.com/team/autoscaler', branch: 'main', token: 'secret'})
    expect(screen.getByRole('spinbutton', {name: 'Minimum replicas'})).toHaveValue(2)
    fireEvent.click(screen.getByRole('button', {name: 'Validate and save'}))
    await waitFor(() => expect(changed).toHaveBeenCalledOnce())
    const body = JSON.parse(fetch.mock.calls[1][1].body)
    expect(body).toMatchObject({sourceImage: '', source: {repositoryURL: 'https://github.com/team/autoscaler', branch: 'main', commit: '', token: 'secret', removeToken: false}, defaultConfiguration: {intervalSeconds: 30, minReplicas: 2, maxReplicas: 8}})
    expect(JSON.parse(body.defaultConfiguration.parameters)).toEqual({TARGET: '0.7'})
    vi.unstubAllGlobals()
  })

  it('leaves the replica bounds of an autoscaler controller unset when they are empty', async () => {
    const fetch = vi.fn().mockResolvedValue(json(strategy('autoscaler', 'bandit')))
    vi.stubGlobal('fetch', fetch)
    const changed = vi.fn().mockResolvedValue(undefined)
    render(<StrategyCatalog kind="autoscaler" items={[]} plugins={[controller]} workspaces={[]} session={{authenticated: true}} isAdmin changed={changed} openOperation={() => {}} />)
    fireEvent.click(screen.getByRole('button', {name: 'Add autoscaler'}))
    fireEvent.change(screen.getByRole('textbox', {name: 'Name'}), {target: {value: 'bandit'}})
    fireEvent.change(screen.getByRole('textbox', {name: 'Image'}), {target: {value: 'ghcr.io/team/bandit:v1'}})
    expect(screen.getByRole('spinbutton', {name: 'Minimum replicas'})).not.toBeRequired()
    expect(screen.getByRole('spinbutton', {name: 'Minimum replicas'})).toHaveValue(null)
    fireEvent.change(screen.getByRole('spinbutton', {name: 'Maximum replicas'}), {target: {value: '6'}})
    fireEvent.click(screen.getByRole('button', {name: 'Validate and save'}))
    await waitFor(() => expect(changed).toHaveBeenCalledOnce())
    const {defaultConfiguration} = JSON.parse(fetch.mock.calls[0][1].body)
    expect(defaultConfiguration).toMatchObject({intervalSeconds: 15, maxReplicas: 6})
    expect(defaultConfiguration).not.toHaveProperty('minReplicas')
    vi.unstubAllGlobals()
  })

  it('leaves the repository of a private entry to the person who added its token', async () => {
    const item: CatalogStrategy = {...strategy('autoscaler', 'cb'), pluginId: 'controller', sourceImage: '', status: 'succeeded', source: {repositoryURL: 'https://github.com/team/autoscaler', branch: 'main', permissions: ['scale-workloads']}, sourcePrivate: true, sourceTokenOwned: false, defaultConfiguration: {intervalSeconds: 30, minReplicas: 1, maxReplicas: 10, parameters: '{}'}}
    const fetch = vi.fn().mockResolvedValue(json(item))
    vi.stubGlobal('fetch', fetch)
    const changed = vi.fn().mockResolvedValue(undefined)
    render(<StrategyCatalog kind="autoscaler" items={[item]} plugins={[controller]} workspaces={[]} session={{authenticated: true}} isAdmin changed={changed} openOperation={() => {}} />)
    fireEvent.click(screen.getByRole('button', {name: 'Edit cb settings'}))
    expect(screen.getByRole('note')).toHaveTextContent('Another user added the access token')
    expect(screen.getByRole('textbox', {name: 'Repository URL'})).toBeDisabled()
    fireEvent.click(screen.getByRole('button', {name: 'Validate and save'}))
    await waitFor(() => expect(changed).toHaveBeenCalledOnce())
    expect(JSON.parse(fetch.mock.calls[0][1].body)).not.toHaveProperty('source')
    vi.unstubAllGlobals()
  })
})
