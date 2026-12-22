import {formatDate} from '../lib'
import {describeCalibration} from './confidence'
import {calibrating, type Cluster, type Entry, type Profile, type SimulatorState} from './model'

const runLink = (id: string, text: string) => <a href={`#results/instance/${encodeURIComponent(id)}`}>{text}</a>

// The cluster and the application to imitate, and what the simulator knows of them.
export function ClusterFields({state, cluster, application, profile, choose, calibrate}: {
  state: SimulatorState; cluster?: Cluster; application?: Entry; profile?: Profile
  choose: (clusterId: string, applicationId: string) => void; calibrate: () => void
}) {
  return <>
    <div className="simulator-fields">
      <label>Cluster<select value={cluster?.id ?? ''} onChange={event => choose(event.target.value, event.target.value ? application?.id ?? '' : state.referenceApplication)}>
        {state.clusters.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
        <option value="">Reference cluster</option>
      </select></label>
      <label>Application<select value={application?.id ?? ''} disabled={!cluster} onChange={event => choose(cluster!.id, event.target.value)}>
        {state.applications.map(item => <option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>
    </div>
    <div className="simulator-knowledge" role="status">
      {cluster ? <Knowledge cluster={cluster} known={application?.id === state.referenceApplication} profile={profile} /> : <p>The cluster the simulator was built on. Choose yours to imitate its performance.</p>}
      {cluster && !calibrating(profile) && <button type="button" className="button secondary compact" disabled={!cluster.ready || !application} title={cluster.ready ? undefined : 'The cluster must be ready.'} onClick={calibrate}>{profile?.profile ? 'Calibrate again' : 'Calibrate'}</button>}
    </div>
  </>
}

function Knowledge({cluster: {hardware}, known, profile}: {cluster: Cluster; known: boolean; profile?: Profile}) {
  const summary = profile?.profile
  return <>
    {summary
      ? <p><strong>Calibrated</strong> on {describeCalibration(summary.calibration)}, last on {formatDate(profile!.calibratedAt!)}. Loads seen: {Math.round(summary.coverage.load[0])} to {Math.round(summary.coverage.load[1])} requests per second.</p>
      : <p><strong>Not calibrated.</strong> {known ? `Only its size is known: ${hardware.nodes} nodes, ${hardware.cores} cores, ${Math.round(hardware.memoryGiB)} GiB.` : 'The simulator has never seen this application here: it needs a calibration first.'}</p>}
    {calibrating(profile) && <p>{runLink(profile!.experimentId!, 'Calibration run')} in progress.</p>}
    {(profile?.experimentStatus === 'failed' || profile?.experimentStatus === 'canceled') && <p>The latest {runLink(profile.experimentId!, 'calibration run')} {profile.experimentStatus === 'failed' ? 'failed' : 'was canceled'}.</p>}
    {profile?.lastProblem && <p>The latest run could not be used: {profile.lastProblem}</p>}
  </>
}
