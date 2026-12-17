import {fireEvent, render, screen, waitFor} from '@testing-library/react'
import {afterEach, describe, expect, it, vi} from 'vitest'
import {request} from '../api'
import type {ManagedResource, Session} from '../types'
import {ServiceResources} from './ServiceResources'

vi.mock('../api', () => ({request: vi.fn()}))
afterEach(() => vi.resetAllMocks())

const admin = {authenticated: true, csrfToken: 'csrf', user: {role: 'admin'}} as Session
const vm = {id: 'vm_1', name: 'desktop', kind: 'vm', status: 'ready', connectionId: 'conn', spec: {node: 'pve', cores: 2, memoryMiB: 2048}} as unknown as ManagedResource

describe('editing the resources of a VM', () => {
  it('sends the new CPU cores and memory, starting from the current ones', async () => {
    vi.mocked(request).mockResolvedValue({} as never)
    render(<ServiceResources resource={vm} session={admin} />)
    fireEvent.click(screen.getByRole('button', {name: 'Edit'}))
    expect(screen.getByRole('spinbutton', {name: 'CPU (cores)'})).toHaveValue(2)
    expect(screen.getByRole('spinbutton', {name: 'Memory (MiB)'})).toHaveValue(2048)
    fireEvent.change(screen.getByRole('spinbutton', {name: 'CPU (cores)'}), {target: {value: '4'}})
    fireEvent.change(screen.getByRole('spinbutton', {name: 'Memory (MiB)'}), {target: {value: '8192'}})
    fireEvent.click(screen.getByRole('button', {name: 'Save and restart'}))
    await waitFor(() => expect(request).toHaveBeenCalledWith('/infrastructure-services/vm_1/resources', {method: 'POST', body: JSON.stringify({cores: 4, memoryMiB: 8192})}, 'csrf'))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByRole('button', {name: 'Edit'})).toBeDisabled()
  })

  it('is only for administrators, for services that are ready', () => {
    const {rerender} = render(<ServiceResources resource={vm} session={{authenticated: true, user: {role: 'user'}} as Session} />)
    expect(screen.queryByRole('button', {name: 'Edit'})).not.toBeInTheDocument()
    rerender(<ServiceResources resource={{...vm, kind: 'kubernetes-cluster'}} session={admin} />)
    expect(screen.queryByRole('button', {name: 'Edit'})).not.toBeInTheDocument()
    rerender(<ServiceResources resource={{...vm, status: 'provisioning'}} session={admin} />)
    expect(screen.getByRole('button', {name: 'Edit'})).toBeDisabled()
  })
})
