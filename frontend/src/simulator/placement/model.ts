// What a simulation of schedulers or deschedulers answers, on one cluster or many, and how it is read:
// each scheduler against that of Kubernetes, each descheduler against none, on the same loads and with
// the same HPA.
import {compare, percent, type Outcome, type SimulationResult, type Verdict} from '../model'

export interface PlacedNode {name: string; cluster: string; use: number; reserved: number; pods: Record<string, number>}
// use and reserved are shares of the CPU of a node. imbalance is how much more of it the busiest node
// uses than the least busy one; together, the share of services with all their pods on one node;
// evictions, the pods a descheduler moved in an hour;
// milliseconds, what a request spends between clusters; crossing, the share of calls to another one.
export interface Placement {imbalance: number; pending: number; evictions: number; together: number; milliseconds: number; crossing: number; nodes: PlacedNode[]}
export type PlacementOutcome = Outcome & {placement: Placement}
// The first one is what the others are compared with.
export type PlacementResult = Omit<SimulationResult, 'autoscalers'> & ({schedulers: PlacementOutcome[]} | {deschedulers: PlacementOutcome[]})

// Kind is how the page speaks of what was tried. usual is what it is compared with.
export interface Kind {name: string; usual: string; titles: Record<Verdict['outcome'], string>}
export const scheduler: Kind = {name: 'Scheduler', usual: 'Kubernetes', titles: {better: 'Beats the Kubernetes scheduler', even: 'Even with the Kubernetes scheduler', worse: 'Loses against the Kubernetes scheduler'}}
export const descheduler: Kind = {name: 'Descheduler', usual: 'No descheduler', titles: {better: 'Better than no descheduler', even: 'No better than no descheduler', worse: 'Worse than no descheduler'}}

// The pods are those the same HPA asks for, so only speed decides.
export function placementVerdict({usual: name, titles}: Kind, outcome: PlacementOutcome, base: PlacementOutcome): Verdict {
  const {autoscaler: tried, hpa: usual, faster, trials} = compare(outcome, base)
  const share = faster / Math.max(1, trials)
  const text = `${percent(tried.slow)} slow requests against ${percent(usual.slow)} (${name}), fewer in ${faster} of ${trials} repetitions.`
  const answer = (outcome: Verdict['outcome']): Verdict => ({outcome, title: titles[outcome], text})
  if (share >= .7) return answer('better')
  // The same choices give the same numbers: that is even, not slower.
  if (share > .3 || Math.abs(tried.slow - usual.slow) <= .02 * usual.slow) return answer('even')
  return answer('worse')
}

export const clustersOf = ({nodes}: Placement) => [...new Set(nodes.map(node => node.cluster))]

// servicesOf lists the services with the most pods first.
export function servicesOf({nodes}: Placement): string[] {
  const pods = (service: string) => nodes.reduce((total, node) => total + node.pods[service], 0)
  return Object.keys(nodes[0]?.pods ?? {}).sort((a, b) => pods(b) - pods(a))
}
