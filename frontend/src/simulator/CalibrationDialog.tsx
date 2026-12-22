import {useState} from 'react'
import {FormDialog} from './FormDialog'
import {NumberField} from './NumberField'
import {maxRPS, type Cluster, type Entry} from './model'

export interface CalibrationRequest {clusterId: string; applicationId: string; low: number; high: number; runs: number}

// A calibration is a real experiment: it starts only after the administrator agrees here.
export function CalibrationDialog({cluster, application, load, minutes, runsLimit, start, close}: {
  cluster: Cluster; application: Entry; load: [number, number]; minutes: number; runsLimit: number
  start: (calibration: CalibrationRequest) => Promise<boolean>; close: () => void
}) {
  const [low, setLow] = useState(load[0])
  const [high, setHigh] = useState(load[1])
  const [runs, setRuns] = useState(1)
  return <FormDialog title="Calibrate the simulator" action="Start the calibration" submit={() => start({clusterId: cluster.id, applicationId: application.id, low, high, runs})} close={close}>
    <p>A real run made for the simulator deploys <strong>{application.name}</strong> on <strong>{cluster.name}</strong> and loads it for {minutes} minutes{application.needsIstio && ', with Istio'}. It waits in the queue like any other run.</p>
    <div className="simulator-fields">
      <NumberField label="Lowest load (req/s)" value={low} min={1} max={high - 1} change={setLow} />
      <NumberField label="Highest load (req/s)" value={high} min={low + 1} max={maxRPS} change={setHigh} />
      <label>Runs<select value={runs} onChange={event => setRuns(Number(event.target.value))}>{Array.from({length: runsLimit}, (_, index) => <option key={index} value={index + 1}>{index + 1} ({(index + 1) * minutes} minutes)</option>)}</select></label>
    </div>
    <p className="field-hint">Cover the loads you want to simulate; more runs make it more precise. Afterwards, every experiment{application.needsIstio && ' with Istio'} on this cluster refines the calibration by itself.</p>
    {application.needsIstio && <p className="field-hint">Without Istio, the gRPC calls of {application.name} stay on the same pods and new ones get no requests: those runs are left out.</p>}
  </FormDialog>
}
