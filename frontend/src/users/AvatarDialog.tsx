import {useState, type FormEvent} from 'react'
import {request} from '../api'
import {randomAvatarSeed, similarAvatarSeeds} from './avatar'
import {ActionIcon} from '../components/ActionIcon'
import {Dialog} from '../components/Dialog'
import {ErrorFeedback, useErrorState, useNotifications} from '../components/ToastRegion'
import {UserAvatar} from './UserAvatar'

const choiceCount = 11

// New avatars drawn at random or, after the one picked so far, avatars that look like it.
function drawChoices(kept?: string): string[] {
  return kept ? [kept, ...similarAvatarSeeds(kept, choiceCount - 1)] : Array.from({length: choiceCount}, randomAvatarSeed)
}

interface Props {
  username: string
  avatar?: string
  csrfToken?: string
  onClose: () => void
  onSaved: (avatar: string) => void
}

// Lets a person pick an avatar among ones KubePhos draws at random, or keep the initial.
export function AvatarDialog({username, avatar = '', csrfToken, onClose, onSaved}: Props) {
  const [choices, setChoices] = useState(() => drawChoices(avatar || undefined))
  const [selected, setSelected] = useState(avatar)
  const [pending, setPending] = useState(false)
  const [error, setError] = useErrorState()
  const notifications = useNotifications()

  const save = async (event: FormEvent) => {
    event.preventDefault()
    setPending(true)
    setError('')
    try {
      const value = await request<{avatar: string}>('/account/avatar', {method: 'PUT', body: JSON.stringify({avatar: selected})}, csrfToken)
      onSaved(value.avatar)
      notifications?.notify('Avatar saved.', 'success')
      onClose()
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : 'Could not save the avatar.')
    } finally {
      setPending(false)
    }
  }

  const option = (seed: string, label: string) => <label key={seed || 'initial'} className="avatar-choice" title={label}>
    <input type="radio" name="avatar" value={seed} checked={selected === seed} onChange={() => setSelected(seed)} aria-label={label} />
    <UserAvatar username={username} avatar={seed} className="avatar avatar-large" />
  </label>

  return <Dialog open title="Avatar" onClose={onClose}>
    <form className="form-stack" onSubmit={save}>
      <p className="field-hint">Pick an avatar KubePhos drew at random for you, or keep your initial.</p>
      <ErrorFeedback message={error} />
      <div className="avatar-choices" role="radiogroup" aria-label="Avatars">
        {option('', 'Initial')}
        {choices.map((seed, index) => option(seed, seed === avatar ? 'Current avatar' : `Avatar ${index + 1}`))}
      </div>
      <div className="dialog-actions">
        <button type="button" className="button secondary avatar-shuffle" disabled={pending} onClick={() => setChoices(drawChoices(selected || undefined))}><ActionIcon name="refresh" />Show others</button>
        <button type="button" className="button secondary" onClick={onClose} disabled={pending}>Cancel</button>
        <button className="button primary" disabled={pending || selected === avatar}>{pending ? 'Saving…' : 'Save'}</button>
      </div>
    </form>
  </Dialog>
}
