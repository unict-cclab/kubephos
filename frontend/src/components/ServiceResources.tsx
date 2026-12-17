import {useEffect, useState, type FormEvent} from 'react'
import {request} from '../api'
import type {ManagedResource, Session} from '../types'
import {Dialog} from './Dialog'
import {ErrorFeedback, useErrorState} from './ToastRegion'
import {ValidatedInput} from './ValidatedInput'

const labels: Record<string, string> = {vm: 'VM', harbor: 'Harbor server', nfs: 'NFS server', 'ai-server': 'AI server'}

// Changes the CPU cores and memory of a service's VM. Proxmox applies them when the VM
// restarts, so it reboots once; its disk, address and access stay the same.
export function ServiceResources({resource, session}: {resource: ManagedResource; session: Session}) {
  const [open, setOpen] = useState(false)
  const [queued, setQueued] = useState(false)
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  useEffect(() => {if (resource.status !== 'ready' && resource.status !== 'maintenance-failed') setQueued(false)}, [resource.status])
  const label = labels[resource.kind]
  if (!label || session.user?.role !== 'admin') return null
  const blocked = queued || resource.status !== 'ready' && resource.status !== 'maintenance-failed'
  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const values = new FormData(event.currentTarget)
    setPending(true); setError('')
    try {
      await request(`/infrastructure-services/${resource.id}/resources`, {method: 'POST', body: JSON.stringify({cores: Number(values.get('cores')), memoryMiB: Number(values.get('memoryMiB'))})}, session.csrfToken)
      setQueued(true)
      setOpen(false)
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not change the resources.')
    } finally {
      setPending(false)
    }
  }
  return <>
    <button className="button secondary" disabled={blocked} title={blocked ? `The ${label} is not ready to change.` : undefined} onClick={() => {setError(''); setOpen(true)}}>Edit</button>
    {open && <Dialog open title={`Edit the ${label} resources`} onClose={pending ? undefined : () => setOpen(false)}>
      <form className="form-stack" onSubmit={event => void submit(event)} aria-busy={pending}>
        <p className="details-copy">The VM restarts once to apply them. Its disk, address and access stay the same.</p>
        <div className="capacity-grid">
          <label>CPU (cores)<ValidatedInput aria-label="CPU (cores)" name="cores" type="number" min={1} max={64} defaultValue={Number(resource.spec.cores) || 2} required /></label>
          <label>Memory (MiB)<ValidatedInput aria-label="Memory (MiB)" name="memoryMiB" type="number" min={512} max={131072} defaultValue={Number(resource.spec.memoryMiB) || 2048} required /></label>
        </div>
        <ErrorFeedback message={error} />
        <div className="dialog-actions"><button type="button" className="button secondary" onClick={() => setOpen(false)} disabled={pending}>Cancel</button><button className="button primary" disabled={pending}>{pending ? 'Saving…' : 'Save and restart'}</button></div>
      </form>
    </Dialog>}
  </>
}
