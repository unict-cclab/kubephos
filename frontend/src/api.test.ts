import {afterEach, describe, expect, it, vi} from 'vitest'
import {ApiError, apiErrorMessage, refreshComparison, request, type Snapshots} from './api'

describe('apiErrorMessage', () => {
  it('shows validation details when the API has no top-level message', () => {
    const body = {code: 'preflight_failed', validation: {issues: [{message: 'Kubernetes API is unreachable.'}, {message: 'Ownership validation failed.'}]}}
    expect(apiErrorMessage(body)).toBe('Kubernetes API is unreachable. Ownership validation failed.')
    expect(new ApiError(422, body).message).toBe('Kubernetes API is unreachable. Ownership validation failed.')
  })

  it('prefers the top-level API message', () => {
    expect(apiErrorMessage({message: 'Cluster is in use.'})).toBe('Cluster is in use.')
  })
})

describe('request', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('keeps aborts distinguishable from connection failures', async () => {
    const abort = new DOMException('Aborted', 'AbortError')
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(abort))
    await expect(request('/test')).rejects.toBe(abort)
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    await expect(request('/test')).rejects.toMatchObject({status: 0, message: 'Cannot reach KubePhos. Check your connection and try again.'})
  })

  it('does not treat malformed success responses as empty saved data', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('<html>proxy</html>', {status: 200})))
    await expect(request('/test')).rejects.toMatchObject({status: 200, body: {code: 'invalid_response'}})
  })

  it.each([401, 403, 502])('handles non-JSON errors with status %i', async status => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('<html>proxy</html>', {status})))
    await expect(request('/test')).rejects.toBeInstanceOf(ApiError)
  })

  it('handles null error payloads without a client-side exception', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('null', {status: 503})))
    await expect(request('/test')).rejects.toMatchObject({status: 503, message: 'KubePhos is temporarily unavailable. Try again shortly.'})
  })

  it('preserves supplied cancellation signals and explicit CSRF headers', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(null, {status: 204}))
    vi.stubGlobal('fetch', fetch)
    const signal = new AbortController().signal
    await expect(request('/test', {method: 'POST', signal}, 'csrf-token')).resolves.toBeUndefined()
    expect(fetch.mock.calls[0][1].signal).toBe(signal)
    expect(fetch.mock.calls[0][1].headers.get('X-CSRF-Token')).toBe('csrf-token')
  })

  it('ignores malformed optional validation details', () => {
    expect(apiErrorMessage({validation: {issues: 'invalid'}})).toBe('The request could not be completed.')
    expect(apiErrorMessage({issues: [null, {message: 4}, {message: 'Required field.'}]})).toBe('Required field.')
  })
})


it('accepts an empty 202 from Start while preserving JSON accepted responses and detecting malformed payloads', async () => {
  const fetch = vi.fn()
    .mockResolvedValueOnce(new Response(null, {status: 202}))
    .mockResolvedValueOnce(new Response('{"id":"created-experiment"}', {status: 202}))
    .mockResolvedValueOnce(new Response('<html>proxy</html>', {status: 202}))
    .mockResolvedValueOnce(new Response(null, {status: 200}))
  vi.stubGlobal('fetch', fetch)
  try {
    await expect(request('/experiments/prepared/start-traffic', {method: 'POST', body: JSON.stringify({runId: 'run-ready'})}, 'csrf')).resolves.toBeUndefined()
    await expect(request('/experiments/start', {method: 'POST'})).resolves.toEqual({id: 'created-experiment'})
    await expect(request('/experiments/prepared/start-traffic', {method: 'POST'})).rejects.toMatchObject({status: 202, body: {code: 'invalid_response'}})
    await expect(request('/experiments')).rejects.toMatchObject({status: 200, body: {code: 'invalid_response'}})
  } finally {vi.unstubAllGlobals()}
})

describe('refreshComparison', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('posts to the refresh endpoint with the CSRF token and returns the new view', async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify({snapshot: {capturedAt: '2026-11-02T10:00:00Z'}, stale: false}), {status: 200}))
    vi.stubGlobal('fetch', fetch)
    await expect(refreshComparison('cmp/1', 'csrf')).resolves.toMatchObject({snapshot: {capturedAt: '2026-11-02T10:00:00Z'}, stale: false})
    const [url, options] = fetch.mock.calls[0]
    expect(url).toBe('/api/v1/comparisons/cmp%2F1/refresh')
    expect(options.method).toBe('POST')
    expect(new Headers(options.headers).get('X-CSRF-Token')).toBe('csrf')
  })

  it('rejects with a 409 when a source experiment is gone', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({code: 'source_unavailable', message: 'A source experiment is unavailable.'}), {status: 409})))
    await expect(refreshComparison('cmp', 'csrf')).rejects.toMatchObject({status: 409, body: {code: 'source_unavailable'}, message: 'A source experiment is unavailable.'})
  })
})

it('reuses the previous answer when the server says it has not changed', async () => {
  const fetch = vi.fn().mockResolvedValueOnce(Response.json({items: [1]}, {headers: {ETag: '"a"'}})).mockResolvedValueOnce(new Response(null, {status: 304})).mockResolvedValueOnce(Response.json({items: [2]}, {headers: {ETag: '"b"'}}))
  vi.stubGlobal('fetch', fetch)
  const snapshots: Snapshots = new Map()
  const read = () => request<{items: number[]}>('/operations', {}, undefined, undefined, snapshots)
  const first = await read()
  expect(await read()).toBe(first)
  expect(await read()).toEqual({items: [2]})
  expect(fetch.mock.calls.map(([, options]) => options.headers.get('If-None-Match'))).toEqual([null, '"a"', '"a"'])
  expect(snapshots.get('/operations')?.tag).toBe('"b"')
})

it('reports an unexpected 304 instead of returning nothing', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, {status: 304})))
  await expect(request('/operations')).rejects.toMatchObject({status: 304})
})
