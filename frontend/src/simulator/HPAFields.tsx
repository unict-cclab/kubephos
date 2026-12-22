import {NumberField} from './NumberField'
import type {HPASettings} from './model'

export function HPAFields({hpa, change}: {hpa: HPASettings; change: (hpa: HPASettings) => void}) {
  return <div className="simulator-fields">
    <NumberField label="CPU target (%)" value={hpa.cpuUtilization} min={1} max={500} change={cpuUtilization => change({...hpa, cpuUtilization})} />
    <NumberField label="Min replicas" value={hpa.minReplicas} min={1} max={hpa.maxReplicas} change={minReplicas => change({...hpa, minReplicas})} />
    <NumberField label="Max replicas" value={hpa.maxReplicas} min={hpa.minReplicas} max={1000} change={maxReplicas => change({...hpa, maxReplicas})} />
  </div>
}
