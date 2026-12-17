import {afterEach, expect, it, vi} from 'vitest'
import {retryMachineTemplate} from './machineTemplateRetry'
import type {ManagedResource} from './types'

const template = {id: 'tmpl_1', name: 'desktop', kind: 'machine-template', status: 'failed', workspaceId: 'ws', connectionId: 'conn', spec: {connectionRef: 'conn', name: 'desktop', imageType: 'iso', vmid: 126}} as unknown as ManagedResource
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), {status, headers: {'Content-Type': 'application/json'}})

afterEach(() => vi.unstubAllGlobals())

it('removes the failed attempt, then creates the template again with its settings', async () => {
  const states = ['deleting', 'deleted']
  const fetch = vi.fn().mockImplementation((_path: string, options?: RequestInit) => {
    if (options?.method === 'DELETE') return Promise.resolve(json({...template, status: 'deleting'}, 202))
    if (options?.method === 'POST') return Promise.resolve(json({...template, id: 'tmpl_2', status: 'pending'}, 202))
    return Promise.resolve(json({...template, status: states.shift()}))
  })
  vi.stubGlobal('fetch', fetch)
  await retryMachineTemplate(template, 'csrf', 0)
  const create = fetch.mock.calls.find(([, options]) => options?.method === 'POST')!
  expect(create[0]).toContain('/machine-templates')
  expect(JSON.parse(String(create[1].body))).toEqual({workspaceId: 'ws', connectionId: 'conn', name: 'desktop', configuration: {imageType: 'iso', vmid: 126}})
})

it('stops without creating when the failed attempt cannot be removed', async () => {
  const fetch = vi.fn().mockImplementation((_path: string, options?: RequestInit) => Promise.resolve(options?.method === 'DELETE' ? json(template, 202) : json({...template, status: 'deletion-failed'})))
  vi.stubGlobal('fetch', fetch)
  await expect(retryMachineTemplate(template, 'csrf', 0)).rejects.toThrow('could not be removed')
  expect(fetch.mock.calls.some(([, options]) => options?.method === 'POST')).toBe(false)
})
