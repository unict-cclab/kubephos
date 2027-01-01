import {useCallback, useEffect, useRef, useState, type Dispatch, type SetStateAction} from 'react'
import {ApiError, request, type Snapshots} from '../api'
import type {PlatformData, Session, View} from '../types'
import {loadExperimentHistory} from '../experimentHistory'

export const emptyData: PlatformData = {system: null, pluginRuntime: null, workspaces: [], pipelines: [], pipelineRuns: [], experiments: [], experimentConfigurations: [], operations: [], artifacts: [], plugins: [], pluginPackages: [], pluginImports: [], applications: [], strategies: [], credentials: [], connections: [], machineTemplates: [], infrastructureServices: [], kubernetesClusters: [], deployments: [], resources: [], audit: [], users: [], clusterAssignments: [], adminRequests: []}

const endpoints: Array<{key: keyof PlatformData; path: string; admin: boolean; live: boolean; list: boolean}> = [
  {key: 'deployments', path: '/application-deployments', admin: false, live: true, list: true},
  {key: 'overview', path: '/overview', admin: false, live: true, list: false},
  {key: 'system', path: '/system', admin: false, live: true, list: false},
  {key: 'workspaces', path: '/workspaces', admin: false, live: false, list: true},
  {key: 'pipelines', path: '/pipelines', admin: true, live: false, list: true},
  {key: 'pipelineRuns', path: '/pipeline-runs', admin: false, live: true, list: true},
  {key: 'experiments', path: '/experiments', admin: false, live: true, list: true},
  {key: 'experimentConfigurations', path: '/experiment-configurations', admin: false, live: false, list: true},
  {key: 'operations', path: '/operations', admin: false, live: true, list: true},
  {key: 'artifacts', path: '/artifacts?limit=500', admin: false, live: true, list: true},
  {key: 'plugins', path: '/plugins', admin: false, live: false, list: true},
  {key: 'applications', path: '/catalog/applications', admin: false, live: false, list: true},
  {key: 'strategies', path: '/catalog/strategies', admin: false, live: false, list: true},
  {key: 'credentials', path: '/credentials', admin: true, live: false, list: true},
  {key: 'connections', path: '/connections', admin: true, live: true, list: true},
  {key: 'machineTemplates', path: '/machine-templates', admin: true, live: true, list: true},
  {key: 'infrastructureServices', path: '/infrastructure-services', admin: true, live: true, list: true},
  {key: 'kubernetesClusters', path: '/kubernetes-clusters', admin: false, live: true, list: true},
  {key: 'users', path: '/users', admin: true, live: false, list: true},
  {key: 'adminRequests', path: '/admin-requests', admin: false, live: true, list: true},
]

// Fetch and poll only the data used by the current page; retain it on navigation.
const pageData: Record<View, Array<keyof PlatformData>> = {
  overview: ['overview', 'applications', 'connections', 'machineTemplates', 'infrastructureServices', 'kubernetesClusters'],
  infrastructure: ['connections', 'machineTemplates', 'infrastructureServices', 'credentials', 'plugins', 'workspaces', 'operations', 'artifacts', 'pipelineRuns'],
  kubernetes: ['pipelineRuns', 'kubernetesClusters', 'connections', 'machineTemplates', 'infrastructureServices', 'plugins', 'workspaces', 'operations', 'artifacts'],
  deployments: ['deployments', 'kubernetesClusters', 'applications', 'plugins', 'workspaces', 'operations', 'artifacts'],
  catalog: ['credentials', 'applications', 'strategies', 'plugins', 'workspaces', 'operations', 'artifacts'],
  experiments: ['experimentConfigurations', 'experiments', 'kubernetesClusters', 'applications', 'plugins', 'strategies', 'workspaces', 'operations', 'artifacts'],
  results: ['experiments', 'experimentConfigurations', 'workspaces', 'operations', 'artifacts'],
  comparisons: ['experiments', 'workspaces', 'operations', 'artifacts'],
  users: ['users', 'kubernetesClusters'],
  requests: ['adminRequests'],
  administration: [], notifications: [], 'alert-rules': [], simulator: [], assistant: ['connections', 'machineTemplates', 'users'],
}

type Endpoint = typeof endpoints[number]
type Outcome = {failure?: unknown}

export function usePlatformData(session: Session | null, setSession: Dispatch<SetStateAction<Session | null>>, notify: (message: string, error?: boolean) => void, view?: View) {
  const [data, setData] = useState<PlatformData>(emptyData)
  const [settled, setSettled] = useState(new Set<keyof PlatformData>())
  const [failed, setFailed] = useState(new Set<keyof PlatformData>())
  const [refreshing, setRefreshing] = useState(false)
  const controller = useRef<AbortController | null>(null)
  const flights = useRef(new Map<keyof PlatformData, Promise<Outcome>>())
  const snapshots = useRef<Snapshots>(new Map())
  const payloads = useRef(new Map<keyof PlatformData, string>())
  const lastSuccess = useRef(new Map<keyof PlatformData, number>())
  const refreshes = useRef(0)
  const viewRef = useRef(view)
  viewRef.current = view
  const isAdmin = session?.user?.role === 'admin'
  const required = endpoints.filter(endpoint => (!endpoint.admin || isAdmin) && (!view || endpoint.key === 'system' || endpoint.key === 'adminRequests' || pageData[view].includes(endpoint.key)))
  const ready = Boolean(session?.authenticated && required.every(endpoint => settled.has(endpoint.key)))
  const connected = ready && required.every(endpoint => !failed.has(endpoint.key))

  const load = useCallback(async (silent = true, live = false, polling = false): Promise<void> => {
    const active = controller.current
    if (!session?.authenticated || !active || active.signal.aborted) return
    const known = snapshots.current
    const needed = (endpoint: Endpoint) => !viewRef.current || endpoint.key === 'system' || endpoint.key === 'adminRequests' || pageData[viewRef.current].includes(endpoint.key)
    const selected = endpoints.filter(endpoint => (!endpoint.admin || session.user?.role === 'admin') && needed(endpoint) && (!live || endpoint.live || !lastSuccess.current.has(endpoint.key) || Date.now() - lastSuccess.current.get(endpoint.key)! >= 60000))
    const foreground = !live && !polling
    if (foreground) {refreshes.current++; setRefreshing(true)}

    const fetchEndpoint = (endpoint: Endpoint): Promise<Outcome> => {
      const existing = flights.current.get(endpoint.key)
      if (existing) return existing
      const pending = (async (): Promise<Outcome> => {
        const deadline = new AbortController()
        const abort = () => deadline.abort()
        active.signal.addEventListener('abort', abort, {once: true})
        const timeout = window.setTimeout(() => deadline.abort(), 30000)
        try {
          const value: Record<string, unknown> = endpoint.key === 'experiments' ? await loadExperimentHistory(deadline.signal, known) : await request<Record<string, unknown>>(endpoint.path, {}, undefined, deadline.signal, known)
          if (active.signal.aborted) return {}
          if (!value || typeof value !== 'object' || endpoint.list && !Array.isArray(value.items)) throw new ApiError(200, {code: 'invalid_response', message: 'KubePhos returned incomplete data. Refresh the page and try again.'})
          // Preserve references for unchanged snapshots: result preparation and plot
          // caches must not be invalidated by an identical background refresh.
          const payload = JSON.stringify(value)
          if (payloads.current.get(endpoint.key) !== payload) {
            payloads.current.set(endpoint.key, payload)
            const patch = {[endpoint.key]: endpoint.list ? value.items : value} as Partial<PlatformData>
            if (endpoint.key === 'users') patch.clusterAssignments = (value.assignments ?? []) as PlatformData['clusterAssignments']
            setData(current => ({...current, ...patch}))
          }
          lastSuccess.current.set(endpoint.key, Date.now())
          setFailed(current => {if (!current.has(endpoint.key)) return current; const next = new Set(current); next.delete(endpoint.key); return next})
          return {}
        } catch (cause) {
          if (active.signal.aborted) return {}
          const failure = deadline.signal.aborted ? new Error('Loading timed out. Try again.') : cause
          if (failure instanceof ApiError && failure.status === 401) setSession({authenticated: false, setupRequired: false})
          setFailed(current => current.has(endpoint.key) ? current : new Set(current).add(endpoint.key))
          return {failure}
        } finally {
          window.clearTimeout(timeout)
          active.signal.removeEventListener('abort', abort)
          if (!active.signal.aborted) setSettled(current => current.has(endpoint.key) ? current : new Set(current).add(endpoint.key))
        }
      })()
      flights.current.set(endpoint.key, pending)
      void pending.finally(() => {if (flights.current.get(endpoint.key) === pending) flights.current.delete(endpoint.key)})
      return pending
    }

    try {
      const outcomes = await Promise.all(selected.map(async endpoint => {
        const existing = flights.current.get(endpoint.key)
        if (existing && foreground) {
          // A mutation must see changes made after an older read began.
          await existing
          if (active.signal.aborted) return {}
        }
        return fetchEndpoint(endpoint)
      }))
      if (active.signal.aborted) return
      const failures = outcomes.flatMap(outcome => outcome.failure ? [outcome.failure] : [])
      if (!silent) notify(failures.length ? failures[0] instanceof Error ? failures[0].message : 'Could not refresh KubePhos.' : 'Everything is up to date.', failures.length > 0)
    } finally {
      if (foreground && !active.signal.aborted && --refreshes.current === 0) setRefreshing(false)
    }
  }, [notify, session?.authenticated, session?.user?.id, session?.user?.role, setSession])

  useEffect(() => {
    const active = new AbortController()
    controller.current = active
    snapshots.current = new Map()
    flights.current.clear()
    lastSuccess.current.clear()
    payloads.current.clear()
    refreshes.current = 0
    setData(emptyData)
    setSettled(new Set())
    setFailed(new Set())
    setRefreshing(false)
    if (session?.authenticated) void load()
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'hidden') return
      void load(true, true, true)
    }, 5000)
    const resume = () => {if (document.visibilityState === 'visible') void load(true, true, true)}
    document.addEventListener('visibilitychange', resume)
    return () => {
      active.abort()
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', resume)
    }
  }, [load, session?.authenticated])

  useEffect(() => {
    // Cached data stays visible on navigation. In-flight reads are shared,
    // so a slow request elsewhere cannot block this page.
    if (view) void load(true, false, true)
  }, [view, load])

  return {data, connected, refreshing, ready, load}
}
