import {useState} from 'react'
import {FormDialog} from './FormDialog'
import {HPAFields} from './HPAFields'
import type {HPASettings} from './model'

// Runs a simulation again against another HPA.
export function HPADialog({current, start, close}: {current: HPASettings; start: (hpa: HPASettings) => Promise<boolean>; close: () => void}) {
  const [hpa, setHPA] = useState(current)
  return <FormDialog title="Compare with another HPA" action="Run again" progress="Starting…" submit={() => start(hpa)} close={close}>
    <p>Same autoscalers, cluster and load. This result stays in the history.</p>
    <HPAFields hpa={hpa} change={setHPA} />
  </FormDialog>
}
