import {useState} from 'react'
import {FormDialog} from './FormDialog'
import {NumberField} from './NumberField'
import {maxRPS, type Cluster, type Entry} from './model'

export interface CalibrationRequest {clusterId: string; applicationId: string; low: number; high: number; runs: number}

// Asks before a real experiment takes the cluster to calibrate the simulator.
export function CalibrationDialog({cluster, applications, initial, load, minutes, runsLimit, start, close}: {
  cluster: Cluster; applications: Entry[]; initial: Entry; load: [number, number]; minutes: number; runsLimit: number
  start: (calibration: CalibrationRequest) => Promise<boolean>; close: () => void
}) {
  const [application, setApplication] = useState(initial)
  const [low, setLow] = useState(load[0])
  const [high, setHigh] = useState(load[1])
  const [runs, setRuns] = useState(runsLimit)
  return <FormDialog title="Calibrate the simulator" action="Start the calibration" submit={() => start({clusterId: cluster.id, applicationId: application.id, low, high, runs})} close={close}>
    <p>Each run deploys <strong>{application.name}</strong> on <strong>{cluster.name}</strong> and loads it for {minutes} minutes{application.needsIstio && ', with Istio'}. It waits in the queue like any other run.</p>
    <label>Application<select value={application.id} onChange={event => setApplication(applications.find(item => item.id === event.target.value)!)}>{applications.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}</select></label>
    <div className="simulator-fields">
      <NumberField label="Lowest load (req/s)" value={low} min={1} max={high - 1} change={setLow} />
      <NumberField label="Highest load (req/s)" value={high} min={low + 1} max={maxRPS} change={setHigh} />
      <label>Runs<select value={runs} onChange={event => setRuns(Number(event.target.value))}>{Array.from({length: runsLimit}, (_, index) => <option key={index} value={index + 1}>{index + 1} ({(index + 1) * minutes} minutes)</option>)}</select></label>
    </div>
    <p className="field-hint">Cover the loads you want to simulate. Each run gives the pods other CPU requests: the usual ones (100m where there are none), half, and one and a half times.{application.needsIstio && ` Runs of ${application.name} without Istio are left out: new pods would get no requests.`}</p>
  </FormDialog>
}
