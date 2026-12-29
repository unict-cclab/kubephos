import {useEffect, useState} from 'react'
import {savedLinks} from './answerLinks'
import {newMessageId, visibleAnswer, type Message} from './conversation'

// The conversation with Angelo survives a reload of the tab, not the closing of the browser:
// it is kept in sessionStorage, which belongs to the tab, under the user it was had with.
const key = 'kubephos.angelo.conversation'
const keptMessages = 40

interface Saved {user: string; messages: Pick<Message, 'role' | 'content' | 'error' | 'links'>[]}

// loadConversation returns what the user said with Angelo in this tab, or nothing when the
// tab holds another user's conversation, which is then forgotten.
export function loadConversation(user: string): Message[] {
  try {
    const saved = JSON.parse(window.sessionStorage.getItem(key) ?? 'null') as Saved | null
    if (!saved || saved.user !== user || !Array.isArray(saved.messages)) {
      forgetConversation()
      return []
    }
    return saved.messages
      .filter(message => (message.role === 'user' || message.role === 'assistant') && typeof message.content === 'string')
      .map(({role, content, error, links}) => ({id: newMessageId(), role, content, links: savedLinks(links), ...(typeof error === 'string' && {error})}))
  } catch {
    return []
  }
}

// saveConversation keeps the latest turns; an empty conversation leaves nothing behind, and
// neither does an answer with nothing to show yet, which a reload would leave unfinished.
export function saveConversation(user: string, messages: Message[]) {
  try {
    if (!messages.length) return forgetConversation()
    const saved: Saved = {user, messages: messages.filter(shown).slice(-keptMessages).map(({role, content, error, links}) => ({role, content, links, ...(error && {error})}))}
    window.sessionStorage.setItem(key, JSON.stringify(saved))
  } catch {
    // Storage is full or blocked: the conversation then lasts as long as the page.
  }
}

const shown = (message: Message) => Boolean(message.error || (message.role === 'user' ? message.content : visibleAnswer(message.content).text))

export function forgetConversation() {
  try {window.sessionStorage.removeItem(key)} catch { /* Nothing was saved. */ }
}

// Preferences of the browser, kept until they change: whether Angelo reasons before it
// answers (off, it answers sooner), and whether its window is docked beside the page.
const preferences = {reasoning: 'kubephos.angelo.reasoning', docked: 'kubephos.angelo.docked'}

export function usePreference(name: keyof typeof preferences): [boolean, (on: boolean) => void] {
  const [on, setOn] = useState(() => {
    try {return window.localStorage.getItem(preferences[name]) === 'on'} catch {return false}
  })
  useEffect(() => {
    try {window.localStorage.setItem(preferences[name], on ? 'on' : 'off')} catch { /* It lasts as long as the page. */ }
  }, [name, on])
  return [on, setOn]
}

// The width, in pixels, the reader gave the docked window; null for the usual one.
const widthKey = 'kubephos.angelo.width'

export function useDockedWidth(): [number | null, (width: number | null) => void] {
  const [width, setWidth] = useState(() => {
    try {return Number(window.localStorage.getItem(widthKey)) || null} catch {return null}
  })
  useEffect(() => {
    try {
      if (width) window.localStorage.setItem(widthKey, String(width))
      else window.localStorage.removeItem(widthKey)
    } catch { /* It lasts as long as the page. */ }
  }, [width])
  return [width, setWidth]
}
