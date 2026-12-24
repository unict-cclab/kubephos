import {formatDate} from '../lib'
import {calibrationState, type Entry, type Profile} from './model'

const labels = {calibrated: 'Calibrated', running: 'Calibrating', waiting: 'Almost ready', outdated: 'Out of date', problem: 'Not calibrated', none: 'Not calibrated'}

// What the simulator knows of an application on a cluster, and why it knows no more.
export function CalibrationStatus({application, profile, builtIn}: {application?: Entry; profile?: Profile; builtIn: boolean}) {
  const state = calibrationState(profile)
  const known = profile?.profile
  const run = profile?.experimentId && <a href={`#results/instance/${encodeURIComponent(profile.experimentId)}`}>calibration run</a>
  return <div className={`simulator-status is-${state}`} role="status">
    <span>{labels[state]}</span>
    <div>
      {known && <p>From {known.calibration.runs} real {known.calibration.runs === 1 ? 'run' : 'runs'}, at {Math.round(known.coverage.load[0])} to {Math.round(known.coverage.load[1])} requests per second. Updated on {formatDate(profile!.calibratedAt!)}.</p>}
      {state === 'running' && <p>The {run} is in progress.</p>}
      {state === 'outdated' && <p>The simulator has changed since this calibration. It is made again from the saved runs in about a minute: if it stays out of date, calibrate again.</p>}
      {state === 'waiting' && <p>The {run} ended. The simulator will read its result shortly.</p>}
      {(profile?.experimentStatus === 'failed' || profile?.experimentStatus === 'canceled') && <p>The latest {run} {profile.experimentStatus === 'failed' ? 'failed' : 'was canceled'}.</p>}
      {profile?.lastProblem && <p>The latest run could not be used. {profile.lastProblem}</p>}
      {state === 'none' && !profile?.experimentId && <p>{builtIn ? 'Results are a first estimate, from the size of the cluster only.' : `${application?.name ?? 'This application'} needs a calibration before it can be simulated.`}</p>}
    </div>
  </div>
}
