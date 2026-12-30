import {useId, useState, type FormEvent, type ReactNode} from 'react'
import {Dialog} from '../components/Dialog'

// FormDialog closes when its action succeeds.
export function FormDialog({title, action, ready = true, submit, close, children}: {title: string; action: string; ready?: boolean; submit: () => Promise<boolean>; close: () => void; children: ReactNode}) {
  const id = useId()
  const [pending, setPending] = useState(false)
  const send = async (event: FormEvent) => {
    event.preventDefault()
    setPending(true)
    if (await submit()) close()
    else setPending(false)
  }
  return <Dialog open title={title} onClose={close} footer={<>
    <button type="button" className="button secondary" onClick={close}>Cancel</button>
    <button className="button primary" form={id} disabled={pending || !ready}>{action}</button>
  </>}>
    <form id={id} className="simulator-dialog" onSubmit={event => void send(event)}>{children}</form>
  </Dialog>
}
