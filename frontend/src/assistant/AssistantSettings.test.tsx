import {act, fireEvent, render, screen, waitFor, within} from '@testing-library/react'
import {afterEach, expect, it, vi} from 'vitest'
import {AssistantSettings} from './AssistantSettings'
import {request} from '../api'
import type {Connection, ManagedResource, User} from '../types'
vi.mock('../api', () => ({request: vi.fn()}))
afterEach(() => {vi.resetAllMocks(); vi.useRealTimers()})

const session = {authenticated: true, csrfToken: 'csrf'}
const connections = [{id: 'conn', name: 'Proxmox lab'}] as Connection[]
const templates = [{id: 'template', name: 'ubuntu-24.04', kind: 'machine-template', status: 'ready', connectionId: 'conn', workspaceId: 'ws', spec: {diskGiB: 20}}] as unknown as ManagedResource[]
const disconnected = {configured: false, status: 'disconnected', enabled: false}
const server = {id: 'svc_1', name: 'angelo-ai', address: '192.0.2.30', node: 'pve-1', cores: 8, memoryMiB: 16384, diskGiB: 48, status: 'preparing', steps: [{title: 'Provision dedicated machine', status: 'succeeded'}, {title: 'Install and verify the AI server', status: 'running', progress: {percent: 40, detail: 'Downloading the model: 2000 of 5030 MB'}}]}
const everyone = {everyone: true, userIds: []}
const users = [{id: 'root', username: 'root', role: 'admin'}, {id: 'alice', username: 'alice', role: 'user'}, {id: 'bob', username: 'bob', role: 'user'}] as User[]
const render_ = () => render(<AssistantSettings session={session} connections={connections} templates={templates} users={users} />)

// Answers each request by its method and path, because the cards of the page ask in any order.
function serve(answers: Record<string, () => unknown>) {
  const all: typeof answers = {'GET /administration/assistant/access': () => everyone, ...answers}
  vi.mocked(request).mockImplementation(async (path: string, options?: RequestInit) => {
    const answer = all[`${options?.method ?? 'GET'} ${path}`]
    if (!answer) throw new Error(`unexpected ${path}`)
    return answer() as never
  })
}

it('connects an existing model server: test, choose a model, connect', async () => {
  serve({
    'GET /administration/assistant': () => disconnected,
    'POST /administration/assistant/models': () => ({models: ['gemma-3-4b', 'qwen3-8b']}),
    'PUT /administration/assistant': () => ({configured: true, status: 'connected', model: 'qwen3-8b', enabled: true, baseUrl: 'http://ai.lab:8080/v1'}),
  })
  render_()
  expect(await screen.findByText('Angelo is not connected')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', {name: 'Connect a server'}))
  fireEvent.change(screen.getByLabelText('Server address'), {target: {value: 'http://ai.lab:8080/v1'}})
  fireEvent.click(screen.getByRole('button', {name: 'Test connection'}))
  expect(await screen.findByText('Connected · 2 models available')).toBeInTheDocument()
  fireEvent.change(screen.getByLabelText('Model'), {target: {value: 'qwen3-8b'}})
  fireEvent.click(screen.getByRole('button', {name: 'Connect'}))
  await waitFor(() => expect(request).toHaveBeenCalledWith('/administration/assistant', {method: 'PUT', body: JSON.stringify({baseUrl: 'http://ai.lab:8080/v1', apiKey: '', model: 'qwen3-8b', enabled: true})}, 'csrf'))
  expect(await screen.findByText('Angelo is online')).toBeInTheDocument()
  expect(screen.getByText('It answers with qwen3-8b on your model server.')).toBeInTheDocument()
})

it('follows the AI server setup until Angelo is online', async () => {
  vi.useFakeTimers({shouldAdvanceTime: true})
  let state: unknown = {configured: true, status: 'preparing', model: 'qwen3-8b', enabled: true, server}
  serve({'GET /administration/assistant': () => state})
  render_()
  expect(await screen.findByText('Your AI server is being prepared')).toBeInTheDocument()
  const progress = screen.getByRole('list', {name: 'Setup progress'})
  expect(within(progress).getAllByRole('listitem').map(item => item.textContent)).toEqual(['Provision dedicated machineDone', 'Install and verify the AI server40%Downloading the model: 2000 of 5030 MB'])
  expect(within(progress).getByRole('progressbar', {name: 'Install and verify the AI server'})).toHaveAttribute('aria-valuenow', '40')
  expect(within(screen.getByRole('list', {name: 'Protections'})).getByText('TLS with a pinned certificate')).toBeInTheDocument()
  state = {configured: true, status: 'connected', model: 'qwen3-8b', enabled: true, server: {...server, status: 'connected', steps: []}}
  await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
  expect(await screen.findByText('Angelo is online')).toBeInTheDocument()
  expect(screen.getByLabelText('Let users chat with Angelo')).toBeChecked()
})

it('lets administrators choose who can chat with Angelo', async () => {
  serve({
    'GET /administration/assistant': () => ({configured: true, status: 'connected', model: 'qwen3-8b', enabled: true, baseUrl: 'http://ai.lab:8080/v1'}),
    'PUT /administration/assistant/access': () => ({everyone: false, userIds: ['alice']}),
  })
  render_()
  const card = await screen.findByRole('region', {name: 'Who can chat with Angelo'})
  const access = await within(card).findByRole('combobox', {name: 'Access'})
  const save = within(card).getByRole('button', {name: 'Save'})
  expect(access).toHaveValue('everyone')
  expect(save).toBeDisabled()
  fireEvent.change(access, {target: {value: 'chosen'}})
  // Administrators always can, so only the other users are offered.
  expect(within(card).queryByRole('checkbox', {name: 'root'})).not.toBeInTheDocument()
  expect(within(card).getByText('With nobody chosen, only administrators can chat with Angelo.')).toBeInTheDocument()
  fireEvent.click(within(card).getByRole('checkbox', {name: 'alice'}))
  fireEvent.click(save)
  await waitFor(() => expect(request).toHaveBeenCalledWith('/administration/assistant/access', {method: 'PUT', body: JSON.stringify({everyone: false, userIds: ['alice']})}, 'csrf'))
  await waitFor(() => expect(save).toBeDisabled())
  expect(within(card).getByRole('checkbox', {name: 'bob'})).not.toBeChecked()
})

// The API behind the guided creation: catalog, Proxmox servers, network suggestions.
function mockServerCreation() {
  const sizes = [{id: 'small', name: 'Small', capacity: {cores: 4, memoryMiB: 8192, diskGiB: 40}}, {id: 'medium', name: 'Medium', capacity: {cores: 8, memoryMiB: 16384, diskGiB: 48}}, {id: 'large', name: 'Large', capacity: {cores: 16, memoryMiB: 32768, diskGiB: 64}}]
  const model = (id: string, name: string, fit: string, recommended = false, reasons?: string[]) => ({model: {id, name, description: '', sizeBytes: 5e9, quality: 1, minimum: {}, recommended: {}}, fit, recommended, reasons})
  vi.mocked(request).mockImplementation(async (path: string, options?: RequestInit) => {
    if (path === '/administration/assistant' && !options?.method) return disconnected as never
    if (path.startsWith('/administration/assistant/catalog')) return {sizes, assessments: [model('qwen3-4b', 'Qwen3 4B', 'recommended'), model('qwen3-8b', 'Qwen3 8B', 'recommended', true), model('qwen3-30b-a3b', 'Qwen3 30B-A3B', 'unavailable', false, ['Needs 24 GiB of memory; the machine has 16 GiB.'])]} as never
    if (path === '/connections/conn/nodes') return {items: [{name: 'pve-1', online: true, cores: 12, memoryMiB: 65536, freeMemoryMiB: 20480}]} as never
    if (path.startsWith('/connections/conn/provisioning-suggestions')) return {vmid: 301, address: '192.0.2.30', prefixLength: 24, gateway: '192.0.2.1', dnsServer: '1.1.1.1'} as never
    if (path === '/administration/assistant/server') return {configured: true, status: 'preparing', model: 'qwen3-8b', enabled: true, server} as never
    throw new Error(`unexpected ${path}`)
  })
}

it('creates an AI server with a model suggested for its CPU, memory and disk', async () => {
  mockServerCreation()
  render_()
  fireEvent.click(await screen.findByRole('button', {name: 'Create AI server'}))
  expect(await screen.findByText('12 cores · 20 GiB free of 64 GiB')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
  // The large size needs more than the server's free memory.
  expect(screen.getByRole('radio', {name: /Large/})).toBeDisabled()
  expect(screen.getByRole('radio', {name: /Medium/})).toBeChecked()
  fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
  expect(await screen.findByRole('radio', {name: /Qwen3 8B.*Suggested/})).toBeChecked()
  expect(screen.getByRole('radio', {name: /Qwen3 30B-A3B/})).toBeDisabled()
  expect(screen.getByText('Does not fit: Needs 24 GiB of memory; the machine has 16 GiB.')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
  await waitFor(() => expect(screen.getByLabelText('IP address')).toHaveValue('192.0.2.30'))
  fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
  fireEvent.click(screen.getByRole('button', {name: 'Create server'}))
  await waitFor(() => expect(request).toHaveBeenCalledWith('/administration/assistant/server', expect.objectContaining({method: 'POST'}), 'csrf'))
  const call = vi.mocked(request).mock.calls.find(([path]) => path === '/administration/assistant/server')!
  expect(JSON.parse(call[1]!.body as string)).toEqual({workspaceId: 'ws', connectionId: 'conn', templateId: 'template', node: 'pve-1', name: 'angelo-ai', vmid: 301, address: '192.0.2.30', prefixLength: 24, gateway: '192.0.2.1', dnsServer: '1.1.1.1', cores: 8, memoryMiB: 16384, diskGiB: 48, model: 'qwen3-8b'})
  expect(await screen.findByText('Your AI server is being prepared')).toBeInTheDocument()
})

it('lets a custom size be cleared and typed again, and rates the models for it', async () => {
  mockServerCreation()
  render_()
  fireEvent.click(await screen.findByRole('button', {name: 'Create AI server'}))
  await screen.findByText('12 cores · 20 GiB free of 64 GiB')
  fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
  fireEvent.click(screen.getByRole('radio', {name: /Custom/}))
  const cores = screen.getByLabelText('CPU (cores)')
  fireEvent.change(cores, {target: {value: ''}})
  expect(cores).toHaveValue(null)
  fireEvent.change(cores, {target: {value: '12'}})
  expect(cores).toHaveValue(12)
  await waitFor(() => expect(request).toHaveBeenCalledWith(expect.stringContaining('/administration/assistant/catalog?cores=12&memoryMiB=16384&diskGiB=48'), {}, undefined, expect.any(AbortSignal)))
})

it('offers no model for a custom machine larger than the free memory of the Proxmox server', async () => {
  mockServerCreation()
  render_()
  fireEvent.click(await screen.findByRole('button', {name: 'Create AI server'}))
  await screen.findByText('12 cores · 20 GiB free of 64 GiB')
  fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
  fireEvent.click(screen.getByRole('radio', {name: /Custom/}))
  fireEvent.change(screen.getByLabelText('Memory (MiB)'), {target: {value: '49152'}})
  expect(await screen.findByText('Too large for pve-1: it has 12 cores and 20 GiB of free memory.')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', {name: 'Continue'}))
  await waitFor(() => expect(screen.getAllByRole('radio', {name: /Qwen/}).every(radio => (radio as HTMLInputElement).disabled)).toBe(true))
  expect(screen.getAllByText('Does not fit: The machine is too large for pve-1.').length).toBeGreaterThan(0)
})

it('sets up a failed AI server again with the same settings', async () => {
  const failed = {configured: true, status: 'failed', model: 'qwen3-8b', enabled: true, server: {...server, status: 'failed', error: 'the model server did not start'}}
  let state: unknown = failed
  serve({
    'GET /administration/assistant': () => state,
    'POST /infrastructure-services/svc_1/retry': () => {state = {...failed, status: 'preparing', server}; return {}},
  })
  render_()
  fireEvent.click(await screen.findByRole('button', {name: 'Retry'}))
  await waitFor(() => expect(request).toHaveBeenCalledWith('/infrastructure-services/svc_1/retry', {method: 'POST', body: '{}'}, 'csrf'))
  expect(await screen.findByText('Your AI server is being prepared')).toBeInTheDocument()
  expect(screen.queryByRole('button', {name: 'Retry'})).not.toBeInTheDocument()
})

it('deletes the AI server and disconnects Angelo', async () => {
  serve({
    'GET /administration/assistant': () => ({configured: true, status: 'failed', model: 'qwen3-8b', enabled: true, server: {...server, status: 'failed', error: 'model download failed its SHA-256 check'}}),
    'DELETE /infrastructure-services/svc_1': () => undefined,
    'DELETE /administration/assistant': () => undefined,
  })
  render_()
  expect(await screen.findByText(/model download failed its SHA-256 check/)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', {name: 'Delete AI server'}))
  fireEvent.click(await screen.findByRole('button', {name: 'Delete'}))
  await waitFor(() => expect(request).toHaveBeenCalledWith('/infrastructure-services/svc_1', {method: 'DELETE'}, 'csrf'))
  await waitFor(() => expect(request).toHaveBeenCalledWith('/administration/assistant', {method: 'DELETE'}, 'csrf'))
  expect(await screen.findByText('Angelo is not connected')).toBeInTheDocument()
})
