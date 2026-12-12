import {useEffect, useState, type FormEvent} from 'react'
import {request} from '../api'
import type {ManagedResource, Session} from '../types'
import {Dialog} from './Dialog'
import {ProxmoxNodeSelect} from './ProxmoxNodeSelect'
import {ErrorFeedback, useErrorState} from './ToastRegion'

const labels: Record<string, string> = {harbor: 'Harbor', nfs: 'NFS'}

// Moves the VM of a Harbor or NFS server to another Proxmox server. The VM migrates live,
// so the service keeps its address, its credentials and the clusters that use it.
export function ServiceMove({resource, session}: {resource: ManagedResource; session: Session}) {
  const [open, setOpen] = useState(false)
  const [queued, setQueued] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  useEffect(() => {if (resource.status !== 'ready' && resource.status !== 'maintenance-failed') setQueued(false)}, [resource.status])
  const label = labels[resource.kind]
  if (!label || session.user?.role !== 'admin') return null
  const current = String(resource.spec.node ?? '')
  const blocked = queued || resource.status !== 'ready' && resource.status !== 'maintenance-failed'
  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const node = String(new FormData(event.currentTarget).get('node') ?? '')
    setPending(true); setError('')
    try {
      await request(`/infrastructure-services/${resource.id}/move`, {method: 'POST', body: JSON.stringify({node})}, session.csrfToken)
      setQueued(true)
      setOpen(false)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not move the server.')
    } finally {
      setPending(false)
    }
  }
  return <>
    <button className="button secondary" disabled={blocked} title={blocked ? `The ${label} server is not ready to move.` : undefined} onClick={() => {setError(''); setOpen(true)}}>Move</button>
    {open && <Dialog open title={`Move the ${label} server`} onClose={pending ? undefined : () => setOpen(false)}>
      <form className="form-stack" onSubmit={event => void submit(event)} aria-busy={pending}>
        <p className="details-copy">It now runs on <strong>{current || 'an unknown server'}</strong>. Its VM moves while it keeps running: the address, the credentials and the clusters that use it stay the same.</p>
        <ProxmoxNodeSelect connectionID={resource.connectionId ?? ''} defaultNode={current} />
        <ErrorFeedback message={error} />
        <div className="dialog-actions"><button type="button" className="button secondary" onClick={() => setOpen(false)} disabled={pending}>Cancel</button><button className="button primary" disabled={pending}>{pending ? 'Moving…' : 'Move'}</button></div>
      </form>
    </Dialog>}
  </>
}
