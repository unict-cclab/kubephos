import {useCallback, useEffect, useState} from 'react'
import {workloadWindow, type LoadedDataset} from '../../resultsData'
import {formatClock} from './display'

// Part of a run the reader chose on the main chart, in milliseconds since the measured
// window began. It lives in the page address, so a link opens on the same part.
export interface Interval {from: number; to: number}

export const formatInterval = ({from, to}: Interval) => `${formatClock(from / 1000)}–${formatClock(to / 1000)}`

export function readInterval(hash: string): Interval | undefined {
  const query = new URLSearchParams(hash.split('?')[1])
  if (!query.has('from') || !query.has('to')) return undefined
  const from = Number(query.get('from')) * 1000
  const to = Number(query.get('to')) * 1000
  return Number.isFinite(to) && from >= 0 && to > from ? {from, to} : undefined
}

// The address with another interval or service; what is not given stays as it was, and an
// undefined one goes away.
export function withPlace(hash: string, place: {interval?: Interval; service?: string}): string {
  const [page, query] = hash.split('?')
  const settings = new URLSearchParams(query)
  const set = (name: string, value?: string) => value === undefined ? settings.delete(name) : settings.set(name, value)
  if ('interval' in place) {
    set('from', place.interval && String(Math.round(place.interval.from / 1000)))
    set('to', place.interval && String(Math.round(place.interval.to / 1000)))
  }
  if ('service' in place) set('service', place.service)
  return settings.size ? `${page}?${settings}` : page
}

export const readService = (hash: string) => new URLSearchParams(hash.split('?')[1]).get('service') ?? undefined

// A setting of the page that lives in its address.
function useAddress<T>(read: (hash: string) => T, write: (hash: string, value: T) => string) {
  const [value, setValue] = useState(() => read(window.location.hash))
  useEffect(() => {
    const update = () => setValue(read(window.location.hash))
    window.addEventListener('hashchange', update)
    return () => window.removeEventListener('hashchange', update)
  }, [read])
  const select = useCallback((next: T) => {
    // Replaced, not pushed: the page stays the same and "back" still leaves it.
    window.history.replaceState(window.history.state, '', write(window.location.hash || '#', next))
    setValue(next)
  }, [write])
  return [value, select] as const
}

export const withInterval = (hash: string, interval?: Interval) => withPlace(hash, {interval})
const withService = (hash: string, service?: string) => withPlace(hash, {service})
export const useInterval = () => useAddress(readInterval, withInterval)
// The service whose pods are on show.
export const useService = () => useAddress(readService, withService)

// The interval as far as these runs go; none when they all ended before it.
export function fitInterval(interval: Interval | undefined, items: LoadedDataset[]): Interval | undefined {
  if (!interval) return undefined
  const longest = Math.max(0, ...items.map(item => {const {start, end} = workloadWindow(item.dataset); return end - start}))
  const to = Math.min(interval.to, longest)
  return to > interval.from ? {from: interval.from, to} : undefined
}

// The same run, measured only during the interval. What the load generator and the control
// plane summed up over the whole run is left out: it does not describe the interval.
export function during(item: LoadedDataset, {from, to}: Interval): LoadedDataset {
  const {start, end} = workloadWindow(item.dataset)
  const spec = item.dataset.spec
  const session = spec.runContext?.loadSession
  return {...item, origin: start, aggregateCache: new Map(), dataset: {...item.dataset, spec: {
    ...spec,
    workloadStartedAt: new Date(start + from).toISOString(),
    end: new Date(Math.min(end, start + to)).toISOString(),
    locustSummary: undefined,
    controlMetrics: undefined,
    // The load was already running when the interval began.
    runContext: spec.runContext && session ? {...spec.runContext, loadSession: {...session, warmupSeconds: (session.warmupSeconds ?? 0) + from / 1000}} : spec.runContext
  }}}
}
