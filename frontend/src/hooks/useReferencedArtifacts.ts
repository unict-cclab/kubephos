import {useEffect, useMemo, useState} from 'react'
import {request} from '../api'
import type {Artifact, Experiment} from '../types'

// The recent-artifacts index is bounded. A saved run still names its exact result,
// so resolve absent metadata directly rather than treating it as a run without data.
export function useReferencedArtifacts(artifacts: Artifact[], experiment?: Experiment) {
  const [resolved, setResolved] = useState<Artifact[]>([])
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)
  const all = useMemo(() => [...artifacts, ...resolved.filter(item => !artifacts.some(known => known.id === item.id))], [artifacts, resolved])
  const known = new Set(all.map(item => item.id))
  const missing = [...new Set(experiment?.variants.flatMap(variant => variant.trials.map(trial => trial.resultArtifactId).filter(Boolean)) ?? [])].filter(id => !known.has(id))
  const key = missing.join('|')
  useEffect(() => {
    if (!key) return
    const controller = new AbortController()
    setError('')
    void (async () => {
      try {
        const found: Artifact[] = []
        for (let offset = 0; offset < missing.length; offset += 4) {
          found.push(...await Promise.all(missing.slice(offset, offset + 4).map(async id => {
            const artifact = await request<Artifact>(`/artifacts/${encodeURIComponent(id)}`, {}, undefined, controller.signal)
            if (artifact.id !== id || artifact.sensitive || artifact.type !== 'TimeSeriesDataset' || artifact.version !== 'v1alpha1') throw new Error('This result is not available.')
            return artifact
          })))
        }
        if (!controller.signal.aborted) setResolved(current => [...current, ...found])
      } catch {
        if (!controller.signal.aborted) setError('Could not load the saved results. Try again.')
      }
    })()
    return () => controller.abort()
  }, [key, revision])
  return {artifacts: all, pending: Boolean(key), error, retry: () => setRevision(value => value + 1)}
}
