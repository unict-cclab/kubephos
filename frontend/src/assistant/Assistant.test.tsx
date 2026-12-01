import {fireEvent, render, screen, within} from '@testing-library/react'
import {expect, it} from 'vitest'
import Assistant from './Assistant'

const open = () => {
  fireEvent.click(screen.getByRole('button', {name: 'Open Angelo'}))
  return screen.getByRole('dialog', {name: 'Angelo'})
}

it('opens a chat that greets but accepts no questions until Angelo is ready', () => {
  render(<Assistant />)
  const chat = open()
  expect(within(chat).getByText(/I’m Angelo, the KubePhos assistant/)).toBeInTheDocument()
  expect(within(chat).getAllByText('Coming next').length).toBeGreaterThan(0)
  expect(within(chat).getByRole('textbox', {name: 'Message Angelo'})).toBeDisabled()
  expect(within(chat).getByRole('button', {name: 'Send'})).toBeDisabled()
  expect(within(chat).getByRole('button', {name: 'Close Angelo'})).toHaveFocus()
})

it('takes the place of the launcher and gives it back on Esc or close', () => {
  render(<Assistant />)
  open()
  expect(screen.queryByRole('button', {name: 'Open Angelo'})).not.toBeInTheDocument()
  fireEvent.keyDown(document, {key: 'Escape'})
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Open Angelo'})).toHaveFocus()
  fireEvent.click(within(open()).getByRole('button', {name: 'Close Angelo'}))
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Open Angelo'})).toHaveFocus()
})
