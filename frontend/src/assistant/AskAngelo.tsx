import {useAngelo} from './openPage'

// Asks Angelo about what it sits next to. It shows only to those who can chat with Angelo.
export function AskAngelo({question}: {question: string}) {
  const angelo = useAngelo()
  if (!angelo) return null
  return <button type="button" className="link-button ask-angelo" title={question} disabled={angelo.busy} onClick={() => angelo.ask(question)}>Ask Angelo</button>
}
