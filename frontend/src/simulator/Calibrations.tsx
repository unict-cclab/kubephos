import {CalibrationStatus} from './CalibrationStatus'
import {describeHardware, profileOf, type SimulatorState} from './model'

// What the simulator learned of every cluster from its real runs.
export function Calibrations({state, calibrate}: {state: SimulatorState; calibrate: (clusterId: string, applicationId: string) => void}) {
  if (!state.clusters.length) return <div className="performance-empty"><strong>No clusters yet</strong><p>Simulations use the reference cluster until you add one.</p></div>
  return <section className="simulator-calibrations" aria-label="Calibration">
    <p className="field-hint">A calibration is a real run that teaches the simulator how a cluster performs. After the first one, your experiments keep it up to date.</p>
    {state.clusters.map(cluster => {
      const known = state.applications.filter(item => profileOf(state, cluster.id, item.id))
      return <article className="performance-card" key={cluster.id} aria-label={cluster.name}>
        <header className="performance-card-header">
          <div><h3>{cluster.name}</h3><p>{describeHardware(cluster.hardware)}</p></div>
          <button type="button" className="button secondary compact" disabled={!cluster.ready || !state.applications.length} title={cluster.ready ? undefined : 'The cluster must be ready.'} onClick={() => calibrate(cluster.id, (known[0] ?? state.applications[0]).id)}>Calibrate</button>
        </header>
        {known.length ? <ul>{known.map(application => <li key={application.id}>
          <strong>{application.name}</strong>
          <CalibrationStatus application={application} profile={profileOf(state, cluster.id, application.id)} builtIn={application.id === state.referenceApplication} />
        </li>)}</ul> : <p>Never calibrated.</p>}
      </article>
    })}
  </section>
}
