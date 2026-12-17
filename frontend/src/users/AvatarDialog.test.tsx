import {fireEvent, render, screen, waitFor} from '@testing-library/react'
import {afterEach, expect, it, vi} from 'vitest'
import {request} from '../api'
import {avatarDesign} from './avatar'
import {AvatarDialog} from './AvatarDialog'
import {UserAvatar} from './UserAvatar'
vi.mock('../api', () => ({request: vi.fn()}))
afterEach(() => vi.resetAllMocks())

it('shows the initial until an avatar is picked', () => {
  const {container, rerender} = render(<UserAvatar username="fabio" />)
  expect(container).toHaveTextContent('f')
  expect(container.querySelector('svg')).toBeNull()
  rerender(<UserAvatar username="fabio" avatar="0123456789abcdef" />)
  expect(container).not.toHaveTextContent('f')
  expect(container.querySelector('svg')).not.toBeNull()
})

it('saves an avatar drawn at random and shows others on request', async () => {
  vi.mocked(request).mockImplementation(async (_path, options) => JSON.parse(String(options?.body)))
  const saved = vi.fn(), closed = vi.fn()
  render(<AvatarDialog username="fabio" csrfToken="csrf" onClose={closed} onSaved={saved} />)
  expect(screen.getByRole('radio', {name: 'Initial'})).toBeChecked()
  expect(screen.getByRole('button', {name: 'Save'})).toBeDisabled()
  const first = screen.getByRole('radio', {name: 'Avatar 1'}) as HTMLInputElement
  fireEvent.click(first)
  const seed = first.value
  expect(seed).toMatch(/^[0-9a-f]{16}$/)
  fireEvent.click(screen.getByRole('button', {name: 'Show others'}))
  expect((screen.getByRole('radio', {name: 'Avatar 1'}) as HTMLInputElement).value).toBe(seed)
  expect(screen.getByRole('radio', {name: 'Avatar 1'})).toBeChecked()
  expect((screen.getByRole('radio', {name: 'Avatar 2'}) as HTMLInputElement).value).not.toBe(seed)
  // The others share the skin, the hair color and the hairstyle of the picked one.
  const look = (value: string) => JSON.stringify(avatarDesign(value).pixels.filter(({x, y}) => y < 3 || (x === 6 && y === 7)).sort((a, b) => a.y - b.y || a.x - b.x))
  for (const radio of screen.getAllByRole('radio').slice(2) as HTMLInputElement[]) expect(look(radio.value)).toBe(look(seed))
  fireEvent.click(screen.getByRole('button', {name: 'Save'}))
  await waitFor(() => expect(saved).toHaveBeenCalledWith(seed))
  expect(request).toHaveBeenCalledWith('/account/avatar', {method: 'PUT', body: JSON.stringify({avatar: seed})}, 'csrf')
  expect(closed).toHaveBeenCalled()
})

it('brings back the initial', async () => {
  vi.mocked(request).mockResolvedValue({avatar: ''})
  const saved = vi.fn()
  render(<AvatarDialog username="fabio" avatar="0123456789abcdef" csrfToken="csrf" onClose={vi.fn()} onSaved={saved} />)
  expect(screen.getByRole('radio', {name: 'Current avatar'})).toBeChecked()
  fireEvent.click(screen.getByRole('radio', {name: 'Initial'}))
  fireEvent.click(screen.getByRole('button', {name: 'Save'}))
  await waitFor(() => expect(saved).toHaveBeenCalledWith(''))
})

it('keeps the dialog open with the reason when saving fails', async () => {
  vi.mocked(request).mockRejectedValue(new Error('Could not save the avatar.'))
  const closed = vi.fn()
  render(<AvatarDialog username="fabio" csrfToken="csrf" onClose={closed} onSaved={vi.fn()} />)
  fireEvent.click(screen.getByRole('radio', {name: 'Avatar 3'}))
  fireEvent.click(screen.getByRole('button', {name: 'Save'}))
  expect(await screen.findByText('Could not save the avatar.')).toBeVisible()
  expect(closed).not.toHaveBeenCalled()
})
