import {useEffect, useRef, useState, type Dispatch, type KeyboardEvent, type SetStateAction} from 'react'
import {request} from '../api'
import {ActionIcon} from '../components/ActionIcon'
import {BotGlyph} from './BotGlyph'
import {Markdown} from './Markdown'
import {streamAnswer, visibleAnswer, type Message} from './conversation'

type Waiting = 'disconnected' | 'disabled' | 'preparing' | 'failed'
type Status = {status: Waiting | 'connected'; model?: string} | {status: 'checking' | 'unknown'}
const headline: Record<Status['status'], string> = {checking: 'Checking…', unknown: 'Status unavailable', disconnected: 'Not connected', disabled: 'Turned off', preparing: 'Getting ready', failed: 'Unavailable', connected: 'Online'}
const suggestions = ['What can KubePhos do?', 'How do I create a Kubernetes cluster?', 'How do I compare two autoscalers?']
let sequence = 0

// The conversation window. Angelo answers through the local AI service an administrator
// connected; until there is one, the window explains how, and administrators can open the
// settings from here. Answers stream in as the model writes them and can be stopped.
export function AssistantChat({name, csrfToken, messages, setMessages, close, connect}: {name: string; csrfToken?: string; messages: Message[]; setMessages: Dispatch<SetStateAction<Message[]>>; close: () => void; connect?: () => void}) {
  const [status, setStatus] = useState<Status>({status: 'checking'})
  const [draft, setDraft] = useState('')
  const [answering, setAnswering] = useState(false)
  const closeButton = useRef<HTMLButtonElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const end = useRef<HTMLDivElement>(null)
  const abort = useRef<AbortController | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    void request<Status>('/assistant', {}, undefined, controller.signal).then(setStatus).catch(() => {if (!controller.signal.aborted) setStatus({status: 'unknown'})})
    return () => {controller.abort(); abort.current?.abort()}
  }, [])
  const connected = status.status === 'connected' ? status : null
  useEffect(() => {(connected ? input.current : closeButton.current)?.focus()}, [connected])
  // Braces matter: browsers may return a promise from scrollIntoView, and an effect may only return a cleanup.
  useEffect(() => {end.current?.scrollIntoView?.({block: 'end'})}, [messages])

  const ask = async (question: string, history: Message[]) => {
    const text = question.trim()
    if (!text || answering) return
    const answer: Message = {id: ++sequence, role: 'assistant', content: ''}
    const conversation: Message[] = [...history, {id: ++sequence, role: 'user', content: text}]
    const update = (change: (message: Message) => Message) => setMessages(current => current.map(message => message.id === answer.id ? change(message) : message))
    setMessages([...conversation, answer])
    setDraft('')
    setAnswering(true)
    const controller = new AbortController()
    abort.current = controller
    try {
      await streamAnswer(conversation, csrfToken, controller.signal, piece => update(message => ({...message, content: message.content + piece})))
    } catch (cause) {
      if (!controller.signal.aborted) update(message => ({...message, error: cause instanceof Error ? cause.message : `${name} could not answer.`}))
    } finally {
      abort.current = null
      setAnswering(false)
      // A stopped answer keeps what was written; one stopped before any word goes away.
      if (controller.signal.aborted) setMessages(current => current.filter(message => message.id !== answer.id || message.content))
      input.current?.focus()
    }
  }
  const retry = () => {
    const index = messages.map(message => message.role).lastIndexOf('user')
    if (index >= 0) void ask(messages[index].content, messages.slice(0, index))
  }
  const keyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'Enter' || event.shiftKey || event.nativeEvent.isComposing) return
    event.preventDefault()
    void ask(draft, messages)
  }
  const last = messages[messages.length - 1]

  return <section className="assistant-chat" id="assistant-chat" role="dialog" aria-label={name}>
    <header>
      <span className="assistant-avatar"><BotGlyph /></span>
      <span className="assistant-title" data-status={status.status}><strong>{name}</strong><span>{headline[status.status]}{connected && ` · ${connected.model}`}</span></span>
      {connected && messages.length > 0 && <button type="button" className="icon-button" aria-label="New conversation" title="New conversation" disabled={answering} onClick={() => setMessages([])}><NewGlyph /></button>}
      <button ref={closeButton} type="button" className="icon-button" aria-label={`Close ${name}`} title="Close" onClick={close}><ActionIcon name="close" /></button>
    </header>
    <div className="assistant-messages" role="log" aria-label="Conversation" aria-busy={answering}>
      {connected && <>
        <div className="assistant-message" data-author="assistant"><p>Hi, I’m {name}, the KubePhos assistant. Ask me how KubePhos works: clusters, experiments, strategies and results.</p></div>
        {messages.length === 0 && <div className="assistant-suggestions" aria-label="Suggested questions">{suggestions.map(suggestion => <button key={suggestion} type="button" onClick={() => void ask(suggestion, messages)}>{suggestion}</button>)}</div>}
        {messages.map(message => <Bubble key={message.id} message={message} answering={answering && message === last} retry={message === last && message.error ? retry : undefined} />)}
      </>}
      {status.status in waiting && <StatusCard status={status.status as Waiting} connect={connect && (() => {close(); connect()})} />}
      <div ref={end} />
    </div>
    <form className="assistant-composer" onSubmit={event => {event.preventDefault(); void ask(draft, messages)}}>
      <div className="assistant-input">
        <textarea ref={input} rows={1} value={draft} disabled={!connected} maxLength={8000} placeholder={connected ? `Message ${name}…` : `${name} is not available yet`} aria-label={`Message ${name}`} onChange={event => setDraft(event.target.value)} onKeyDown={keyDown} />
        {answering
          ? <button type="button" className="assistant-send" aria-label="Stop answer" title="Stop" onClick={() => abort.current?.abort()}><StopGlyph /></button>
          : <button type="submit" className="assistant-send" aria-label="Send" title="Send" disabled={!connected || !draft.trim()}><SendGlyph /></button>}
      </div>
      {connected && <p className="assistant-note">{name} runs on {connected.model} on its AI server and can make mistakes.</p>}
    </form>
  </section>
}

function Bubble({message, answering, retry}: {message: Message; answering: boolean; retry?: () => void}) {
  if (message.role === 'user') return <div className="assistant-message" data-author="user"><p>{message.content}</p></div>
  if (message.error) return <div className="assistant-message" data-author="assistant" data-error="" role="alert"><p>{message.error}</p>{retry && <button type="button" className="assistant-retry" onClick={retry}>Try again</button>}</div>
  const {text, thinking} = visibleAnswer(message.content)
  return <div className="assistant-message" data-author="assistant">
    {text && <Markdown text={text} />}
    {answering && !text && <span className="assistant-typing" aria-label={thinking ? 'Thinking' : 'Writing'}>{thinking && <span>Thinking</span>}<i /><i /><i /></span>}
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

const SendGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 19V5M5 12l7-7 7 7" /></svg>
const StopGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="7" y="7" width="10" height="10" rx="2" fill="currentColor" stroke="none" /></svg>
const NewGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z" /></svg>
const PlugGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M9 2v5M15 2v5M6 7h12v4a6 6 0 0 1-12 0zM12 17v5" /></svg>
