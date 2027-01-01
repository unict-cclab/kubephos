import type {ComparisonView} from './comparisons'

export class ApiError extends Error {
  status: number
  body: Record<string, unknown>

  constructor(status: number, body: Record<string, unknown>) {
    super(apiErrorMessage(body))
    this.status = status
    this.body = body
  }
}

function isAbort(cause: unknown): boolean {
  return Boolean(cause && typeof cause === 'object' && 'name' in cause && cause.name === 'AbortError')
}

export function apiErrorMessage(body: Record<string, unknown>, fallback = 'The request could not be completed.'): string {
  if (typeof body.message === 'string' && body.message.trim()) return body.message
  const validation = body.validation as {issues?: Array<{path?: string; message?: string}>} | undefined
  const issues = validation?.issues ?? body.issues as Array<{path?: string; message?: string}> | undefined
  const details = Array.isArray(issues) ? issues.flatMap(issue => typeof issue?.message === 'string' && issue.message.trim() ? [issue.message.trim()] : []) : []
  return details.length ? details.join(' ') : fallback
}

// The last answer of each path, so the server can reply "not modified" instead of
// sending it again. Kept in memory for one session only.
export type Snapshots = Map<string, {tag: string; value: unknown}>

// Shared transport also handles archive uploads and binary downloads.
export async function requestResponse(path: string, options: RequestInit = {}, csrfToken?: string, signal?: AbortSignal): Promise<Response> {
  const method = options.method ?? 'GET'
  const headers = new Headers(options.headers)
  if (!headers.has('Content-Type') && !(options.body instanceof FormData)) headers.set('Content-Type', 'application/json')
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method) && csrfToken) headers.set('X-CSRF-Token', csrfToken)
  let response: Response
  try {
    response = await fetch(`/api/v1${path}`, {...options, headers, signal: signal ?? options.signal})
  } catch (cause) {
    if (isAbort(cause)) throw cause
    throw new ApiError(0, {code: 'connection_failed', message: 'Cannot reach KubePhos. Check your connection and try again.'})
  }
  if (response.ok || response.status === 304 && headers.has('If-None-Match')) return response
  let body: unknown
  try {body = await response.json()} catch (cause) {
    if (isAbort(cause)) throw cause
  }
  const details = body && typeof body === 'object' && !Array.isArray(body) ? body as Record<string, unknown> : {}
  const fallback = response.status === 401 ? 'Your session has expired. Sign in again.' : response.status === 403 ? 'You do not have permission to perform this action.' : response.status >= 500 ? 'KubePhos is temporarily unavailable. Try again shortly.' : 'The request could not be completed.'
  throw new ApiError(response.status, {...details, message: apiErrorMessage(details, fallback)})
}

export async function request<T>(path: string, options: RequestInit = {}, csrfToken?: string, signal?: AbortSignal, snapshots?: Snapshots): Promise<T> {
  const known = snapshots?.get(path)
  const headers = new Headers(options.headers)
  if (known) headers.set('If-None-Match', known.tag)
  const response = await requestResponse(path, {...options, headers}, csrfToken, signal)
  if (known && response.status === 304) return known.value as T
  if (response.status === 204) return undefined as T
  try {
    if (response.status === 202) {
      const body = await response.text()
      return body.trim() ? JSON.parse(body) as T : undefined as T
    }
    const value = await response.json() as T
    const tag = snapshots && response.headers.get('ETag')
    if (tag) snapshots.set(path, {tag, value})
    return value
  } catch (cause) {
    if (isAbort(cause)) throw cause
    throw new ApiError(response.status, {code: 'invalid_response', message: 'KubePhos returned an incomplete response. Refresh the page and try again.'})
  }
}

// Re-reads a comparison's sources and replaces its frozen snapshot. Rejects with
// ApiError 409 (source_unavailable) when a source experiment is gone or unshared.
export function refreshComparison(id: string, csrfToken?: string): Promise<ComparisonView> {
  return request<ComparisonView>(`/comparisons/${encodeURIComponent(id)}/refresh`, {method: 'POST'}, csrfToken)
}
