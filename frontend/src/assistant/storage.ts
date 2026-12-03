import {newMessageId, visibleAnswer, type Message} from './conversation'

// The conversation with Angelo survives a reload of the tab, not the closing of the browser:
// it is kept in sessionStorage, which belongs to the tab, under the user it was had with.
const key = 'kubephos.angelo.conversation'
const keptMessages = 40

interface Saved {user: string; messages: Pick<Message, 'role' | 'content' | 'error'>[]}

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
      .map(({role, content, error}) => ({id: newMessageId(), role, content, ...(typeof error === 'string' && {error})}))
  } catch {
    return []
  }
}

// saveConversation keeps the latest turns; an empty conversation leaves nothing behind, and
// neither does an answer with nothing to show yet, which a reload would leave unfinished.
export function saveConversation(user: string, messages: Message[]) {
  try {
    if (!messages.length) return forgetConversation()
    const saved: Saved = {user, messages: messages.filter(shown).slice(-keptMessages).map(({role, content, error}) => ({role, content, ...(error && {error})}))}
    window.sessionStorage.setItem(key, JSON.stringify(saved))
  } catch {
    // Storage is full or blocked: the conversation then lasts as long as the page.
  }
}

const shown = (message: Message) => Boolean(message.error || (message.role === 'user' ? message.content : visibleAnswer(message.content).text))

export function forgetConversation() {
  try {window.sessionStorage.removeItem(key)} catch { /* Nothing was saved. */ }
}

// Whether Angelo reasons is a preference of the browser, kept until it is changed. Off,
// Angelo answers sooner.
const reasoningKey = 'kubephos.angelo.reasoning'

export function loadReasoning(): boolean {
  try {return window.localStorage.getItem(reasoningKey) === 'on'} catch {return false}
}

export function saveReasoning(on: boolean) {
  try {window.localStorage.setItem(reasoningKey, on ? 'on' : 'off')} catch { /* It lasts as long as the page. */ }
}
