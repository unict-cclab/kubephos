import {CalibrationStatus} from './CalibrationStatus'
import {calibrating, describeHardware, type Cluster, type Entry, type Profile, type SimulatorState} from './model'

// The cluster and the application to imitate, and what the simulator knows of them.
export function ClusterFields({state, cluster, application, profile, choose, calibrate}: {
  state: SimulatorState; cluster?: Cluster; application?: Entry; profile?: Profile
  choose: (clusterId: string, applicationId: string) => void; calibrate: () => void
}) {
  return <>
    <div className="simulator-fields">
      <label>Cluster<select value={cluster?.id ?? ''} onChange={event => choose(event.target.value, event.target.value ? application?.id ?? '' : state.referenceApplication)}>
        {state.clusters.map(item => <option key={item.id} value={item.id}>{item.name} ({describeHardware(item.hardware)})</option>)}
        <option value="">Reference cluster</option>
      </select></label>
      <label>Application<select value={application?.id ?? ''} disabled={!cluster} onChange={event => choose(cluster!.id, event.target.value)}>
        {state.applications.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>
    </div>
    {cluster ? <div className="simulator-knowledge">
      <CalibrationStatus application={application} profile={profile} builtIn={application?.id === state.referenceApplication} />
      {!profile?.profile && !calibrating(profile) && <button type="button" className="button secondary compact" disabled={!cluster.ready || !application} title={cluster.ready ? undefined : 'The cluster must be ready.'} onClick={calibrate}>Calibrate</button>}
    </div> : <p className="field-hint">The cluster the simulator was built on. Choose yours to imitate its performance.</p>}
  </>
}
