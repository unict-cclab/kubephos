import type {ServiceResources} from '../types'
import {ReadoutTable} from './ReadoutTable'
import {serviceResourceFields} from './ServiceResourceEditor'

// The requests and limits that packageResources turns on.
export function RecommendedResources({resources}: {resources: Record<string, ServiceResources>}) {
  return <details className="advanced-fields recommended-resources wide" data-review-skip="true">
    <summary>Recommended values</summary>
    <ReadoutTable label="Recommended values" data={{headers: ['Service', 'CPU request', 'CPU limit', 'Memory request', 'Memory limit'], rows: Object.entries(resources).map(([id, values]) => [id, ...serviceResourceFields.map(field => values[field])])}} />
  </details>
}
