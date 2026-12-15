import type {ManagedResource, Session} from '../types'
import {BenchmarkPanel} from './BenchmarkPanel'
import './clusterPerformance.css'

// The performance of a ready cluster: how fast its nodes are. CapacityPanel, what room they
// have left, stays out of the page for now.
export function ClusterPerformance({resource, session}: {resource: ManagedResource; session: Session}) {
  if (resource.kind !== 'kubernetes-cluster' || resource.status !== 'ready') return null
  return <section className="details-section cluster-performance" aria-label="Performance">
    <div className="details-heading"><strong>Performance</strong></div>
    <div className="performance-grid">
      <BenchmarkPanel clusterId={resource.id} session={session} />
    </div>
  </section>
}
