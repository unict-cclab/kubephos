import {useEffect, useRef, useState} from 'react'
import {ApiError, request} from '../api'
import {AngeloLogo} from './AngeloLogo'
import {AssistantChat, type Status} from './AssistantChat'
import {useConversation} from './useConversation'
import './assistant.css'

// Angelo, the KubePhos assistant: a button in the bottom-right corner that opens a chat in
// its place. It answers through a local AI service that administrators connect in its
// settings, which `connect` opens. The conversation lives here, so closing the window keeps
// it and lets an answer finish meanwhile; the launcher shows that Angelo is still writing.
// Someone the administrators did not let chat with Angelo does not see it at all, and until
// Angelo is set up only administrators, who can set it up, see it.
// Everything lives in this folder; App.tsx loads it lazily, so it adds nothing to the
// initial bundle.
const name = 'Angelo'

export default function Assistant({user, csrfToken, connect}: {user: string; csrfToken?: string; connect?: () => void}) {
  const [open, setOpen] = useState(false)
  const status = useStatus(open)
  const conversation = useConversation(user, csrfToken, `${name} could not answer.`)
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
  // An open window stays, to tell its reader if Angelo was disconnected meanwhile.
  const unset = status?.status === 'disconnected' && !connect
  if (!status || unset && !open) return null
  const label = conversation.answering ? `Open ${name}, still answering` : `Open ${name}`
  return <div className="assistant">
    {open
      ? <AssistantChat name={name} status={status} conversation={conversation} close={() => setOpen(false)} connect={connect} />
      : <button ref={launcher} type="button" className="assistant-launcher" aria-label={label} title={label} aria-haspopup="dialog" data-answering={conversation.answering || undefined} onClick={() => setOpen(true)}><AngeloLogo /></button>}
  </div>
}

// useStatus asks what Angelo can do when the page loads and each time the window opens or
// closes, keeping the last answer meanwhile. It is null, and Angelo hidden, until KubePhos
// answers and for someone who may not chat with Angelo; if KubePhos cannot tell, Angelo
// shows and says so.
function useStatus(open: boolean): Status | null {
  const [status, setStatus] = useState<Status | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    request<Status>('/assistant', {}, undefined, controller.signal).then(setStatus).catch(cause => {
      if (!controller.signal.aborted) setStatus(cause instanceof ApiError && cause.status === 403 ? null : {status: 'unknown'})
    })
    return () => controller.abort()
  }, [open])
  return status
}
