import type {ManagedResource, Session} from '../types'
import {BenchmarkPanel} from './BenchmarkPanel'
import './clusterPerformance.css'

// Shared performance measurements for ready clusters and standalone VMs.
export function ResourcePerformance({resource, session}: {resource: ManagedResource; session: Session}) {
  if (!['kubernetes-cluster', 'vm'].includes(resource.kind) || resource.status !== 'ready') return null
  return <section className="details-section cluster-performance" aria-label="Performance">
    {resource.kind === 'kubernetes-cluster' && <div className="details-heading"><strong>Performance</strong></div>}
    <div className="performance-grid">
      <BenchmarkPanel resourceId={resource.id} kind={resource.kind === 'vm' ? 'vm' : 'kubernetes-cluster'} session={session} />
    </div>
  </section>
}
