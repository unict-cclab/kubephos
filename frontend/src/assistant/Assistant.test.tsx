import {act, cleanup, fireEvent, render, screen, waitFor, within} from '@testing-library/react'
import {afterEach, expect, it, vi} from 'vitest'
import Assistant from './Assistant'
import {ApiError, request, requestResponse} from '../api'
vi.mock('../api', () => ({ApiError: class extends Error {constructor(public status: number) {super()}}, request: vi.fn(), requestResponse: vi.fn()}))
// Unmount first: pending persistence effects must not refill storage after it is cleared.
afterEach(() => {cleanup(); vi.resetAllMocks(); sessionStorage.clear(); localStorage.clear()})

const connected = {status: 'connected', model: 'qwen3-8b'}
// The launcher shows once KubePhos tells that Angelo may chat with this user.
const open = async () => {
  fireEvent.click(await screen.findByRole('button', {name: 'Open Angelo'}))
  return screen.getByRole('dialog', {name: 'Angelo'})
}
// A streamed answer, one JSON line per piece, as the server sends it.
const answer = (...lines: object[]) => new Response(lines.map(line => JSON.stringify(line)).join('\n') + '\n')

it('reasons when asked to, shows the reasoning folded, and leaves it out of the next question', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  vi.mocked(requestResponse).mockImplementation(async () => answer({delta: '<think>The user asks'}, {delta: ' about autoscalers.</think>'}, {delta: 'Use **Comparisons**.'}))
  render(<Assistant user="u1" />)
  const chat = await open()
  const toggle = await within(chat).findByRole('button', {name: 'Reasoning'})
  expect(toggle).toHaveAttribute('aria-pressed', 'false')
  fireEvent.click(toggle)
  expect(toggle).toHaveAttribute('aria-pressed', 'true')
  expect(localStorage.getItem('kubephos.angelo.reasoning')).toBe('on')
  fireEvent.click(within(chat).getByRole('button', {name: 'How do I compare two autoscalers?'}))
  expect(await within(chat).findByText('Comparisons')).toHaveProperty('tagName', 'STRONG')
  expect(within(chat).getByText('Reasoning', {selector: 'summary'})).toBeInTheDocument()
  expect(within(chat).getByText('The user asks about autoscalers.')).not.toBeVisible()
  const input = within(chat).getByRole('textbox', {name: 'Message Angelo'})
  fireEvent.change(input, {target: {value: 'Thanks'}})
  fireEvent.keyDown(input, {key: 'Enter'})
  await waitFor(() => expect(within(chat).getAllByText('Comparisons')).toHaveLength(2))
  expect(JSON.parse(vi.mocked(requestResponse).mock.calls[1][1]!.body as string)).toEqual({messages: [{role: 'user', content: 'How do I compare two autoscalers?'}, {role: 'assistant', content: 'Use **Comparisons**.'}, {role: 'user', content: 'Thanks'}], reasoning: true})
})

it('streams Angelo’s answer and keeps the conversation when the window closes', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  vi.mocked(requestResponse).mockResolvedValue(answer({delta: 'KubePhos runs '}, {delta: '**performance** experiments.'}))
  render(<Assistant user="u1" csrfToken="csrf" />)
  const chat = await open()
  expect(await within(chat).findByText('Online · qwen3-8b')).toBeInTheDocument()
  const input = within(chat).getByRole('textbox', {name: 'Message Angelo'})
  await waitFor(() => expect(input).toHaveFocus())
  fireEvent.change(input, {target: {value: 'What is KubePhos?'}})
  fireEvent.keyDown(input, {key: 'Enter'})
  expect(await within(chat).findByText('performance')).toHaveProperty('tagName', 'STRONG')
  expect(requestResponse).toHaveBeenCalledWith('/assistant/chat', {method: 'POST', body: JSON.stringify({messages: [{role: 'user', content: 'What is KubePhos?'}], reasoning: false})}, 'csrf', expect.any(AbortSignal))
  expect(input).toHaveValue('')
  // Everyone can tell that Angelo is an AI.
  expect(within(chat).getByText('AI', {selector: '.assistant-title em'})).toBeInTheDocument()
  expect(within(chat).getByText(/I’m Angelo, the AI assistant of KubePhos/)).toBeInTheDocument()
  expect(within(chat).getByText('Angelo is an AI running qwen3-8b on its AI server. It can make mistakes: check important answers.')).toBeInTheDocument()
  fireEvent.keyDown(screen.getByRole('dialog', {name: 'Angelo'}), {key: 'Escape'})
  expect(await within(await open()).findByText('What is KubePhos?')).toBeInTheDocument()
})

it('keeps the conversation through a reload of the tab, for its user only', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  vi.mocked(requestResponse).mockResolvedValue(answer({delta: 'It runs experiments.'}))
  const first = render(<Assistant user="u1" />)
  fireEvent.click(await within(await open()).findByRole('button', {name: 'What can KubePhos do?'}))
  await screen.findByText('It runs experiments.')
  first.unmount()

  const reloaded = render(<Assistant user="u1" />)
  const chat = await open()
  expect(await within(chat).findByText('It runs experiments.')).toBeInTheDocument()
  expect(within(chat).getByText('What can KubePhos do?', {selector: '.assistant-message p'})).toBeInTheDocument()
  reloaded.unmount()

  render(<Assistant user="u2" />)
  expect(await within(await open()).findByRole('button', {name: 'What can KubePhos do?'})).toBeInTheDocument()
  expect(screen.queryByText('It runs experiments.')).not.toBeInTheDocument()
  expect(sessionStorage.length).toBe(0)
})

it('sends the earlier turns, starts over on request, and offers suggestions', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  vi.mocked(requestResponse).mockResolvedValueOnce(answer({delta: 'First answer'})).mockResolvedValueOnce(answer({delta: 'Second answer'}))
  render(<Assistant user="u1" />)
  const chat = await open()
  fireEvent.click(await within(chat).findByRole('button', {name: 'What can KubePhos do?'}))
  await within(chat).findByText('First answer')
  expect(within(chat).queryByLabelText('Suggested questions')).not.toBeInTheDocument()
  const input = within(chat).getByRole('textbox', {name: 'Message Angelo'})
  fireEvent.change(input, {target: {value: 'And then?'}})
  fireEvent.click(within(chat).getByRole('button', {name: 'Send'}))
  await within(chat).findByText('Second answer')
  expect(JSON.parse(vi.mocked(requestResponse).mock.calls[1][1]!.body as string).messages).toEqual([{role: 'user', content: 'What can KubePhos do?'}, {role: 'assistant', content: 'First answer'}, {role: 'user', content: 'And then?'}])
  fireEvent.click(within(chat).getByRole('button', {name: 'New conversation'}))
  expect(within(chat).queryByText('First answer')).not.toBeInTheDocument()
  expect(within(chat).getByLabelText('Suggested questions')).toBeInTheDocument()
})

it('explains a failed answer and tries again', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  vi.mocked(requestResponse).mockResolvedValueOnce(answer({error: 'The model took too long to answer.'})).mockResolvedValueOnce(answer({delta: 'Here it is.'}))
  render(<Assistant user="u1" />)
  const chat = await open()
  fireEvent.click(await within(chat).findByRole('button', {name: 'What can KubePhos do?'}))
  expect(await within(chat).findByRole('alert')).toHaveTextContent('The model took too long to answer.')
  fireEvent.click(within(chat).getByRole('button', {name: 'Try again'}))
  await within(chat).findByText('Here it is.')
  expect(within(chat).queryByRole('alert')).not.toBeInTheDocument()
  expect(within(chat).getAllByText('What can KubePhos do?', {selector: '.assistant-message p'})).toHaveLength(1)
})

it('stops an answer, and hides a reasoning model’s thinking', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  let signal: AbortSignal | undefined
  vi.mocked(requestResponse).mockImplementation(async (_path, _options, _csrf, abort) => {
    signal = abort
    const encoder = new TextEncoder()
    return new Response(new ReadableStream({start(controller) {
      controller.enqueue(encoder.encode('{"delta":"<think>Let me see"}\n'))
      abort?.addEventListener('abort', () => controller.error(new DOMException('Aborted', 'AbortError')))
    }}))
  })
  render(<Assistant user="u1" />)
  const chat = await open()
  fireEvent.click(await within(chat).findByRole('button', {name: 'What can KubePhos do?'}))
  expect(await within(chat).findByLabelText('Thinking')).toBeInTheDocument()
  expect(within(chat).queryByText(/Let me see/)).not.toBeInTheDocument()
  await act(async () => fireEvent.click(within(chat).getByRole('button', {name: 'Stop answer'})))
  expect(signal?.aborted).toBe(true)
  await waitFor(() => expect(within(chat).getByRole('button', {name: 'Send'})).toBeInTheDocument())
})

it('shows what Angelo is looking up until it writes again', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  const encoder = new TextEncoder()
  let stream!: ReadableStreamDefaultController<Uint8Array>
  vi.mocked(requestResponse).mockResolvedValue(new Response(new ReadableStream({start(controller) {stream = controller}})))
  render(<Assistant user="u1" />)
  const chat = await open()
  fireEvent.click(await within(chat).findByRole('button', {name: 'Analyse my latest experiment'}))
  await waitFor(() => expect(stream).toBeDefined())
  await act(async () => stream.enqueue(encoder.encode('{"tool":"Looking at your experiments"}\n')))
  expect(await within(chat).findByRole('status', {name: 'Looking at your experiments'})).toHaveTextContent('Looking at your experiments')
  await act(async () => {stream.enqueue(encoder.encode('{"delta":"Your latest experiment ran **3** times."}\n')); stream.close()})
  expect(await within(chat).findByText('3')).toHaveProperty('tagName', 'STRONG')
  expect(within(chat).queryByText('Looking at your experiments')).not.toBeInTheDocument()
})

it('goes on answering while the window is closed', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  const encoder = new TextEncoder()
  let signal: AbortSignal | undefined
  let stream!: ReadableStreamDefaultController<Uint8Array>
  vi.mocked(requestResponse).mockImplementation(async (_path, _options, _csrf, abort) => {
    signal = abort
    return new Response(new ReadableStream({start(controller) {stream = controller}}))
  })
  render(<Assistant user="u1" />)
  fireEvent.click(await within(await open()).findByRole('button', {name: 'What can KubePhos do?'}))
  await waitFor(() => expect(stream).toBeDefined())
  await act(async () => stream.enqueue(encoder.encode('{"delta":"<think>Let me see"}\n')))
  fireEvent.keyDown(screen.getByRole('dialog', {name: 'Angelo'}), {key: 'Escape'})
  expect(screen.getByRole('button', {name: 'Open Angelo, still answering'})).toHaveAttribute('data-answering')
  await act(async () => {stream.enqueue(encoder.encode('{"delta":"</think>It runs **experiments**."}\n')); stream.close()})
  expect(signal?.aborted).toBe(false)
  const chat = await open()
  expect(await within(chat).findByText('experiments')).toHaveProperty('tagName', 'STRONG')
  expect(within(chat).getByRole('button', {name: 'Send'})).toBeInTheDocument()
})

it('leads an administrator to connect a service', async () => {
  vi.mocked(request).mockResolvedValue({status: 'disconnected'})
  const connect = vi.fn()
  render(<Assistant user="u1" connect={connect} />)
  const chat = await open()
  expect(await within(chat).findByText('Connect Angelo to an AI model')).toBeInTheDocument()
  expect(within(chat).getByRole('textbox', {name: 'Message Angelo'})).toBeDisabled()
  fireEvent.click(within(chat).getByRole('button', {name: 'Set up Angelo'}))
  expect(connect).toHaveBeenCalled()
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})

it('tells other users to ask an administrator', async () => {
  vi.mocked(request).mockResolvedValue({status: 'disabled'})
  render(<Assistant user="u1" />)
  const chat = await open()
  expect(await within(chat).findByText('Angelo is turned off')).toBeInTheDocument()
  expect(within(chat).getByText('Ask an administrator to turn it on.')).toBeInTheDocument()
  expect(within(chat).queryByRole('button', {name: /Connect|Open settings/})).not.toBeInTheDocument()
})

it('tells everyone that Angelo is getting ready while its AI server is prepared', async () => {
  vi.mocked(request).mockResolvedValue({status: 'preparing', model: 'qwen3-8b'})
  render(<Assistant user="u1" />)
  const chat = await open()
  expect(await within(chat).findByText('Angelo is getting ready')).toBeInTheDocument()
  expect(within(chat).getByText('Getting ready')).toBeInTheDocument()
  expect(within(chat).getByText('Check back in a little while.')).toBeInTheDocument()
  expect(within(chat).getByRole('textbox', {name: 'Message Angelo'})).toBeDisabled()
})

it('stays hidden from someone the administrators did not let chat with Angelo', async () => {
  vi.mocked(request).mockRejectedValue(new ApiError(403, {}))
  render(<Assistant user="u1" />)
  await act(async () => {})
  expect(request).toHaveBeenCalledWith('/assistant', {}, undefined, expect.any(AbortSignal))
  expect(screen.queryByRole('button', {name: 'Open Angelo'})).not.toBeInTheDocument()
})

it('stays hidden from users until an administrator sets Angelo up', async () => {
  vi.mocked(request).mockResolvedValue({status: 'disconnected'})
  render(<Assistant user="u1" />)
  await act(async () => {})
  expect(request).toHaveBeenCalledWith('/assistant', {}, undefined, expect.any(AbortSignal))
  expect(screen.queryByRole('button', {name: 'Open Angelo'})).not.toBeInTheDocument()
})

it('shows when KubePhos cannot tell whether Angelo can answer', async () => {
  vi.mocked(request).mockRejectedValue(new ApiError(500, {}))
  render(<Assistant user="u1" />)
  expect(await within(await open()).findByText('Status unavailable')).toBeInTheDocument()
})

it('takes the place of the launcher and gives it back on Esc or close', async () => {
  vi.mocked(request).mockResolvedValue({status: 'disabled'})
  render(<Assistant user="u1" />)
  await open()
  expect(screen.queryByRole('button', {name: 'Open Angelo'})).not.toBeInTheDocument()
  fireEvent.keyDown(screen.getByRole('dialog', {name: 'Angelo'}), {key: 'Escape'})
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  expect(screen.getByRole('button', {name: 'Open Angelo'})).toHaveFocus()
  fireEvent.click(within(await open()).getByRole('button', {name: 'Close Angelo'}))
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  await screen.findByRole('button', {name: 'Open Angelo'})
})

it('docks beside the page, which makes room for it, and stays open while the page is used', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  render(<><input aria-label="Page field" /><Assistant user="u1" /></>)
  const chat = await open()
  const dock = within(chat).getByRole('button', {name: 'Dock beside the page'})
  fireEvent.click(dock)
  expect(dock).toHaveAttribute('aria-pressed', 'true')
  expect(document.documentElement.dataset.assistant).toBe('docked')
  expect(localStorage.getItem('kubephos.angelo.docked')).toBe('on')
  // Esc in the page belongs to the page.
  fireEvent.keyDown(screen.getByRole('textbox', {name: 'Page field'}), {key: 'Escape'})
  expect(screen.getByRole('dialog', {name: 'Angelo'})).toBeInTheDocument()
  fireEvent.click(within(chat).getByRole('button', {name: 'Close Angelo'}))
  expect(document.documentElement.dataset.assistant).toBeUndefined()
  // Docked it opens again, until it floats once more.
  fireEvent.click(within(await open()).getByRole('button', {name: 'Dock beside the page'}))
  expect(document.documentElement.dataset.assistant).toBeUndefined()
  expect(localStorage.getItem('kubephos.angelo.docked')).toBe('off')
})

it('lets the docked window be made wider or narrower, and remembers it', async () => {
  vi.mocked(request).mockResolvedValue(connected)
  localStorage.setItem('kubephos.angelo.docked', 'on')
  // As the page's CSS would: the width asked for, or the usual 400 pixels.
  const root = document.documentElement
  const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(() => ({width: parseInt(root.style.getPropertyValue('--assistant-width')) || 400, right: 1000}) as DOMRect)
  render(<Assistant user="u1" />)
  const edge = within(await open()).getByRole('separator', {name: 'Resize the window'})
  expect(edge).toHaveAttribute('aria-valuenow', '400')
  fireEvent.keyDown(edge, {key: 'ArrowLeft'})
  expect(root.style.getPropertyValue('--assistant-width')).toBe('432px')
  expect(edge).toHaveAttribute('aria-valuenow', '432')
  expect(localStorage.getItem('kubephos.angelo.width')).toBe('432')
  fireEvent.click(screen.getByRole('button', {name: 'Close Angelo'}))
  expect(root.style.getPropertyValue('--assistant-width')).toBe('')
  const reopened = within(await open()).getByRole('separator', {name: 'Resize the window'})
  expect(root.style.getPropertyValue('--assistant-width')).toBe('432px')
  fireEvent.doubleClick(reopened)
  expect(root.style.getPropertyValue('--assistant-width')).toBe('')
  expect(localStorage.getItem('kubephos.angelo.width')).toBeNull()
  rect.mockRestore()
})
