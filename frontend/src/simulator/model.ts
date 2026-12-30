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
  // What the pods of each service start with, when not as in the real runs.
  resources?: ResourcesByService
}
// Of a pod, in millicores and MiB. Without a limit nothing holds it back.
export interface Resources {cpuRequest: number; cpuLimit?: number; memoryRequest: number; memoryLimit?: number}
export type ResourcesByService = Record<string, Resources>
// Cores and MiB of a pod in the real runs; memory is what it used.
export type Services = Record<string, {request: number; memoryRequest: number; memory: number}>
export type SimulationRequest = Conditions & {clusterId: string; applicationId: string; autoscalerIds: string[]}
export interface AutoscalerOption {id: string; name: string; type: string; unavailable?: string}
// The runs of an application that needs Istio teach the simulator only with it.
export interface Entry {id: string; name: string; commit?: string; needsIstio?: boolean; stateful?: string[]; recommended?: ResourcesByService}
export interface Hardware {nodes: number; cores: number; memoryGiB: number; cpu?: string}
export interface Cluster {id: string; name: string; ready: boolean; hardware: Hardware; nodePools: string[]}
// How the users last configured an application; placed when it chooses the nodes of a cluster.
export interface LatestConfiguration {name: string; placed: boolean}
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
  services?: Services
  calibratedAt?: string
  experimentId?: string
  experimentStatus?: string
  // An earlier version of the simulator made the profile, which is left out.
  outdated?: boolean
  lastProblem?: string
}
export interface Reference {
  description: string
  hardware: Hardware
  coverage: Coverage
  services?: Services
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
  calibrationRuns: number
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
// pointMinutes is how many minutes each number of a series is the mean of, 1 when missing.
export interface SimulationResult {pointMinutes?: number; load: number[]; autoscalers: Outcome[]}

// Beyond three days, a chart of every point is only a stain: it shows the mean of each day,
// and one day at a time in detail.
export const byDay = (hours: number) => hours > 72

// daysOf splits a series into days, after the first hour as the averages do.
export function daysOf(values: number[], pointMinutes: number): number[][] {
  const first = 60 / pointMinutes, size = 24 * 60 / pointMinutes
  return Array.from({length: Math.max(0, Math.ceil((values.length - first) / size))}, (_, day) => values.slice(first + day * size, first + (day + 1) * size))
}

export const mean = (values: number[]) => values.reduce((total, value) => total + value, 0) / Math.max(1, values.length)

// The first simulations had fixed loads and no cluster.
export type SavedSettings = Omit<Conditions, 'load'> & {load: Load | string; autoscalers: Entry[]; cluster?: Entry; application?: Entry; calibration?: ProfileSummary | null}
export interface Simulation {
  id: string
  // Empty until somebody gives one. A kept simulation is never deleted by itself.
  name: string
  kept: boolean
  requestedBy?: string
  status: 'running' | 'succeeded' | 'failed' | 'stopped'
  settings: SavedSettings
  percent: number
  // A list has the outcomes, a simulation read by itself its result.
  outcomes?: Array<Pick<Outcome, 'name' | 'trials'>>
  result?: SimulationResult
  error?: string
  startedAt: string
  finishedAt?: string
}

export const maxAutoscalers = 3
export const defaultHPA: HPASettings = {cpuUtilization: 70, minReplicas: 1, maxReplicas: 10}

// describeHPA tells which HPA the autoscalers are compared with.
export const describeHPA = ({cpuUtilization, minReplicas, maxReplicas}: HPASettings) => `HPA at ${cpuUtilization}% CPU, ${minReplicas} to ${maxReplicas} replicas per service`
export const shortHPA = ({cpuUtilization, minReplicas, maxReplicas}: HPASettings) => `HPA ${cpuUtilization}%, ${minReplicas}–${maxReplicas} replicas`

export const simulationTitle = ({name, settings}: Pick<Simulation, 'name' | 'settings'>) => name || `${settings.autoscalers.map(item => item.name).join(', ')} vs ${shortHPA(settings.hpa)}`

export const resourceMeasures: Array<{key: keyof Resources; name: string; unit: string; limitOf?: keyof Resources}> = [
  {key: 'cpuRequest', name: 'CPU request', unit: 'm'}, {key: 'cpuLimit', name: 'CPU limit', unit: 'm', limitOf: 'cpuRequest'},
  {key: 'memoryRequest', name: 'Memory request', unit: 'MiB'}, {key: 'memoryLimit', name: 'Memory limit', unit: 'MiB', limitOf: 'memoryRequest'},
]

export const usualResources = (services: Services): ResourcesByService => Object.fromEntries(Object.entries(services).map(([name, {request, memoryRequest}]) =>
  [name, {cpuRequest: Math.max(1, Math.round(1000 * request)), memoryRequest: Math.max(1, Math.round(memoryRequest))}]))

// calibrationCPULimit is far above what a pod uses: a calibration learns nothing from held back pods.
export const calibrationCPULimit = 1000
export const calibrationResources = (recommended: ResourcesByService): ResourcesByService => Object.fromEntries(Object.entries(recommended).map(([name, resources]) =>
  [name, {...resources, cpuLimit: Math.max(calibrationCPULimit, resources.cpuRequest, resources.cpuLimit ?? 0)}]))

// describeResources gives the range over the services.
export function describeResources(resources?: ResourcesByService) {
  const all = Object.values(resources ?? {})
  if (!all.length) return 'As in the real runs'
  const range = (key: keyof Resources, unit: string) => {
    const values = all.map(item => item[key] ?? Infinity), low = Math.min(...values), high = Math.max(...values)
    return low === Infinity ? 'none' : high === Infinity ? `from ${low} ${unit}` : low === high ? `${low} ${unit}` : `${low}–${high} ${unit}`
  }
  return `CPU ${range('cpuRequest', 'm')} (limit ${range('cpuLimit', 'm')}), memory ${range('memoryRequest', 'MiB')} (limit ${range('memoryLimit', 'MiB')}) per pod`
}

export const describePlace = ({cluster, application}: SavedSettings) => cluster && [application?.name, cluster.name].filter(Boolean).join(' on ')

// requestOf asks for a saved simulation again, undefined when its load no longer exists.
export function requestOf({load, hours, trials, appChanges, sharedNodes, otherApps, hpa, resources, cluster, application, autoscalers}: SavedSettings): SimulationRequest | undefined {
  if (typeof load === 'string' || !application) return undefined
  return {load, hours, trials, appChanges, sharedNodes, otherApps, hpa, resources, clusterId: cluster?.id ?? '', applicationId: application.id, autoscalerIds: autoscalers.map(item => item.id)}
}

export const shapes = [
  {id: 'wave', name: 'Wave'},
  {id: 'steps', name: 'Steps'},
  {id: 'spikes', name: 'Spikes'},
  {id: 'ramp', name: 'Ramp'},
  {id: 'steady', name: 'Steady'},
  {id: 'mixed', name: 'Mixed'},
]

export const maxRPS = 100_000
export const maxPeriod = 24 * 60

export const describeHours = (hours: number) => hours < 24 ? `${hours} hours` : hours === 24 ? '1 day' : `${hours / 24} days`
const describeMinutes = (minutes: number) => minutes >= 120 && minutes % 60 === 0 ? `${minutes / 60} hours` : `${minutes} minutes`

export const validLoad = ({low, high, period, spike}: Load) => low >= 1 && high >= low && high <= maxRPS && period >= 2 && period <= maxPeriod && spike >= 1 && spike <= period

// rateAt is the load at a minute, as the simulator makes it (shape, in engine/cluster.py)
// without its noise.
export function rateAt({shape, low, high, period, spike}: Load, minute: number): number {
  const part = minute % period / period
  switch (shape) {
    case 'wave': return (low + high) / 2 + (high - low) / 2 * Math.sin(2 * Math.PI * (minute / period - .175))
    case 'steps': return part < .5 ? low : high
    case 'spikes': return minute % period < spike ? high : low
    case 'ramp': return low + (high - low) * part
    case 'mixed': return rateAt({shape: shapes[Math.floor(minute / Math.max(50, period)) % 5].id, low, high, period, spike}, minute)
    default: return high
  }
}

export function describeLoad(load: Load | string) {
  if (typeof load === 'string') return `Load: ${load}`
  const {shape, low, high, period, spike} = load
  if (shape === 'steady') return `Steady at ${high} requests per second`
  const range = `${low} to ${high} requests per second`
  switch (shape) {
    case 'wave': return `Rises and falls every ${describeMinutes(period)}, ${range}`
    case 'steps': return `Jumps every ${describeMinutes(period / 2)}, ${range}`
    case 'spikes': return `A spike of ${describeMinutes(spike)} every ${describeMinutes(period)}, ${range}`
    case 'ramp': return `Grows for ${describeMinutes(period)}, then drops, ${range}`
    default: return `All the others in turn, in random order, ${range}`
  }
}

export const describeHardware = ({nodes, cores, memoryGiB}: Hardware) => `${nodes} ${nodes === 1 ? 'node' : 'nodes'}, ${cores} cores, ${Math.round(memoryGiB)} GiB`

export const calibrating = (profile?: Profile) => ['queued', 'initializing', 'initialized', 'running'].includes(profile?.experimentStatus ?? '')

export const profileOf = (state: SimulatorState, clusterId: string, applicationId: string) => state.profiles.find(item => item.clusterId === clusterId && item.applicationId === applicationId)

export function calibrationState(profile?: Profile): 'calibrated' | 'running' | 'outdated' | 'waiting' | 'problem' | 'none' {
  if (calibrating(profile)) return 'running'
  if (profile?.profile) return 'calibrated'
  if (profile?.outdated) return 'outdated'
  if (profile?.lastProblem || profile?.experimentStatus === 'failed') return 'problem'
  return ['succeeded', 'partial'].includes(profile?.experimentStatus ?? '') ? 'waiting' : 'none'
}

export interface Comparison {
  autoscaler: Trial
  hpa: Trial
  trials: number
  // Repetitions in which the autoscaler had fewer slow requests than the HPA.
  faster: number
  // Mean relative difference of cost: -0.3 is 30% cheaper.
  cost: number
}

export function compare(autoscaler: Pick<Outcome, 'trials'>, hpa: Pick<Outcome, 'trials'>): Comparison {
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
