import {useEffect, useRef} from 'react'
import {ActionIcon} from '../components/ActionIcon'
import {BotGlyph} from './BotGlyph'

// The conversation window: header, messages and composer. Angelo cannot answer yet, so the
// composer stays disabled until the local LLM is connected.
export function AssistantChat({name, close}: {name: string; close: () => void}) {
  const closeButton = useRef<HTMLButtonElement>(null)
  useEffect(() => {closeButton.current?.focus()}, [])
  return <section className="assistant-chat" id="assistant-chat" role="dialog" aria-label={name}>
    <header>
      <span className="assistant-avatar"><BotGlyph /></span>
      <span className="assistant-title"><strong>{name}</strong><span>Coming next</span></span>
      <button ref={closeButton} type="button" className="icon-button" aria-label={`Close ${name}`} title="Close" onClick={close}><ActionIcon name="close" /></button>
    </header>
    <div className="assistant-messages" role="log" aria-label="Conversation">
      <p className="assistant-message" data-author="assistant">Hi, I’m {name}, the KubePhos assistant. Soon you’ll be able to ask me about your clusters, experiments and results.</p>
    </div>
    <form className="assistant-composer" onSubmit={event => event.preventDefault()}>
      <textarea rows={1} disabled placeholder="Coming next" aria-label={`Message ${name}`} />
      <button type="submit" className="assistant-send" aria-label="Send" title="Send" disabled><SendGlyph /></button>
    </form>
  </section>
}

const SendGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 19V5M5 12l7-7 7 7" /></svg>
