import {useEffect, useRef, useState} from 'react'
import {AssistantChat} from './AssistantChat'
import {BotGlyph} from './BotGlyph'
import './assistant.css'

// Angelo, the KubePhos assistant: a button in the bottom-right corner that opens a chat in
// its place. The answers will come from a local LLM; until then the chat only says it is
// coming next. Everything lives in this folder; App.tsx loads it lazily, so it adds nothing
// to the initial bundle.
const name = 'Angelo'

export default function Assistant() {
  const [open, setOpen] = useState(false)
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
      ? <AssistantChat name={name} close={() => setOpen(false)} />
      : <button ref={launcher} type="button" className="assistant-launcher" aria-label={`Open ${name}`} title={name} aria-haspopup="dialog" onClick={() => setOpen(true)}><BotGlyph /></button>}
  </div>
}
