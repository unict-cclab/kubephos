import {useEffect, useRef, useState} from 'react'
import {AssistantChat} from './AssistantChat'
import {BotGlyph} from './BotGlyph'
import type {Message} from './conversation'
import './assistant.css'

// Angelo, the KubePhos assistant: a button in the bottom-right corner that opens a chat in
// its place. It answers through a local AI service that administrators connect in its
// settings, which `connect` opens. The conversation lives here, so closing the window keeps
// it. Everything lives in this folder; App.tsx loads it lazily, so it adds nothing to the
// initial bundle.
const name = 'Angelo'

export default function Assistant({csrfToken, connect}: {csrfToken?: string; connect?: () => void}) {
  const [open, setOpen] = useState(false)
  const [messages, setMessages] = useState<Message[]>([])
  const launcher = useRef<HTMLButtonElement>(null)
  const opened = useRef(false)
  // Back on the launcher after closing, so keyboard users stay where they were.
  useEffect(() => {
    if (!open && opened.current) launcher.current?.focus()
    opened.current = open
  }, [open])
  useEffect(() => {
    if (!open) return
    const escape = (event: KeyboardEvent) => {if (event.key === 'Escape') setOpen(false)}
    document.addEventListener('keydown', escape)
    return () => document.removeEventListener('keydown', escape)
  }, [open])
  return <div className="assistant">
    {open
      ? <AssistantChat name={name} csrfToken={csrfToken} messages={messages} setMessages={setMessages} close={() => setOpen(false)} connect={connect} />
      : <button ref={launcher} type="button" className="assistant-launcher" aria-label={`Open ${name}`} title={name} aria-haspopup="dialog" onClick={() => setOpen(true)}><BotGlyph /></button>}
  </div>
}
