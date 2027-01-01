import {render, screen} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import {expect, it} from 'vitest'
import {ExplainedError} from './ExplainedError'

it('shows the explanation first and keeps the original text one click away', async () => {
  const message = 'kubectl get nodes: exit status 1: dial tcp 10.0.0.5:6443: i/o timeout'
  render(<ExplainedError message={message} />)
  expect(screen.getByText('The cluster (10.0.0.5) does not answer')).toBeVisible()
  expect(screen.getByText(message)).not.toBeVisible()
  await userEvent.click(screen.getByText('Technical details'))
  expect(screen.getByText(message)).toBeVisible()
})

it('shows a clear message as it is', () => {
  render(<ExplainedError message="scheduled time cannot be in the past" />)
  expect(screen.getByText('scheduled time cannot be in the past')).toBeVisible()
  expect(screen.queryByText('Technical details')).toBeNull()
})
