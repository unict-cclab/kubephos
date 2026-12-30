import {useId, useState, type FormEvent, type ReactNode} from 'react'
import {Dialog} from '../components/Dialog'

// FormDialog closes when its action succeeds, and stays open while it is under way: closing it would not stop it.
export function FormDialog({title, action, progress, ready = true, submit, close, children}: {title: string; action: string; progress: string; ready?: boolean; submit: () => Promise<boolean>; close: () => void; children: ReactNode}) {
  const id = useId()
  const [pending, setPending] = useState(false)
  const send = async (event: FormEvent) => {
    event.preventDefault()
    setPending(true)
    if (await submit()) close()
    else setPending(false)
  }
  return <Dialog open title={title} onClose={pending ? undefined : close} footer={<>
    <button type="button" className="button secondary" disabled={pending} onClick={close}>Cancel</button>
    <button className="button primary" form={id} disabled={pending || !ready}>{pending ? progress : action}</button>
  </>}>
    <form id={id} className="simulator-dialog" aria-busy={pending} onSubmit={event => void send(event)}>{children}</form>
  </Dialog>
}
