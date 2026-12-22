import {percent, type Calibration, type Outcome, type SavedSettings} from './model'

// How far a simulation can be trusted: what the simulator had seen of the cluster in real
// runs, and how much of the time the autoscalers went beyond it.
export interface Confidence {level: 'high' | 'medium' | 'low'; reasons: string[]}

const noticeable = .1
const serious = .4
const servicesNamed = 3

export const describeCalibration = ({runs, hours}: Calibration) => `${runs} real ${runs === 1 ? 'run' : 'runs'} (${hours} hours)`

// Simulations from before the calibration of clusters tell nothing about it.
export function confidence(settings: SavedSettings, outcomes: Outcome[]): Confidence | undefined {
  if (!settings.cluster || outcomes.some(outcome => !outcome.unknown)) return undefined
  const levels = ['high', 'medium', 'low'] as const
  let worst = 0
  const reasons: string[] = []
  const doubt = (weight: 1 | 2, reason: string) => {
    worst = Math.max(worst, weight)
    reasons.push(reason)
  }
  const {cluster, calibration} = settings
  const check = calibration?.calibration?.check
  if (!cluster.id) doubt(1, 'It imitates the reference cluster: yours may behave differently.')
  else if (!calibration) doubt(2, `${cluster.name} was never calibrated: only the size of its nodes is known.`)
  else if (check && check.slowError > .05) doubt(check.slowError > .15 ? 2 : 1, `On the real runs of ${cluster.name}, slow requests were off by ${percent(check.slowError, 0)} on average.`)
  if (settings.otherApps) doubt(1, 'The applications were invented.')

  // The comparison is as good as its weaker side.
  const beyond = (pick: (unknown: NonNullable<Outcome['unknown']>) => number, reason: (share: string) => string) => {
    const share = Math.max(...outcomes.map(outcome => pick(outcome.unknown!)))
    if (share > noticeable) doubt(share > serious ? 2 : 1, reason(percent(share, 0)))
  }
  const seen = calibration?.coverage.load
  beyond(unknown => unknown.load, share => `For ${share} of the time the load was outside ${seen ? `the ${Math.round(seen[0])} to ${Math.round(seen[1])} requests per second` : 'what was'} seen in real runs.`)
  beyond(unknown => unknown.nodes, share => `For ${share} of the time the nodes were more crowded than in real runs.`)
  beyond(unknown => unknown.newPods, share => `For ${share} of the time more pods started together than in real runs.`)
  const services = [...new Set(outcomes.flatMap(outcome => Object.entries(outcome.unknown!.services ?? {}).filter(([, share]) => share > noticeable).map(([name]) => name)))]
  if (services.length) {
    const rest = services.length - servicesNamed
    doubt(1, `Pods used more CPU than in real runs: ${services.slice(0, servicesNamed).join(', ')}${rest > 0 ? ` and ${rest} more` : ''}.`)
  }
  if (!reasons.length) reasons.push(`Everything it met was seen in ${describeCalibration(calibration!.calibration)} of ${cluster.name}.`)
  return {level: levels[worst], reasons}
}
