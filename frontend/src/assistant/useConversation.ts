import {useCallback, useEffect, useRef, useState} from 'react'
import {newMessageId, streamAnswer, visibleAnswer, type Message} from './conversation'
import {loadConversation, loadReasoning, saveConversation, saveReasoning} from './storage'

export interface Conversation {
  messages: Message[]
  answering: boolean
  reasoning: boolean
  setReasoning: (on: boolean) => void
  ask: (question: string) => void
  retry: () => void
  stop: () => void
  clear: () => void
}

// useConversation holds the conversation with Angelo and the answer being written. It lives
// with the launcher, not the window, so closing the window does not stop an answer: it is
// there, finished or still being written, when the window opens again. The conversation is
// saved in the tab for its user, so a reload keeps it; leaving KubePhos stops the answer.
// Whether Angelo reasons before answering is the browser's preference.
export function useConversation(user: string, csrfToken: string | undefined, failure: string): Conversation {
  const [messages, setMessages] = useState<Message[]>(() => loadConversation(user))
  const [answering, setAnswering] = useState(false)
  const [reasoning, setReasoning] = useState(loadReasoning)
  const abort = useRef<AbortController | null>(null)
  useEffect(() => saveConversation(user, messages), [user, messages])
  useEffect(() => saveReasoning(reasoning), [reasoning])
  useEffect(() => () => abort.current?.abort(), [])

  const answer = useCallback(async (history: Message[], question: string) => {
    const text = question.trim()
    if (!text || abort.current) return
    const reply: Message = {id: newMessageId(), role: 'assistant', content: ''}
    const conversation: Message[] = [...history, {id: newMessageId(), role: 'user', content: text}]
    const update = (change: (message: Message) => Message) => setMessages(current => current.map(message => message.id === reply.id ? change(message) : message))
    setMessages([...conversation, reply])
    setAnswering(true)
    const controller = new AbortController()
    abort.current = controller
    try {
      await streamAnswer(conversation, reasoning, csrfToken, controller.signal, {
        piece: text => update(message => ({...message, content: message.content + text, activity: undefined})),
        tool: activity => update(message => ({...message, activity})),
      })
    } catch (cause) {
      if (!controller.signal.aborted) update(message => ({...message, error: cause instanceof Error ? cause.message : failure}))
    } finally {
      abort.current = null
      setAnswering(false)
      // A stopped answer keeps what was written; one stopped before any visible word goes away.
      setMessages(current => current.flatMap(message => message.id !== reply.id ? [message]
        : controller.signal.aborted && !visibleAnswer(message.content).text ? [] : [{...message, activity: undefined}]))
    }
  }, [csrfToken, failure, reasoning])

  return {
    messages,
    answering,
    reasoning,
    setReasoning,
    ask: question => void answer(messages, question),
    retry: () => {
      const index = messages.map(message => message.role).lastIndexOf('user')
      if (index >= 0) void answer(messages.slice(0, index), messages[index].content)
    },
    stop: () => abort.current?.abort(),
    clear: () => {if (!abort.current) setMessages([])},
  }
}
