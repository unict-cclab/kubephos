import {act, renderHook} from '@testing-library/react'
import {afterEach, beforeEach, describe, expect, it, vi} from 'vitest'
import {ApiError, request} from '../api'
import {usePlatformData} from './usePlatformData'
import type {Session} from '../types'

vi.mock('../api', async importOriginal => ({...await importOriginal<typeof import('../api')>(), request: vi.fn()}))
const session: Session = {authenticated: true, user: {id: 'admin', username: 'admin', role: 'admin'}}
const respond = async (path: string) => path === '/system' ? {status: 'healthy'} : path === '/plugin-runtime' ? null : {items: [], assignments: []}
const flush = async () => {await act(async () => {await Promise.resolve()})}

beforeEach(() => {vi.useFakeTimers(); vi.mocked(request).mockReset(); vi.mocked(request).mockImplementation(respond)})
afterEach(() => vi.useRealTimers())

describe('platform refresh', () => {
  it('polls live data while refreshing catalog and users only once a minute', async () => {
    const setSession = vi.fn(), notify = vi.fn()
    renderHook(() => usePlatformData(session, setSession, notify))
    await flush()
    expect(vi.mocked(request).mock.calls.filter(([path]) => path === '/users')).toHaveLength(1)
    await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
    expect(vi.mocked(request).mock.calls.filter(([path]) => path === '/users')).toHaveLength(1)
    expect(vi.mocked(request).mock.calls.filter(([path]) => path === '/operations')).toHaveLength(2)
    expect(vi.mocked(request).mock.calls.filter(([path]) => path === '/connections')).toHaveLength(2)
    await act(async () => {await vi.advanceTimersByTimeAsync(55000)})
    expect(vi.mocked(request).mock.calls.filter(([path]) => path === '/users')).toHaveLength(2)
  })

  it('does not start another refresh while an endpoint is slow', async () => {
    let resolve!: (value: unknown) => void
    vi.mocked(request).mockImplementation(path => path === '/system' ? new Promise(done => {resolve = done}) : respond(path))
    const setSession = vi.fn(), notify = vi.fn()
    renderHook(() => usePlatformData(session, setSession, notify))
    await flush()
    await act(async () => {await vi.advanceTimersByTimeAsync(15000)})
    expect(vi.mocked(request).mock.calls.filter(([path]) => path === '/system')).toHaveLength(1)
    await act(async () => {resolve({status: 'healthy'})})
    expect(vi.mocked(request).mock.calls.filter(([path]) => path === '/system')).toHaveLength(1)
  })

  it('keeps successful endpoint data when another endpoint fails', async () => {
    vi.mocked(request).mockImplementation(async path => {
      if (path === '/users') throw new Error('Users unavailable')
      if (path === '/operations') return {items: [{id: 'op_new'}]}
      return respond(path)
    })
    const setSession = vi.fn(), notify = vi.fn()
    const {result} = renderHook(() => usePlatformData(session, setSession, notify))
    await flush()
    expect(result.current.data.operations).toEqual([{id: 'op_new'}])
    expect(result.current.connected).toBe(false)
  })

  it('clears the session on an unauthorized endpoint and aborts requests on unmount', async () => {
    const setSession = vi.fn(), notify = vi.fn()
    vi.mocked(request).mockImplementation(async path => {if (path === '/operations') throw new ApiError(401, {}); if(path === '/users') return new Promise(() => {}); return respond(path)})
    const {unmount} = renderHook(() => usePlatformData(session, setSession, notify))
    await flush()
    expect(setSession).toHaveBeenCalledWith({authenticated: false, setupRequired: false})
    const signal = vi.mocked(request).mock.calls.find(([path]) => path === '/users')![3]!
    unmount()
    expect(signal.aborted).toBe(true)
  })
})

it('keeps the previous list when a refresh returns incomplete data', async () => {
  let malformed = false
  vi.mocked(request).mockImplementation(async path => path === '/operations' ? malformed ? {} : {items: [{id: 'op_saved'}]} : respond(path))
  const setSession = vi.fn(), notify = vi.fn()
  const {result} = renderHook(() => usePlatformData(session, setSession, notify))
  await flush()
  expect(result.current.data.operations).toEqual([{id: 'op_saved'}])
  malformed = true
  await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
  expect(result.current.data.operations).toEqual([{id: 'op_saved'}])
  expect(result.current.connected).toBe(false)
})

it('loads Overview without fetching experiment history, operations or users', async () => {
  const setSession=vi.fn(), notify=vi.fn()
  const {result}=renderHook(()=>usePlatformData(session,setSession,notify,'overview'))
  await flush()
  expect(result.current.ready).toBe(true)
  expect(vi.mocked(request).mock.calls.some(([path])=>path==='/overview')).toBe(true)
  expect(vi.mocked(request).mock.calls.some(([path])=>path.startsWith('/experiments') || path==='/users' || path==='/operations')).toBe(false)
  await act(async()=>{await vi.advanceTimersByTimeAsync(15000)})
  expect(vi.mocked(request).mock.calls.filter(([path])=>path==='/overview')).toHaveLength(4)
  expect(vi.mocked(request).mock.calls.filter(([path])=>path==='/catalog/applications')).toHaveLength(1)
})

it('does not let a slow endpoint in the previous section block navigation or polling',async()=>{
  let done!:(value:unknown)=>void
  vi.mocked(request).mockImplementation(path=>path==='/users'?new Promise(resolve=>{done=resolve}):respond(path))
  const setSession=vi.fn(),notify=vi.fn()
  const {result,rerender}=renderHook(({view}:{view:'users'|'overview'})=>usePlatformData(session,setSession,notify,view),{initialProps:{view:'users'}})
  await flush()
  expect(result.current.ready).toBe(false)
  rerender({view:'overview'})
  await flush()
  expect(result.current.ready).toBe(true)
  await act(async()=>{await vi.advanceTimersByTimeAsync(5000)})
  expect(vi.mocked(request).mock.calls.filter(([path])=>path==='/users')).toHaveLength(1)
  expect(vi.mocked(request).mock.calls.filter(([path])=>path==='/overview')).toHaveLength(2)
  await act(async()=>done({items:[],assignments:[]}))
})

it('retains cached lists while refreshing the section after navigation',async()=>{
  const setSession=vi.fn(),notify=vi.fn()
  const {result,rerender}=renderHook(({view}:{view:'users'|'overview'})=>usePlatformData(session,setSession,notify,view),{initialProps:{view:'users'}})
  await flush()
  rerender({view:'overview'});await flush()
  let done!:(value:unknown)=>void
  vi.mocked(request).mockImplementation(path=>path==='/users'?new Promise(resolve=>{done=resolve}):respond(path))
  rerender({view:'users'})
  expect(result.current.ready).toBe(true)
  await flush()
  expect(result.current.ready).toBe(true)
  await act(async()=>done({items:[{id:'new-user'}],assignments:[]}))
  expect(result.current.data.users).toEqual([{id:'new-user'}])
})

it('refreshes after an in-flight read when a mutation requests fresh data',async()=>{
  let done!:(value:unknown)=>void
  let reads=0
  vi.mocked(request).mockImplementation(path=>path==='/users'?++reads===1?new Promise(resolve=>{done=resolve}):Promise.resolve({items:[{id:'saved'}]}):respond(path))
  const setSession=vi.fn(),notify=vi.fn()
  const {result}=renderHook(()=>usePlatformData(session,setSession,notify,'users'))
  await flush()
  let refreshed!:Promise<void>
  act(()=>{refreshed=result.current.load()})
  await act(async()=>{done({items:[{id:'old'}]});await refreshed})
  expect(reads).toBe(2)
  expect(result.current.data.users).toEqual([{id:'saved'}])
})

it('aborts timed-out reads and allows subsequent retries',async()=>{
  const visibility=vi.spyOn(document,'visibilityState','get').mockReturnValue('hidden')
  vi.mocked(request).mockImplementation((path,_options,_csrf,signal)=>path==='/users'?new Promise((_resolve,reject)=>signal?.addEventListener('abort',()=>reject(new DOMException('Aborted','AbortError')))):respond(path))
  const setSession=vi.fn(),notify=vi.fn()
  const {result}=renderHook(()=>usePlatformData(session,setSession,notify,'users'))
  await flush()
  await act(async()=>{await vi.advanceTimersByTimeAsync(30000)})
  expect(result.current.ready).toBe(true)
  expect(result.current.connected).toBe(false)
  vi.mocked(request).mockImplementation(respond)
  await act(async()=>{await result.current.load()})
  expect(result.current.connected).toBe(true)
  visibility.mockRestore()
})

it('preserves result inputs on identical polls but applies nested changes without timestamps', async () => {
  let status = 'running'
  vi.mocked(request).mockImplementation(async path => path === '/operations' ? {items: [{id: 'operation', result: {status}}]} : respond(path))
  const setSession = vi.fn(), notify = vi.fn()
  const {result} = renderHook(() => usePlatformData(session, setSession, notify, 'results'))
  await flush()
  const original = result.current.data
  await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
  expect(result.current.data).toBe(original)
  expect(result.current.data.operations).toBe(original.operations)
  status = 'succeeded'
  await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
  expect(result.current.data.operations).not.toBe(original.operations)
  expect(result.current.data.operations).toEqual([{id: 'operation', result: {status: 'succeeded'}}])
  expect(result.current.data.experiments).toBe(original.experiments)
})

it('does not reuse snapshots across accounts', async () => {
  const setSession = vi.fn(), notify = vi.fn()
  const {result, rerender} = renderHook(({account}) => usePlatformData(account, setSession, notify, 'users'), {initialProps: {account: session}})
  await flush()
  const original = result.current.data.users
  rerender({account: {...session, user: {...session.user!, id: 'other'}}})
  await flush()
  expect(result.current.data.users).not.toBe(original)
  expect(result.current.ready).toBe(true)
})

it('keeps the same data while nothing changes and only replaces the list that did', async () => {
  const users = {items: [{id: 'usr_1'}], assignments: []}, experiments = {items: [{id: 'exp_1'}], nextOffset: null}
  let operations = {items: [{id: 'op_1'}]}
  const system = {status: 'healthy'}
  vi.mocked(request).mockImplementation(async path => path === '/users' ? users : path.startsWith('/experiments?') ? experiments : path === '/operations' ? operations : path === '/system' ? system : {items: []})
  const setSession = vi.fn(), notify = vi.fn()
  const {result} = renderHook(() => usePlatformData(session, setSession, notify))
  await flush()
  const before = result.current.data
  await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
  expect(result.current.data).toBe(before)
  operations = {items: [{id: 'op_1'}, {id: 'op_2'}]}
  await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
  expect(result.current.data.operations).toHaveLength(2)
  expect(result.current.data.system).toBe(before.system)
  operations = {items: []}
  await act(async () => {await vi.advanceTimersByTimeAsync(5000)})
  expect(result.current.data.operations).toEqual([])
})

it('never offers one person the answers kept for another', async () => {
  const setSession = vi.fn(), notify = vi.fn()
  const {rerender} = renderHook(({current}) => usePlatformData(current, setSession, notify), {initialProps: {current: session}})
  await flush()
  const first = vi.mocked(request).mock.calls.at(-1)![4]
  expect(first).toBeInstanceOf(Map)
  vi.mocked(request).mockClear()
  rerender({current: {authenticated: true, user: {id: 'guest', username: 'guest', role: 'user'}}})
  await flush()
  expect(vi.mocked(request).mock.calls.length).toBeGreaterThan(0)
  expect(vi.mocked(request).mock.calls.every(call => call[4] !== first)).toBe(true)
})
