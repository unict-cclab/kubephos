import {fireEvent, render, screen, waitFor} from '@testing-library/react'
import {afterEach, describe, expect, it, vi} from 'vitest'
import {request} from '../api'
import type {ManagedResource, Session} from '../types'
import {ServiceMove} from './ServiceMove'

vi.mock('../api', () => ({request: vi.fn()}))
afterEach(() => vi.resetAllMocks())

const admin = {authenticated: true, csrfToken: 'csrf', user: {role: 'admin'}} as Session
const harbor = {id: 'svc_1', name: 'registry', kind: 'harbor', status: 'ready', connectionId: 'conn', spec: {node: 'pve'}} as unknown as ManagedResource

describe('moving a Harbor or NFS server', () => {
  it('moves the VM to the chosen Proxmox server', async () => {
    vi.mocked(request).mockImplementation(async (path: string) => path.endsWith('/nodes') ? {items: [{name: 'pve', online: true}, {name: 'pve-2', online: true}]} as never : {} as never)
    render(<ServiceMove resource={harbor} session={admin} />)
    fireEvent.click(screen.getByRole('button', {name: 'Move'}))
    expect(screen.getByRole('dialog', {name: 'Move the Harbor server'})).toHaveTextContent('It now runs on pve.')
    await waitFor(() => expect(screen.getByRole('combobox')).toHaveValue('pve'))
    fireEvent.change(screen.getByRole('combobox'), {target: {value: 'pve-2'}})
    fireEvent.click(screen.getAllByRole('button', {name: 'Move'}).at(-1)!)
    await waitFor(() => expect(request).toHaveBeenCalledWith('/infrastructure-services/svc_1/move', {method: 'POST', body: JSON.stringify({node: 'pve-2'})}, 'csrf'))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByRole('button', {name: 'Move'})).toBeDisabled()
  })

  it('is only for administrators, for Harbor and NFS servers that are ready', () => {
    const {rerender} = render(<ServiceMove resource={harbor} session={{authenticated: true, user: {role: 'user'}} as Session} />)
    expect(screen.queryByRole('button', {name: 'Move'})).not.toBeInTheDocument()
    rerender(<ServiceMove resource={{...harbor, kind: 'vm'}} session={admin} />)
    expect(screen.queryByRole('button', {name: 'Move'})).not.toBeInTheDocument()
    rerender(<ServiceMove resource={{...harbor, kind: 'nfs', status: 'provisioning'}} session={admin} />)
    expect(screen.getByRole('button', {name: 'Move'})).toBeDisabled()
    rerender(<ServiceMove resource={{...harbor, kind: 'nfs', status: 'maintenance-failed'}} session={admin} />)
    expect(screen.getByRole('button', {name: 'Move'})).toBeEnabled()
  })
})
