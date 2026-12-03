import {requestResponse} from '../api'

// activity is what Angelo is looking up while it answers, until it writes again.
export interface Message {id: number; role: 'user' | 'assistant'; content: string; error?: string; activity?: string}

let sequence = 0

// newMessageId tells the messages of the page apart.
export const newMessageId = () => ++sequence

// The latest turns are enough context for a local model and keep each request small.
const contextTurns = 20

export interface AnswerEvents {piece: (text: string) => void; tool: (activity: string) => void}

// streamAnswer sends the conversation and reports Angelo's answer as the server streams it,
// one JSON object per line: {"delta": …} for each piece of text, {"tool": …} when Angelo
// looks something up in KubePhos, {"error": …} when the answer cannot be completed.
export async function streamAnswer(conversation: Message[], csrfToken: string | undefined, signal: AbortSignal, on: AnswerEvents): Promise<void> {
  const messages = conversation.filter(message => !message.error && message.content.trim()).slice(-contextTurns).map(({role, content}) => ({role, content}))
  const response = await requestResponse('/assistant/chat', {method: 'POST', body: JSON.stringify({messages})}, csrfToken, signal)
  const reader = response.body?.getReader()
  if (!reader) throw new Error('KubePhos returned an incomplete answer. Try again.')
  const decoder = new TextDecoder()
  const handle = (line: string) => {
    if (!line.trim()) return
    const event = JSON.parse(line) as {delta?: string; tool?: string; error?: string}
    if (event.error) throw new Error(event.error)
    if (event.delta) on.piece(event.delta)
    if (event.tool) on.tool(event.tool)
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
// tags. The reasoning is hidden; while it is still open, the answer is "thinking".
export function visibleAnswer(content: string): {text: string; thinking: boolean} {
  const text = content.replace(/<think>[\s\S]*?<\/think>/g, '')
  const open = text.indexOf('<think>')
  return open < 0 ? {text: text.trim(), thinking: false} : {text: text.slice(0, open).trim(), thinking: true}
}
