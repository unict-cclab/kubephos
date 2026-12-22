// What the simulator is asked and answers (internal/simulator), and how its results are read:
// each autoscaler against the HPA, on the same loads.

export interface HPASettings {cpuUtilization: number; minReplicas: number; maxReplicas: number}
export interface Conditions {
  load: string
  hours: number
  trials: number
  appChanges: boolean
  sharedNodes: boolean
  otherApps: boolean
  hpa: HPASettings
}
export interface AutoscalerOption {id: string; name: string; type: string; unavailable?: string}
export interface Reference {
  description: string
  hardware: {nodes: number; cores: number; memoryGiB: number; cpu: string}
  validation: Array<{name: string; slow: [number, number]; slowRange: [number, number]; pods: [number, number]; born: [number, number]}>
}
export interface SimulatorState {available: boolean; autoscalers: AutoscalerOption[]; reference?: Reference}

export interface Trial {slow: number; cost: number; cores: number; memory: number; pods: number; born: number}
export interface Series {middle: number[]; low: number[]; high: number[]}
export type Measure = 'slow' | 'pods' | 'cores' | 'nodeWaiting'
export interface Outcome {
  name: string
  trials: Trial[]
  series: Record<Measure, Series>
  services: Array<{name: string; pods: number; cpuRequest: number; utilization: number}>
}
// The first autoscaler is the HPA the others are compared with.
export interface SimulationResult {load: number[]; autoscalers: Outcome[]}
export interface Simulation {
  id: string
  requestedBy?: string
  status: 'running' | 'succeeded' | 'failed' | 'stopped'
  settings: Conditions & {autoscalers: Array<{id: string; name: string; commit?: string}>}
  percent: number
  result?: SimulationResult
  error?: string
  startedAt: string
  finishedAt?: string
}

export const maxAutoscalers = 3

// describeHPA tells which HPA the autoscalers are compared with.
export const describeHPA = ({cpuUtilization, minReplicas, maxReplicas}: HPASettings) => `HPA at ${cpuUtilization}% CPU, ${minReplicas} to ${maxReplicas} replicas per service`

// Traffic shapes: shape gives a value from 0 to 1 at a point from 0 to 1 of the drawing.
export const loads: Array<{id: string; name: string; description: string; shape: (x: number) => number}> = [
  {id: 'wave', name: 'Wave', description: 'Rises and falls every 20 minutes.', shape: x => .5 + .42 * Math.sin(8 * Math.PI * x)},
  {id: 'slow-wave', name: 'Slow wave', description: 'Rises and falls every 45 minutes.', shape: x => .5 + .42 * Math.sin(4 * Math.PI * x)},
  {id: 'steps', name: 'Steps', description: 'Jumps between low and high every 10 minutes.', shape: x => Math.floor(x * 6) % 2 ? .88 : .25},
  {id: 'spikes', name: 'Spikes', description: 'Mostly low, with an 8-minute spike every 40 minutes.', shape: x => x * 3 % 1 < .2 ? .92 : .18},
  {id: 'ramp', name: 'Ramp', description: 'Grows for 25 minutes, then drops.', shape: x => .12 + .8 * (x * 3 % 1)},
  {id: 'day', name: 'Day', description: 'A day compressed into 4 hours.', shape: x => .5 + .42 * Math.sin(2 * Math.PI * x)},
  {id: 'low', name: 'Low', description: 'Few requests, almost steady.', shape: x => .15 + .06 * Math.sin(6 * Math.PI * x)},
  {id: 'mixed', name: 'Mixed', description: 'All the others in turn, in random order.', shape: x => x < .33 ? .5 + .4 * Math.sin(12 * Math.PI * x) : x < .66 ? Math.floor(x * 12) % 2 ? .85 : .25 : .15 + .75 * ((x - .66) * 6 % 1)},
]

export const loadName = (id: string) => loads.find(load => load.id === id)?.name ?? id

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
