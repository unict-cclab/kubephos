import {useState, type FormEvent} from 'react'
import {Dialog} from '../components/Dialog'
import {NumberField} from './NumberField'
import {describeHPA, maxRPS, type Cluster, type Entry, type HPASettings} from './model'

export interface CalibrationRequest {clusterId: string; applicationId: string; low: number; high: number; hpa: HPASettings}

// A calibration is a real experiment: it starts only after the administrator agrees here.
export function CalibrationDialog({cluster, application, load, hpa, minutes, start, close}: {
  cluster: Cluster; application: Entry; load: [number, number]; hpa: HPASettings; minutes: number
  start: (calibration: CalibrationRequest) => Promise<boolean>; close: () => void
}) {
  const [low, setLow] = useState(load[0])
  const [high, setHigh] = useState(load[1])
  const [pending, setPending] = useState(false)
  const submit = async (event: FormEvent) => {
    event.preventDefault()
    setPending(true)
    if (await start({clusterId: cluster.id, applicationId: application.id, low, high, hpa})) close()
    else setPending(false)
  }
  return <Dialog open title="Calibrate the simulator" onClose={close} footer={<>
    <button type="button" className="button secondary" onClick={close}>Cancel</button>
    <button className="button primary" form="simulator-calibration" disabled={pending}>{pending ? 'Starting…' : 'Start the experiment'}</button>
  </>}>
    <form id="simulator-calibration" className="simulator-calibration" onSubmit={event => void submit(event)}>
      <p>A real experiment deploys <strong>{application.name}</strong> on <strong>{cluster.name}</strong> and loads it for {minutes} minutes, with an {describeHPA(hpa)}. It uses the cluster like any other run, and waits in the same queue.</p>
      <div className="simulator-fields">
        <NumberField label="Lowest load (req/s)" value={low} min={1} max={high - 1} change={setLow} />
        <NumberField label="Highest load (req/s)" value={high} min={low + 1} max={maxRPS} change={setHigh} />
      </div>
      <p className="field-hint">Cover the loads you want to simulate. When the experiment ends, the simulator calibrates itself.</p>
    </form>
  </Dialog>
}
