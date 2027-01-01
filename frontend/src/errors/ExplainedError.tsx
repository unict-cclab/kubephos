import {explainError} from './explainError'

// An error in plain words, with the original text one click away.
export function ExplainedError({message}: {message: string}) {
  const explanation = explainError(message)
  if (!explanation) return <p>{message}</p>
  return <div className="explained-error">
    <strong>{explanation.title}</strong>
    <p>{explanation.context} {explanation.hint}</p>
    <details onClick={event => event.stopPropagation()}><summary>Technical details</summary><pre>{message}</pre></details>
  </div>
}
