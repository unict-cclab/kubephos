// Types and formatting for the performance of a cluster: its benchmark and its capacity.

export type Resources = {cpu: number; memory: number}

export type CapacityNode = {name: string; role: string; ready: boolean; schedulable: boolean; allocatable: Resources; requested: Resources; free: Resources; pods: number; maxPods: number}
export type Workload = {kind: string; name: string; replicas: number; perNode?: boolean; pod: Resources}
export type Placement = {pods: number; requested: Resources; fits: boolean; unplaced?: Workload[]; copies: number; after: Record<string, Resources>}
export type CapacityApplication = {id: string; name: string; workloads: Workload[]; placement: Placement}
export type Capacity = {nodes: CapacityNode[]; application?: CapacityApplication}

export type Scores = {overall: number; cpu: number; memory: number; disk: number; network?: number}
// memoryBytes is the memory Kubernetes lets pods use on the node, which older benchmarks lack.
export type BenchmarkNode = {memoryBytes?: number; 
  name: string
  machine: {threads: number; cpuSingleMBps: number; cpuMultiMBps: number; memoryCopyGBps: number; diskWriteMBps: number; diskRandomWriteIOPS: number}
  network?: {peer: string; throughputMbps: number; latencyMicroseconds: number}
  scores: Scores
}
export type BenchmarkLink = {from: string; to: string; throughputMbps?: number; latencyMicroseconds?: number; error?: string}
// members name the clusters of a multi cluster environment, whose nodes are named c1/, c2/…
export type BenchmarkResult = {score: number; nodes: BenchmarkNode[]; threads: number; reference: string; members?: string[]; areas?: string[]; links?: BenchmarkLink[]}
export type Benchmark = {id: string; status: 'running' | 'succeeded' | 'failed'; stage?: string; percent: number; requestedBy?: string; result?: BenchmarkResult; error?: string; startedAt: string; finishedAt?: string}

export const isApplicationNode = (node: CapacityNode) => node.role === 'application' && node.ready && node.schedulable

// A score from 1 to 100 in words; 50 is the reference machine.
export function scoreTier(score: number) {
  if (score >= 80) return 'Exceptional'
  if (score >= 60) return 'High'
  if (score >= 40) return 'Standard'
  if (score >= 20) return 'Modest'
  return 'Limited'
}

const decimal = (value: number) => value.toLocaleString('en-US', {maximumFractionDigits: Math.abs(value) < 10 ? 1 : 0})
export const cores = (millicores: number) => decimal(millicores / 1000)
export const gibibytes = (bytes: number) => decimal(bytes / 2 ** 30)
export const whole = (value: number) => Math.round(value).toLocaleString('en-US')
// A node of a multi cluster environment is named after its cluster: c2/node is "milan / node".
export const nodeLabel = (result: BenchmarkResult, name: string) => {
  const member = /^c(\d+)\/(.*)$/.exec(name)
  const cluster = member && result.members?.[Number(member[1]) - 1]
  return cluster ? `${cluster} / ${member[2]}` : name
}
export const latencyText = (microseconds: number) => microseconds < 1000 ? `${whole(microseconds)} µs` : `${(microseconds / 1000).toLocaleString('en-US', {maximumFractionDigits: microseconds < 10000 ? 2 : 1})} ms`
export const share = (part: number, total: number) => total > 0 ? Math.min(100, Math.max(0, part / total * 100)) : 0

export function sinceText(from: string, now = Date.now()) {
  const seconds = Math.max(0, Math.round((now - Date.parse(from)) / 1000))
  if (seconds < 60) return `${seconds}s ago`
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ago`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} h ago`
  return new Date(from).toLocaleDateString('en-US', {day: 'numeric', month: 'short', year: 'numeric'})
}

// The totals of the application nodes, the ones the scheduler gives to applications.
export function applicationTotals(nodes: CapacityNode[]) {
  return nodes.filter(isApplicationNode).reduce((total, node) => ({
    allocatable: {cpu: total.allocatable.cpu + node.allocatable.cpu, memory: total.allocatable.memory + node.allocatable.memory},
    requested: {cpu: total.requested.cpu + node.requested.cpu, memory: total.requested.memory + node.requested.memory},
  }), {allocatable: {cpu: 0, memory: 0}, requested: {cpu: 0, memory: 0}})
}

// The cluster scores each resource as the mean of its nodes.
export function clusterScores(result: BenchmarkResult): Scores {
  const mean = (key: keyof Scores) => {
    const values = result.nodes.map(node => node.scores[key]).filter((value): value is number => value !== undefined)
    return values.length ? Math.round(values.reduce((sum, value) => sum + value, 0) / values.length) : undefined
  }
  return {overall: result.score, cpu: mean('cpu') ?? 0, memory: mean('memory') ?? 0, disk: mean('disk') ?? 0, network: mean('network')}
}
