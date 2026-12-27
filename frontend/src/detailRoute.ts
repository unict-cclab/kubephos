import {useEffect, useState} from 'react'
import type {View} from './types'
import {isNavigableView} from './navigation'

export interface DetailRoute {
  kind: string
  id: string
}

// The address of a page may end with its own settings ("?from=…").
const page = (hash: string) => hash.replace(/^#/, '').split('?')[0]

// The views are the navigation's destinations, so a new page is reachable by address too.
export function hashView(hash: string): View {
  const view = page(hash).split('/')[0]
  if (view === 'suites') return 'results'
  return isNavigableView(view) ? view : 'overview'
}

// "#results/new" opens the experiment launcher from anywhere in the application.
export const newExperimentHash = 'results/new'

export function isNewExperimentRoute(hash: string): boolean {
  return hash.replace(/^#/, '') === newExperimentHash
}

export function parseDetailRoute(hash: string, view: View): DetailRoute | null {
  const [section, kind, rawID, ...extra] = page(hash).split('/')
  if (section !== view || !kind || !rawID || extra.length) return null
  try {
    return {kind, id: decodeURIComponent(rawID)}
  } catch {
    return null
  }
}

export function useDetailRoute(view: View) {
  const [route, setRoute] = useState<DetailRoute | null>(() => parseDetailRoute(window.location.hash, view))
  useEffect(() => {
    const update = () => setRoute(parseDetailRoute(window.location.hash, view))
    window.addEventListener('hashchange', update)
    return () => window.removeEventListener('hashchange', update)
  }, [view])
  const open = (kind: string, id: string) => {
    window.location.hash = `${view}/${kind}/${encodeURIComponent(id)}`
    setRoute({kind, id})
  }
  const close = () => {
    window.location.hash = view
    setRoute(null)
  }
  return {route, open, close}
}
