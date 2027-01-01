import {ExplainedError} from '../errors/ExplainedError'
import {useCallback, useEffect, useState} from 'react'
import {request} from '../api'
import type {Session} from '../types'
import {NetworkPanel} from './NetworkPanel'
import {ScoreGauge} from './ScoreGauge'
import {clusterScores, latencyText, nodeLabel, sinceText, whole, type Benchmark, type BenchmarkResult, type Scores} from './performance'

const pollInterval = 2000
const scoreRows: Array<{key: Exclude<keyof Scores, 'overall'>; label: string; detail: string}> = [
  {key: 'cpu', label: 'Processor', detail: 'SHA-256 on one thread and on all threads · 40% of the score'},
  {key: 'memory', label: 'Memory', detail: 'Copy bandwidth beyond the processor caches · 20% of the score'},
  {key: 'disk', label: 'Disk', detail: 'Synced sequential writes and 4 KiB random writes · 20% of the score'},
  {key: 'network', label: 'Network', detail: 'TCP throughput and round trip to the next node · 20% of the score'},
]

function SubScores({scores}: {scores: Scores}) {
  return <ul className="sub-scores" aria-label="Scores by resource">{scoreRows.filter(row => row.key !== 'network' || scores.network !== undefined).map(row => {
    const value = scores[row.key]
    return <li key={row.key} title={scores.network === undefined ? row.detail.replace('40%', '50%').replace('20%', '25%') : row.detail}>
      <span>{row.label}</span>
      <div className="meter" role="meter" aria-label={`${row.label} score`} aria-valuemin={1} aria-valuemax={100} aria-valuenow={value}><div style={{width: `${value ?? 0}%`}} /></div>
      <strong>{value ?? '—'}</strong>
    </li>
  })}</ul>
}

function History({benchmarks}: {benchmarks: Benchmark[]}) {
  const finished = benchmarks.filter(item => item.status === 'succeeded' && item.result).slice(0, 10).reverse()
  if (finished.length < 2) return null
  return <div className="score-history"><span>Last {finished.length} runs</span>
    <ol aria-label="Score history">{finished.map(item => <li key={item.id} title={`${item.result!.score} · ${new Date(item.startedAt).toLocaleString('en-US')}`} style={{height: `${item.result!.score}%`}}><span className="visually-hidden">{item.result!.score}</span></li>)}</ol>
  </div>
}

const unit = (value: string, suffix: string) => <>{value} <small>{suffix}</small></>

function NodeTable({result, vm = false}: {result: BenchmarkResult; vm?: boolean}) {
  const network = result.nodes.some(node => node.network)
  return <div className="performance-table-wrap"><table className="performance-table" aria-label={vm ? 'VM' : 'Nodes'}>
    <thead><tr><th scope="col">{vm ? 'VM' : 'Node'}</th><th scope="col">Score</th><th scope="col">Threads</th><th scope="col">CPU 1 thread</th><th scope="col">CPU all</th><th scope="col">Memory</th><th scope="col">Disk write</th><th scope="col">Random 4K</th>{network && <><th scope="col">Network</th><th scope="col">Latency</th></>}</tr></thead>
    <tbody>{result.nodes.map(({name, machine, network: link, scores}) => <tr key={name}>
      <th scope="row">{nodeLabel(result, name)}</th>
      <td><span className="score-chip">{scores.overall}</span></td>
      <td>{machine.threads}</td>
      <td>{unit(whole(machine.cpuSingleMBps), 'MB/s')}</td>
      <td>{unit(whole(machine.cpuMultiMBps), 'MB/s')}</td>
      <td>{unit(machine.memoryCopyGBps.toFixed(1), 'GB/s')}</td>
      <td>{unit(whole(machine.diskWriteMBps), 'MB/s')}</td>
      <td>{unit(whole(machine.diskRandomWriteIOPS), 'IOPS')}</td>
      {network && <><td>{link ? unit(whole(link.throughputMbps), 'Mbit/s') : '—'}</td><td>{link ? latencyText(link.latencyMicroseconds) : '—'}</td></>}
    </tr>)}</tbody>
  </table></div>
}

function Progress({benchmark}: {benchmark: Benchmark}) {
  return <div className="benchmark-progress" role="status">
    <div className="benchmark-progress-label"><span>{benchmark.stage || 'Starting the benchmark'}</span><strong>{benchmark.percent}%</strong></div>
    <div className="benchmark-progress-bar" role="progressbar" aria-label="Benchmark progress" aria-valuemin={0} aria-valuemax={100} aria-valuenow={benchmark.percent}><div style={{width: `${Math.max(2, benchmark.percent)}%`}} /></div>
  </div>
}

// A resource benchmark: its score from 1 to 100, the score of each resource and machine,
// and the runs before. Administrators start one; everyone follows its progress.
export function BenchmarkPanel({resourceId, kind = 'kubernetes-cluster', session}: {resourceId: string; kind?: 'kubernetes-cluster' | 'vm'; session: Session}) {
  const vm = kind === 'vm'
  const endpoint = `/${vm ? 'infrastructure-services' : 'kubernetes-clusters'}/${resourceId}/benchmarks`
  const [benchmarks, setBenchmarks] = useState<Benchmark[]>()
  const [reference, setReference] = useState('')
  const [error, setError] = useState('')
  const [starting, setStarting] = useState(false)
  const load = useCallback(async (signal?: AbortSignal) => {
    try {
      const value = await request<{benchmarks: Benchmark[]; reference: string}>(endpoint, {}, undefined, signal)
      setBenchmarks(value.benchmarks)
      setReference(value.reference)
      setError('')
    } catch (failure) {
      if (!signal?.aborted) setError(failure instanceof Error ? failure.message : 'Could not read the benchmarks.')
    }
  }, [endpoint])
  useEffect(() => {
    const controller = new AbortController()
    void load(controller.signal)
    return () => controller.abort()
  }, [load])
  const latest = benchmarks?.[0]
  const running = latest?.status === 'running'
  useEffect(() => {
    if (!running) return
    const controller = new AbortController()
    const timer = window.setInterval(() => void load(controller.signal), pollInterval)
    return () => { window.clearInterval(timer); controller.abort() }
  }, [running, load])
  const start = async () => {
    setStarting(true)
    try {
      await request(endpoint, {method: 'POST', body: '{}'}, session.csrfToken)
      await load()
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : 'Could not start the benchmark.')
    } finally {
      setStarting(false)
    }
  }
  const shown = benchmarks?.find(item => item.status === 'succeeded' && item.result)
  return <section className="performance-card" aria-labelledby={`benchmark-${resourceId}`}>
    <header className="performance-card-header">
      <h3 id={`benchmark-${resourceId}`}>Benchmark</h3>
      {session.user?.role === 'admin' && <button type="button" className="button secondary compact" onClick={() => void start()} disabled={starting || running || !benchmarks}>{shown ? 'Run again' : 'Run benchmark'}</button>}
    </header>
    {error && <div className="performance-error" role="alert"><ExplainedError message={error} /></div>}
    {running && <Progress benchmark={latest} />}
    {latest?.status === 'failed' && <p className="performance-error" role="alert">Failed: {latest.error}</p>}
    {shown?.result ? <>
      <div className="benchmark-summary">
        <ScoreGauge score={shown.result.score} reference={reference || shown.result.reference} label={vm ? 'VM' : 'Cluster'} />
        <div className="benchmark-detail">
          <SubScores scores={clusterScores(shown.result)} />
          <p className="benchmark-meta">{shown.result.nodes.length} {vm ? 'VM' : shown.result.nodes.length === 1 ? 'node' : 'nodes'} · {sinceText(shown.finishedAt ?? shown.startedAt)}</p>
        </div>
        <History benchmarks={benchmarks ?? []} />
      </div>
      <NetworkPanel result={shown.result} />
      <NodeTable result={shown.result} vm={vm} />
    </> : !running && benchmarks && <div className="performance-empty">
      <strong>No benchmark yet</strong>
      <p>{vm ? 'Takes about a minute.' : 'Takes about 2 minutes on an idle cluster.'}</p>
    </div>}
    {!benchmarks && !error && <p className="performance-loading">Loading…</p>}
  </section>
}
