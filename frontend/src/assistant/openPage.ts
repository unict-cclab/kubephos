import {useEffect, useSyncExternalStore} from 'react'
import {formatInterval} from '../components/results/interval'

// What the page of results and Angelo know of each other. The page tells what it shows, which
// goes with every question; Angelo tells whether it can be asked. The two are far apart in the
// tree and Angelo loads later, so they meet here.

// What goes with a question. The server looks the ids up with the person's permissions.
export interface PageContext {
  experiment?: string
  comparison?: string
  // The one run on show.
  run?: string
  service?: string
  // The interval chosen on the charts, in seconds since the run began.
  from?: number
  to?: number
  findings?: string[]
}

export interface OpenPage {
  context: PageContext
  several: boolean
  // What an answer can link to: the services and the seconds the run lasts, none without charts.
  services: string[]
  length?: number
  // Brings the charts into view.
  reveal: (part: ChartPart) => void
}

type ChartPart = 'timeline' | 'pods'

interface Angelo {busy: boolean; ask: (question: string) => void}

function store<T>() {
  let value: T | undefined
  const listeners = new Set<() => void>()
  return {
    get: () => value,
    set: (next: T | undefined) => {value = next; listeners.forEach(listener => listener())},
    subscribe: (listener: () => void) => {listeners.add(listener); return () => {listeners.delete(listener)}}
  }
}

const page = store<OpenPage>()
const angelo = store<Angelo>()

export const openPage = page.get
export const useOpenPage = () => useSyncExternalStore(page.subscribe, page.get)
export const useAngelo = () => useSyncExternalStore(angelo.subscribe, angelo.get)

// usePublished keeps a value in a store while the component is on screen.
function usePublished<T>(target: ReturnType<typeof store<T>>, value: T | undefined) {
  useEffect(() => {
    target.set(value)
    return () => {if (target.get() === value) target.set(undefined)}
  }, [target, value])
}

export const usePublishAngelo = (value: Angelo | undefined) => usePublished(angelo, value)

// What to bring into view once the page an answer leads to has its charts.
let awaited: {address: string; part: ChartPart} | undefined
export const revealOn = (address: string, part: ChartPart) => {awaited = {address, part}}

export function usePublishPage(value: OpenPage | undefined) {
  usePublished(page, value)
  useEffect(() => {
    if (!awaited || !value?.length || !awaited.address.endsWith(`/${encodeURIComponent(value.context.experiment ?? '')}`)) return
    const {part} = awaited
    awaited = undefined
    value.reveal(part)
  }, [value])
}

// The findings are sent as the page words them, within the 2 KB the server reads.
const findingsLimit = 2000

export function findingsFor(texts: string[]): string[] {
  let size = 0
  return texts.filter(text => (size += new TextEncoder().encode(text).length) <= findingsLimit)
}

// Questions for the page that is open, instead of the general ones.
export function pageQuestions({context, several}: OpenPage): string[] {
  const {from, to, service} = context
  return [
    ...from !== undefined && to ? [`What happened in ${formatInterval({from: from * 1000, to: to * 1000})}?`] : [],
    ...service ? [`How did ${service} scale?`] : [],
    ...several ? ['How do these configurations differ?', 'Which differences can I trust?'] : ['Summarise this run', 'How did it scale?'],
    'Where is the weakest point?',
    'What should I test next?'
  ].slice(0, 4)
}
