import {createContext} from 'react'
import {withPlace} from '../components/results/interval'
import {openPage, revealOn} from './openPage'

// The moments of a run and the services that an answer names lead to the charts of the
// experiment it is about. The address is KubePhos' own and never comes from the answer.
export interface AnswerLinks {
  // The page of results, as "#results/…" without its settings.
  page: string
  // The experiment, when it is not the one that was open.
  name?: string
  services: string[]
  length: number
}

// What the server says it read to answer. A comparison has only a name.
export interface AnswerSource {experiment?: string; name: string; services?: string[]; seconds?: number}

export const AnswerLinksContext = createContext<AnswerLinks | undefined>(undefined)

const pageAddress = /^#(?:results|experiments)\/instance\/[^/?#]+$/

// linksHere are the links an answer to a question asked now can have.
export function linksHere(): AnswerLinks | undefined {
  const page = window.location.hash.split('?')[0]
  const open = openPage()
  return open?.length && pageAddress.test(page) ? {page, services: open.services, length: open.length} : undefined
}

// linksTo are the links of an answer that was read from these results: none when they are of
// several experiments, since a moment could be of any. The page already open stays the one.
export function linksTo(read: AnswerSource[], here?: AnswerLinks): AnswerLinks | undefined {
  const {experiment, name, services = [], seconds} = read[read.length - 1]
  if (!experiment || !seconds || read.some(item => item.experiment !== experiment)) return undefined
  const id = encodeURIComponent(experiment)
  return here?.page.endsWith(`/${id}`) ? here : {page: `#results/instance/${id}`, name, services, length: seconds}
}

// savedLinks checks what comes back from the browser's storage.
export function savedLinks(value: unknown): AnswerLinks | undefined {
  const links = value as AnswerLinks | undefined
  return links && pageAddress.test(links.page) && Array.isArray(links.services) && links.services.every(name => typeof name === 'string') && links.length > 0 ? {page: links.page, ...(typeof links.name === 'string' && {name: links.name}), services: links.services, length: links.length} : undefined
}

export type Target = {service: string} | {from: number; to: number}

const moment = String.raw`\d{1,3}:[0-5]\d(?::[0-5]\d)?`
const seconds = (text: string) => text.split(':').reduce((total, part) => total * 60 + Number(part), 0)
// A single moment shows two minutes on either side of it.
const around = 120

// split cuts a text at the moments, intervals and services it names.
export function split(text: string, links: AnswerLinks): Array<{text: string; target?: Target}> {
  const names = links.services.filter(Boolean).sort((a, b) => b.length - a.length).map(name => name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  // Not a time of day ("10:30 UTC"), nor a part of a longer number or name.
  const pattern = new RegExp(String.raw`(?<![\w:.-])(?:(${moment})(?:\s?[–—-]\s?(${moment}))?(?!\w|:\d|\s?UTC)${names.length ? `|(${names.join('|')})(?![\\w-])` : ''})`, 'g')
  const parts: Array<{text: string; target?: Target}> = []
  let end = 0
  for (const match of text.matchAll(pattern)) {
    const [whole, first, last, service] = match
    const from = first ? seconds(first) : 0
    const to = last ? seconds(last) : from
    if (first && (to > links.length || last && to <= from)) continue
    if (match.index > end) parts.push({text: text.slice(end, match.index)})
    parts.push({text: whole, target: service ? {service} : last ? {from, to} : {from: Math.max(0, from - around), to: Math.min(links.length, from + around)}})
    end = match.index + whole.length
  }
  if (end < text.length) parts.push({text: text.slice(end)})
  return parts
}

// follow goes to the charts. On the page that is already open it only changes what they show.
export function follow(links: AnswerLinks, target: Target) {
  const part = 'service' in target ? 'pods' : 'timeline'
  const here = window.location.hash.split('?')[0] === links.page
  const place = 'service' in target ? {service: target.service} : {interval: {from: target.from * 1000, to: target.to * 1000}}
  const address = withPlace(here ? window.location.hash : links.page, place)
  if (!here) {revealOn(links.page, part); window.location.hash = address; return}
  window.history.replaceState(window.history.state, '', address)
  window.dispatchEvent(new HashChangeEvent('hashchange'))
  openPage()?.reveal(part)
}
