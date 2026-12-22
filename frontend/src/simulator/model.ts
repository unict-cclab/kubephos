// What the simulator is asked and answers (the simulator folder), and how its results are read:
// each autoscaler against the HPA, on the same loads.

export interface HPASettings {cpuUtilization: number; minReplicas: number; maxReplicas: number}
// Period is in minutes, as spike, how long the high part of the spikes lasts.
export interface Load {shape: string; low: number; high: number; period: number; spike: number}
export interface Conditions {
  load: Load
  hours: number
  trials: number
  appChanges: boolean
  sharedNodes: boolean
  otherApps: boolean
  hpa: HPASettings
}
export interface AutoscalerOption {id: string; name: string; type: string; unavailable?: string}
export interface Entry {id: string; name: string; commit?: string}
export interface Hardware {nodes: number; cores: number; memoryGiB: number; cpu?: string}
export interface Cluster {id: string; name: string; ready: boolean; hardware: Hardware}
// What the real runs showed, beyond which a simulation guesses.
export interface Coverage {load: [number, number]}
// check holds what the runs measured and what the simulator expects of them, without having
// seen them; slowError is the mean difference of slow requests.
export interface Calibration {runs: number; hours: number; check: {slow: [number, number]; slowError: number; nodeUse: [number, number]}}
export interface ProfileSummary {hardware: Hardware; coverage: Coverage; calibration: Calibration}
export interface Profile {
  clusterId: string
  applicationId: string
  profile?: ProfileSummary
  calibratedAt?: string
  experimentId?: string
  experimentStatus?: string
  lastProblem?: string
}
export interface Reference {
  description: string
  hardware: Hardware
  coverage: Coverage
  validation: Array<{name: string; slow: [number, number]; slowRange: [number, number]; pods: [number, number]; born: [number, number]}>
}
export interface SimulatorState {
  available: boolean
  autoscalers: AutoscalerOption[]
  applications: Entry[]
  clusters: Cluster[]
  profiles: Profile[]
  // The application the simulator knows without any run.
  referenceApplication: string
  calibrationMinutes: number
  reference?: Reference
}

export interface Trial {slow: number; cost: number; cores: number; memory: number; pods: number; born: number}
export interface Series {middle: number[]; low: number[]; high: number[]}
export type Measure = 'slow' | 'pods' | 'cores' | 'nodeWaiting'
export interface Outcome {
  name: string
  trials: Trial[]
  series: Record<Measure, Series>
  services: Array<{name: string; pods: number; cpuRequest: number; utilization: number}>
  // The share of the time beyond what the real runs showed.
  unknown?: {load: number; nodes: number; newPods: number; services?: Record<string, number>}
}
// The first autoscaler is the HPA the others are compared with.
export interface SimulationResult {load: number[]; autoscalers: Outcome[]}
// The first simulations had fixed loads and no cluster.
export type SavedSettings = Omit<Conditions, 'load'> & {load: Load | string; autoscalers: Entry[]; cluster?: Entry; application?: Entry; calibration?: ProfileSummary | null}
export interface Simulation {
  id: string
  requestedBy?: string
  status: 'running' | 'succeeded' | 'failed' | 'stopped'
  settings: SavedSettings
  percent: number
  result?: SimulationResult
  error?: string
  startedAt: string
  finishedAt?: string
}

export const maxAutoscalers = 3

// describeHPA tells which HPA the autoscalers are compared with.
export const describeHPA = ({cpuUtilization, minReplicas, maxReplicas}: HPASettings) => `HPA at ${cpuUtilization}% CPU, ${minReplicas} to ${maxReplicas} replicas per service`

// Traffic shapes: draw gives a value from 0 to 1 at a point from 0 to 1 of the drawing. Those
// with a period repeat.
export const shapes: Array<{id: string; name: string; period: boolean; draw: (x: number) => number}> = [
  {id: 'wave', name: 'Wave', period: true, draw: x => .5 + .42 * Math.sin(6 * Math.PI * x)},
  {id: 'steps', name: 'Steps', period: true, draw: x => Math.floor(x * 6) % 2 ? .88 : .25},
  {id: 'spikes', name: 'Spikes', period: true, draw: x => x * 3 % 1 < .2 ? .92 : .18},
  {id: 'ramp', name: 'Ramp', period: true, draw: x => .12 + .8 * (x * 3 % 1)},
  {id: 'steady', name: 'Steady', period: false, draw: () => .5},
  {id: 'mixed', name: 'Mixed', period: true, draw: x => x < .33 ? .5 + .4 * Math.sin(12 * Math.PI * x) : x < .66 ? Math.floor(x * 12) % 2 ? .85 : .25 : .15 + .75 * ((x - .66) * 6 % 1)},
]

export const maxRPS = 100_000

// The first simulations had fixed loads, saved by name.
export const loadName = (load: Load | string) => typeof load === 'string' ? load : shapes.find(shape => shape.id === load.shape)?.name ?? load.shape

export function describeLoad(load: Load | string) {
  if (typeof load === 'string') return `Load: ${load}`
  const {shape, low, high, period, spike} = load
  if (shape === 'steady') return `Steady at ${high} requests per second`
  const range = `${low} to ${high} requests per second`
  switch (shape) {
    case 'wave': return `Rises and falls every ${period} minutes, ${range}`
    case 'steps': return `Jumps every ${period / 2} minutes, ${range}`
    case 'spikes': return `A spike of ${spike} minutes every ${period}, ${range}`
    case 'ramp': return `Grows for ${period} minutes, then drops, ${range}`
    default: return `All the others in turn, in random order, ${range}`
  }
}

export const calibrating = (profile?: Profile) => ['queued', 'initializing', 'initialized', 'running'].includes(profile?.experimentStatus ?? '')

export const profileOf = (state: SimulatorState, clusterId: string, applicationId: string) => state.profiles.find(item => item.clusterId === clusterId && item.applicationId === applicationId)

export interface Comparison {
  autoscaler: Trial
  hpa: Trial
  trials: number
  // Repetitions in which the autoscaler had fewer slow requests than the HPA.
  faster: number
  // Mean relative difference of cost: -0.3 is 30% cheaper.
  cost: number
}

export function compare(autoscaler: Outcome, hpa: Outcome): Comparison {
  const mean = (values: number[]) => values.reduce((total, value) => total + value, 0) / Math.max(1, values.length)
  const means = (trials: Trial[]): Trial => ({slow: mean(trials.map(t => t.slow)), cost: mean(trials.map(t => t.cost)), cores: mean(trials.map(t => t.cores)), memory: mean(trials.map(t => t.memory)), pods: mean(trials.map(t => t.pods)), born: mean(trials.map(t => t.born))})
  return {
    autoscaler: means(autoscaler.trials),
    hpa: means(hpa.trials),
    trials: autoscaler.trials.length,
    faster: autoscaler.trials.filter((trial, index) => trial.slow < hpa.trials[index].slow).length,
    cost: mean(autoscaler.trials.map((trial, index) => trial.cost / hpa.trials[index].cost - 1)),
  }
}

export interface Verdict {outcome: 'better' | 'even' | 'worse'; title: string; text: string}

export const percent = (value: number, digits = 2) => `${(100 * value).toFixed(digits)}%`

// Speed is decided by how many repetitions were faster, so that one lucky one does not count.
export function verdict({autoscaler, hpa, trials, faster, cost}: Comparison): Verdict {
  const share = faster / Math.max(1, trials)
  const speed = share >= .7 ? 'better' : share <= .3 ? 'worse' : 'even'
  const same = Math.abs(cost) < .02
  const price = same ? 'costs the same as the HPA' : `costs ${percent(Math.abs(cost), 0)} ${cost < 0 ? 'less' : 'more'}`
  const evidence = `${percent(autoscaler.slow)} slow requests against ${percent(hpa.slow)} of the HPA, fewer in ${faster} of ${trials} repetitions.`
  const answer = (outcome: Verdict['outcome'], title: string, text: string): Verdict => ({outcome, title, text: `${text} ${evidence}`})
  if (speed === 'better') return cost <= .02 ? answer('better', 'Beats the HPA', `It is faster and ${price}.`) : answer('even', 'Faster, but more expensive', `It has fewer slow requests but ${price}.`)
  if (speed === 'even') return cost < -.02 ? answer('better', 'As fast as the HPA, for less', `Latency is even and it ${price}.`) : answer('even', cost > .02 ? 'As fast as the HPA, but more expensive' : 'Even with the HPA', `Latency is similar and it ${price}.`)
  return cost < -.02 ? answer('worse', 'Cheaper, but slower', `It ${price} but slows the requests down.`) : answer('worse', 'Loses against the HPA', `It is slower and ${price}.`)
}
