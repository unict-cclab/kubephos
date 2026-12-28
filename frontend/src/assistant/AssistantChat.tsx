import {useEffect, useRef, useState, type KeyboardEvent} from 'react'
import {ActionIcon} from '../components/ActionIcon'
import {AngeloLogo} from './AngeloLogo'
import {AnswerLinksContext} from './answerLinks'
import {DockEdge} from './DockEdge'
import {Markdown} from './Markdown'
import {visibleAnswer, type Message} from './conversation'
import {pageQuestions, useOpenPage} from './openPage'
import type {Conversation} from './useConversation'

type Waiting = 'disconnected' | 'disabled' | 'preparing' | 'failed'
export type Status = {status: Waiting | 'connected'; model?: string} | {status: 'unknown'}
const headline: Record<Status['status'], string> = {unknown: 'Status unavailable', disconnected: 'Not connected', disabled: 'Turned off', preparing: 'Getting ready', failed: 'Unavailable', connected: 'Online'}
// Questions to start from; on a page of results they are about it.
const generalQuestions = ['What can KubePhos do?', 'Analyse my latest experiment', 'How do I compare two autoscalers?']

// The conversation window. Angelo answers through the AI model an administrator connected;
// until there is one, the window explains how, and administrators can open the settings
// from here. Answers stream in as the model writes them, show what Angelo is looking up in
// KubePhos meanwhile, and can be stopped; closing the window does not stop them. The window
// floats over the page or, docked, sits beside it as wide as the reader drags it; Esc closes
// it from within.
export function AssistantChat({name, status, conversation, docked, dock, width, resize, close, connect}: {name: string; status: Status; conversation: Conversation; docked: boolean; dock: (docked: boolean) => void; width: number | null; resize: (width: number | null) => void; close: () => void; connect?: () => void}) {
  const {messages, answering, reasoning, setReasoning, ask, retry, stop, clear} = conversation
  const [draft, setDraft] = useState('')
  const chat = useRef<HTMLElement>(null)
  const closeButton = useRef<HTMLButtonElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const end = useRef<HTMLDivElement>(null)
  const connected = status.status === 'connected' ? status : null
  const page = useOpenPage()
  const suggestions = page ? pageQuestions(page) : generalQuestions
  // Focus comes in when the window opens, and back to the message box when an answer ends,
  // unless the reader went on working in the page meanwhile.
  useEffect(() => {
    const active = document.activeElement
    if (active && active !== document.body && !chat.current?.contains(active)) return
    ;(connected ? input.current : closeButton.current)?.focus()
  }, [connected, answering])
  // Braces matter: browsers may return a promise from scrollIntoView, and an effect may only return a cleanup.
  useEffect(() => {end.current?.scrollIntoView?.({block: 'end'})}, [messages])

  const send = (question: string) => {
    if (!question.trim() || answering) return
    ask(question)
    setDraft('')
  }
  const keyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'Enter' || event.shiftKey || event.nativeEvent.isComposing) return
    event.preventDefault()
    send(draft)
  }
  const last = messages[messages.length - 1]

  return <section ref={chat} className="assistant-chat" id="assistant-chat" role="dialog" aria-label={name} onKeyDown={event => {if (event.key === 'Escape') close()}}>
    {docked && <DockEdge width={width} resize={resize} />}
    <header>
      <span className="assistant-avatar"><AngeloLogo /></span>
      <span className="assistant-title" data-status={status.status}><strong>{name}<em className="assistant-badge" title="Artificial intelligence">AI</em></strong><span>{headline[status.status]}{connected && ` · ${connected.model}`}</span></span>
      {connected && messages.length > 0 && <button type="button" className="icon-button" aria-label="New conversation" title="New conversation" disabled={answering} onClick={clear}><NewGlyph /></button>}
      <button type="button" className="icon-button assistant-dock" aria-label="Dock beside the page" aria-pressed={docked} title={docked ? 'Float over the page' : 'Dock beside the page'} onClick={() => dock(!docked)}><DockGlyph /></button>
      <button ref={closeButton} type="button" className="icon-button" aria-label={`Close ${name}`} title="Close" onClick={close}><ActionIcon name="close" /></button>
    </header>
    <div className="assistant-messages" role="log" aria-label="Conversation" aria-busy={answering}>
      {connected && <>
        <div className="assistant-message" data-author="assistant"><p>Hi, I’m {name}, the AI assistant of KubePhos. Ask me how KubePhos works, or about your clusters, experiments and results: I can look them up and analyze them with you.</p></div>
        {messages.length === 0 && <div className="assistant-suggestions" aria-label="Suggested questions">{suggestions.map(suggestion => <button key={suggestion} type="button" onClick={() => send(suggestion)}>{suggestion}</button>)}</div>}
        {messages.map(message => <Bubble key={message.id} message={message} answering={answering && message === last} retry={message === last && message.error ? retry : undefined} />)}
      </>}
      {status.status in waiting && <StatusCard status={status.status as Waiting} connect={connect && (() => {close(); connect()})} />}
      <div ref={end} />
    </div>
    <form className="assistant-composer" onSubmit={event => {event.preventDefault(); send(draft)}}>
      <div className="assistant-input">
        <textarea ref={input} rows={1} value={draft} disabled={!connected} maxLength={8000} placeholder={connected ? `Message ${name}…` : `${name} is not available yet`} aria-label={`Message ${name}`} onChange={event => setDraft(event.target.value)} onKeyDown={keyDown} />
        {connected && <button type="button" className="assistant-reasoning" aria-pressed={reasoning} disabled={answering} title={reasoning ? 'Reasoning on: Angelo thinks before it answers, better for harder questions but slower.' : 'Reasoning off: Angelo answers straight away. Turn on to let it think first.'} onClick={() => setReasoning(!reasoning)}><ThinkGlyph on={reasoning} />Reasoning</button>}
        {answering
          ? <button type="button" className="assistant-send" aria-label="Stop answer" title="Stop" onClick={stop}><StopGlyph /></button>
          : <button type="submit" className="assistant-send" aria-label="Send" title="Send" disabled={!connected || !draft.trim()}><SendGlyph /></button>}
      </div>
      {connected && <p className="assistant-note">{name} is an AI running {connected.model} on its AI server. It can make mistakes: check important answers.</p>}
    </form>
  </section>
}

function Bubble({message, answering, retry}: {message: Message; answering: boolean; retry?: () => void}) {
  if (message.role === 'user') return <div className="assistant-message" data-author="user"><p>{message.content}</p></div>
  if (message.error) return <div className="assistant-message" data-author="assistant" data-error="" role="alert"><p>{message.error}</p>{retry && <button type="button" className="assistant-retry" onClick={retry}>Try again</button>}</div>
  const {text, thinking, reasoning} = visibleAnswer(message.content)
  const working = message.activity ?? (thinking ? 'Thinking' : undefined)
  return <div className="assistant-message" data-author="assistant">
    {reasoning && !thinking && <details className="assistant-thoughts"><summary>Reasoning</summary><p>{reasoning}</p></details>}
    {text && <AnswerLinksContext.Provider value={message.links}><Markdown text={text} /></AnswerLinksContext.Provider>}
    {answering && (!text || message.activity) && <span className="assistant-typing" role="status" aria-label={working ?? 'Writing'}>{working && <span>{working}</span>}<i /><i /><i /></span>}
  </div>
}

// Why Angelo cannot answer yet, and the way forward: administrators open its settings,
// everyone else is told whom to ask.
const waiting: Record<Waiting, {title: string; text: string; action: string; ask: string}> = {
  disconnected: {title: 'Connect Angelo to an AI model', text: 'Angelo answers through an AI model: on a server KubePhos creates for it, or on a model server you already run.', action: 'Set up Angelo', ask: 'Ask an administrator to set up Angelo.'},
  disabled: {title: 'Angelo is turned off', text: 'Its connection to the model server is saved, but switched off.', action: 'Open settings', ask: 'Ask an administrator to turn it on.'},
  preparing: {title: 'Angelo is getting ready', text: 'KubePhos is preparing its AI server and downloading the model. This takes a while.', action: 'Follow the setup', ask: 'Check back in a little while.'},
  failed: {title: 'Angelo’s AI server is not working', text: 'Its setup did not complete, so Angelo cannot answer.', action: 'Open settings', ask: 'Ask an administrator to look at it.'},
}

function StatusCard({status, connect}: {status: Waiting; connect?: () => void}) {
  const {title, text, action, ask} = waiting[status]
  return <div className="assistant-connect" data-status={status}>
    <span className="assistant-connect-icon"><PlugGlyph /></span>
    <strong>{title}</strong>
    <p>{text}</p>
    {connect ? <button type="button" className="button primary" onClick={connect}>{action}</button> : <p className="muted">{ask}</p>}
  </div>
}

// A light bulb, lit when Angelo reasons.
const ThinkGlyph = ({on}: {on: boolean}) => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9.5 19h5M10.5 22h3M12 6a5 5 0 0 0-3 9c.5.4.8 1 .8 1.6v.4h4.4v-.4c0-.6.3-1.2.8-1.6a5 5 0 0 0-3-9z" fill={on ? 'currentColor' : 'none'} />{on && <path d="M12 1.5v1.5M4.6 4.6l1 1M19.4 4.6l-1 1M2 11h1.5M20.5 11H22" />}</svg>
const SendGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 19V5M5 12l7-7 7 7" /></svg>
const StopGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="7" y="7" width="10" height="10" rx="2" fill="currentColor" stroke="none" /></svg>
const NewGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z" /></svg>
// A window with a panel on its right, as Angelo sits when docked.
const DockGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2" /><path d="M14 4v16" /></svg>
const PlugGlyph =() => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 2v5M15 2v5M6 7h12v4a6 6 0 0 1-12 0zM12 17v5" /></svg>
