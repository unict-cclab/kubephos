import {requestResponse} from '../api'
import type {AnswerLinks, AnswerSource} from './answerLinks'
import type {PageContext} from './openPage'

// activity is what Angelo is looking up while it answers, until it writes again; links are
// the charts of the experiment the answer is about.
export interface Message {id: number; role: 'user' | 'assistant'; content: string; error?: string; activity?: string; links?: AnswerLinks}

let sequence = 0

// newMessageId tells the messages of the page apart.
export const newMessageId = () => ++sequence

// The latest turns are enough context for a local model and keep each request small.
const contextTurns = 20

export interface AnswerEvents {piece: (text: string) => void; tool: (activity: string) => void; about: (source: AnswerSource) => void}

// streamAnswer sends the conversation and reports Angelo's answer as the server streams it,
// one JSON object per line: {"delta": …} for each piece of text, {"tool": …} when Angelo
// looks something up in KubePhos, {"about": …} for the results it read, {"error": …} when the answer cannot be completed. With
// reasoning, Angelo thinks before it answers. Earlier answers go back without their
// thinking, which the model does not need and which would fill its context. page is the page
// of results that is open, if any, so that "why is it slow here?" makes sense.
export async function streamAnswer(conversation: Message[], reasoning: boolean, page: PageContext | undefined, csrfToken: string | undefined, signal: AbortSignal, on: AnswerEvents): Promise<void> {
  const messages = conversation.filter(message => !message.error)
    .map(({role, content}) => ({role, content: role === 'assistant' ? visibleAnswer(content).text : content.trim()}))
    .filter(message => message.content).slice(-contextTurns)
  const response = await requestResponse('/assistant/chat', {method: 'POST', body: JSON.stringify({messages, reasoning, page})}, csrfToken, signal)
  const reader = response.body?.getReader()
  if (!reader) throw new Error('KubePhos returned an incomplete answer. Try again.')
  const decoder = new TextDecoder()
  const handle = (line: string) => {
    if (!line.trim()) return
    const event = JSON.parse(line) as {delta?: string; tool?: string; about?: AnswerSource; error?: string}
    if (event.error) throw new Error(event.error)
    if (event.delta) on.piece(event.delta)
    if (event.tool) on.tool(event.tool)
    if (event.about) on.about(event.about)
  }
  let buffer = ''
  for (;;) {
    const {value, done} = await reader.read()
    if (done) break
    const lines = (buffer + decoder.decode(value, {stream: true})).split('\n')
    buffer = lines.pop() ?? ''
    lines.forEach(handle)
  }
  handle(buffer + decoder.decode())
}

// Reasoning models such as Qwen 3 and DeepSeek R1 may first think aloud between <think>
// tags. The answer is the text around them; while a <think> is still open, the model is
// "thinking". reasoning is what it thought, for whoever wants to read it.
export function visibleAnswer(content: string): {text: string; thinking: boolean; reasoning: string} {
  const thoughts: string[] = []
  const text = content.replace(/<think>([\s\S]*?)<\/think>/g, (_, thought: string) => {thoughts.push(thought.trim()); return ''})
  const open = text.indexOf('<think>')
  if (open >= 0) thoughts.push(text.slice(open + '<think>'.length).trim())
  return {text: (open < 0 ? text : text.slice(0, open)).trim(), thinking: open >= 0, reasoning: thoughts.filter(Boolean).join('\n\n')}
}
