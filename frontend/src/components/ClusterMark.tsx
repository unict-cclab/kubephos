import './ClusterMark.css'

// The KubePhos cluster mark: a tile in the brand color, like the sidebar "K", holding
// three nodes grouped inside the boundary of their cluster.
export function ClusterMark() {
  return <span className="cluster-mark" aria-hidden="true">
    <svg viewBox="0 0 24 24" role="presentation">
      <circle cx="12" cy="12" r="9.2" strokeDasharray="2.2 2.6" />
      <circle className="cluster-mark-node" cx="12" cy="7.4" r="2.6" />
      <circle className="cluster-mark-node" cx="7.9" cy="14.4" r="2.6" />
      <circle className="cluster-mark-node" cx="16.1" cy="14.4" r="2.6" />
    </svg>
  </span>
}
