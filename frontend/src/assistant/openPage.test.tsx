import {act, cleanup, fireEvent, render, screen, waitFor, within} from '@testing-library/react'
import {afterEach, beforeEach, expect, it, vi} from 'vitest'
import Assistant from './Assistant'
import {AskAngelo} from './AskAngelo'
import {linksTo, savedLinks, split} from './answerLinks'
import {findingsFor, pageQuestions, usePublishPage, type OpenPage} from './openPage'
import {request, requestResponse} from '../api'

vi.mock('../api', () => ({ApiError: class extends Error {constructor(public status: number) {super()}}, request: vi.fn(), requestResponse: vi.fn()}))
beforeEach(() => {window.location.hash = '#results/instance/exp_1'})
afterEach(() => {cleanup(); vi.resetAllMocks(); sessionStorage.clear(); localStorage.clear(); window.location.hash = ''})

const reveal = vi.fn()
const page: OpenPage = {
  context: {experiment: 'exp_1', run: 'trial_1', service: 'cartservice', from: 2100, to: 2700, findings: ['High P95']},
  several: false, services: ['cart', 'cartservice', 'frontend'], length: 3600, reveal
}
function Results({value = page}: {value?: OpenPage}) {
  usePublishPage(value)
  return <AskAngelo question="What happened in 35:00–45:00?" />
}
const says = (text: string) => vi.mocked(requestResponse).mockImplementation(async () => new Response(JSON.stringify({delta: text}) + '\n'))
const sent = () => JSON.parse(vi.mocked(requestResponse).mock.calls[0][1]!.body as string)

it('asks from the page, sending what is on show with the question', async () => {
  vi.mocked(request).mockResolvedValue({status: 'connected', model: 'qwen3-8b'})
  says('Slow at **35:00–45:00** in `cartservice`.')
  render(<><Results /><Assistant user="u1" /></>)
  fireEvent.click(await screen.findByRole('button', {name: 'Ask Angelo'}))
  const chat = await screen.findByRole('dialog', {name: 'Angelo'})
  const interval = await within(chat).findByRole('button', {name: '35:00–45:00'})
  expect(sent()).toEqual({messages: [{role: 'user', content: 'What happened in 35:00–45:00?'}], reasoning: false, page: page.context})

  // What the answer names leads to the charts, without leaving the page.
  fireEvent.click(interval)
  expect(window.location.hash).toBe('#results/instance/exp_1?from=2100&to=2700')
  expect(reveal).toHaveBeenLastCalledWith('timeline')
  fireEvent.click(within(chat).getByRole('button', {name: 'cartservice'}))
  expect(window.location.hash).toBe('#results/instance/exp_1?from=2100&to=2700&service=cartservice')
  expect(reveal).toHaveBeenLastCalledWith('pods')
})

it('goes back to the page an answer was about', async () => {
  vi.mocked(request).mockResolvedValue({status: 'connected', model: 'qwen3-8b'})
  says('See frontend.')
  render(<><Results /><Assistant user="u1" /></>)
  fireEvent.click(await screen.findByRole('button', {name: 'Ask Angelo'}))
  const link = await screen.findByRole('button', {name: 'frontend'})
  await act(async () => {window.location.hash = '#overview'})
  fireEvent.click(link)
  await waitFor(() => expect(window.location.hash).toBe('#results/instance/exp_1?service=frontend'))
})

it('does not offer Angelo to those who cannot chat with it', async () => {
  vi.mocked(request).mockResolvedValue({status: 'disabled'})
  render(<><Results /><Assistant user="u1" /></>)
  expect(await screen.findByRole('button', {name: 'Open Angelo'})).toBeInTheDocument()
  expect(screen.queryByRole('button', {name: 'Ask Angelo'})).not.toBeInTheDocument()
})

it('suggests questions about the open page', async () => {
  vi.mocked(request).mockResolvedValue({status: 'connected', model: 'qwen3-8b'})
  const {rerender} = render(<><Results /><Assistant user="u1" /></>)
  fireEvent.click(await screen.findByRole('button', {name: 'Open Angelo'}))
  expect(await screen.findByRole('button', {name: 'How did cartservice scale?'})).toBeInTheDocument()
  rerender(<><Assistant user="u1" /></>)
  expect(pageQuestions({...page, several: true, context: {}})[0]).toBe('How do these configurations differ?')
})

it('links moments, intervals and services, and nothing that only looks like them', () => {
  const links = {page: '#results/instance/exp_1', services: ['cart', 'cartservice'], length: 3600}
  const linked = (text: string) => split(text, links).filter(part => part.target).map(part => [part.text, part.target])
  expect(linked('At 12:30 cartservice slowed.')).toEqual([['12:30', {from: 630, to: 870}], ['cartservice', {service: 'cartservice'}]])
  expect(linked('From 0:30 on, then 50:00-1:00:00.')).toEqual([['0:30', {from: 0, to: 150}], ['50:00-1:00:00', {from: 3000, to: 3600}]])
  expect(linked('Created 2026-12-01 10:00 UTC, my-cart, carts, 99:00, 12:75, 45:00–35:00')).toEqual([])
  expect(linked('At 35:00–45:00: slow')).toEqual([['35:00–45:00', {from: 2100, to: 2700}]])
  expect(split('At 12:30.', links).map(part => part.text).join('')).toBe('At 12:30.')
})

it('trusts no address saved in the browser', () => {
  expect(savedLinks({page: '#results/instance/exp_1', services: ['a'], length: 5})).toBeDefined()
  for (const address of ['https://example.com', 'javascript:alert(1)', '#results/instance/exp_1?from=1', '#users']) expect(savedLinks({page: address, services: [], length: 5})).toBeUndefined()
  expect(savedLinks({page: '#results/instance/exp_1', services: [{}], length: 5})).toBeUndefined()
})

it('keeps the findings within what the server reads', () => {
  expect(findingsFor(['a', 'è'.repeat(1100), 'b'])).toEqual(['a'])
})

const about = (experiment: string | undefined, name: string) => ({about: {experiment, name, services: ['checkout'], seconds: 1800}})
const answers = (...lines: object[]) => vi.mocked(requestResponse).mockImplementation(async () => new Response(lines.map(line => JSON.stringify(line) + '\n').join('')))
async function ask(question: string) {
  fireEvent.change(await screen.findByRole('textbox'), {target: {value: question}})
  fireEvent.keyDown(screen.getByRole('textbox'), {key: 'Enter'})
}

it('leads to the experiment the answer is about, not to the one that is open', async () => {
  vi.mocked(request).mockResolvedValue({status: 'connected', model: 'qwen3-8b'})
  answers({tool: 'Reading'}, about('exp_2', 'Black Friday'), {delta: 'Slow at 12:00 in checkout.'})
  const {rerender} = render(<><Results /><Assistant user="u1" /></>)
  fireEvent.click(await screen.findByRole('button', {name: 'Ask Angelo'}))
  const link = await screen.findByRole('button', {name: '12:00'})
  expect(link).toHaveAttribute('title', 'Show in Black Friday')
  fireEvent.click(link)
  expect(window.location.hash).toBe('#results/instance/exp_2?from=600&to=840')
  // The charts come into view once that page has them, and only once.
  expect(reveal).not.toHaveBeenCalled()
  const other = {...page, context: {experiment: 'exp_2'}}
  rerender(<><Results value={{...other, length: undefined}} /><Assistant user="u1" /></>)
  expect(reveal).not.toHaveBeenCalled()
  rerender(<><Results value={other} /><Assistant user="u1" /></>)
  rerender(<><Results value={{...other}} /><Assistant user="u1" /></>)
  expect(reveal.mock.calls).toEqual([['timeline']])
})

it('links without a page open, also in the answers that follow', async () => {
  window.location.hash = '#overview'
  vi.mocked(request).mockResolvedValue({status: 'connected', model: 'qwen3-8b'})
  render(<Assistant user="u1" />)
  fireEvent.click(await screen.findByRole('button', {name: 'Open Angelo'}))
  answers(about('exp_2', 'Black Friday'), {delta: 'Slow at 12:00.'})
  await ask('What do you think of Black Friday?')
  expect(await screen.findByRole('button', {name: '12:00'})).toBeInTheDocument()
  answers({delta: 'Better from 20:00.'})
  await ask('And later?')
  fireEvent.click(await screen.findByRole('button', {name: '20:00'}))
  expect(window.location.hash).toBe('#results/instance/exp_2?from=1080&to=1320')
})

it('has no links when the answer is of several experiments, or of a comparison', () => {
  const here = {page: '#experiments/instance/exp_1', services: ['cart'], length: 60}
  const [one, two, comparison] = [about('exp_1', 'One').about, about('exp_2', 'Two').about, about(undefined, 'Both').about]
  expect(linksTo([one, one], here)).toBe(here)
  expect(linksTo([two], here)?.page).toBe('#results/instance/exp_2')
  expect(linksTo([{...two, experiment: 'a/b?c'}])?.page).toBe('#results/instance/a%2Fb%3Fc')
  for (const read of [[one, two], [comparison], [two, comparison], [{...two, seconds: 0}]]) expect(linksTo(read, here)).toBeUndefined()
})
