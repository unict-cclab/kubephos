import {useCallback, useEffect, useState} from 'react'
import {request} from '../api'
import {useDeleteConfirmation} from '../components/ConfirmationDialog'
import {DetailBreadcrumb} from '../components/DetailBreadcrumb'
import {ResourceAction} from '../components/ResourceAction'
import {ResourceListHeading} from '../components/ResourceListHeading'
import {ErrorFeedback, useErrorState} from '../components/ToastRegion'
import type {Session} from '../types'
import {BetaBadge} from './BetaBadge'
import {CalibrationDialog, type CalibrationRequest} from './CalibrationDialog'
import {Calibrations} from './Calibrations'
import {HPADialog} from './HPADialog'
import {RenameDialog} from './RenameDialog'
import {SimulatorForm} from './SimulatorForm'
import {SimulatorHistory} from './SimulatorHistory'
import {SimulatorResult, type ResultActions} from './SimulatorResult'
import {calibrating, profileOf, requestOf, simulationTitle, type Load, type SimulationRequest, type SimulatorState, type Simulation} from './model'
import '../clusterPerformance/clusterPerformance.css'
import './simulator.css'

const api = '/administration/simulator'
const simulations = `${api}/simulations`
const pollInterval = 1000
const stateInterval = 20_000

// The lists are tabs; a new simulation and a result are pages that go back to them.
type Page = 'simulations' | 'calibration' | 'new' | 'result'

const tabs = [{id: 'simulations', name: 'Simulations'}, {id: 'calibration', name: 'Calibration'}] as const

// calibrationLoad covers what the simulation asked for, and what is already known.
function calibrationLoad(load?: Load | string, seen?: [number, number]): [number, number] {
  const [low, high] = !load || typeof load === 'string' ? [100, 270] : [load.low, load.high]
  const range: [number, number] = [Math.floor(Math.min(low, seen?.[0] ?? low)), Math.ceil(Math.max(high, seen?.[1] ?? high))]
  return [Math.max(1, Math.min(range[0], range[1] - 1)), range[1]]
}

// The simulator tries the autoscalers of the Catalog on a model of a cluster, in seconds, before
// an experiment takes a real one.
export function SimulatorView({session}: {session: Session}) {
  const [state, setState] = useState<SimulatorState>()
  const [saved, setSaved] = useState<{items: Simulation[]; saved: number}>()
  const [page, setPage] = useState<Page>('simulations')
  const [shown, setShown] = useState<Simulation>()
  const [running, setRunning] = useState<string>()
  // The form starts again from the settings of another simulation.
  const [draft, setDraft] = useState<SimulationRequest>()
  const [calibration, setCalibration] = useState<{clusterId: string; applicationId: string; load?: Load | string}>()
  const [rival, setRival] = useState<SimulationRequest>()
  const [renamed, setRenamed] = useState<Simulation>()
  const [error, setError] = useErrorState()
  const {confirmDelete, confirmationDialog} = useDeleteConfirmation()

  const read = useCallback(async (id: string, signal?: AbortSignal) => {
    const simulation = await request<Simulation>(`${simulations}/${id}`, {}, undefined, signal)
    if (!signal?.aborted) setRunning(current => simulation.status === 'running' ? id : current === id ? undefined : current)
    return simulation
  }, [])
  const refresh = useCallback(async (signal?: AbortSignal) => {
    const list = await request<{items: Simulation[]; saved: number}>(simulations, {}, undefined, signal)
    if (!signal?.aborted) setSaved(list)
    return list.items
  }, [])
  const refreshState = useCallback(async (signal?: AbortSignal) => {
    const current = await request<SimulatorState>(`${api}/status`, {}, undefined, signal)
    if (!signal?.aborted) setState(current)
  }, [])
  const attempt = async (action: () => Promise<unknown>, fallback: string) => {
    setError('')
    try {
      await action()
      return true
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : fallback)
      return false
    }
  }
  const open = async (id: string) => {
    setShown(await read(id))
    setPage('result')
  }

  // The page opens on a simulation that is still running.
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    Promise.all([refresh(signal), refreshState(signal)])
      .then(async ([items]) => {
        if (signal.aborted || !items[0]) return
        const latest = await read(items[0].id, signal)
        if (signal.aborted) return
        if (latest.status !== 'running') return
        setShown(latest)
        setPage('result')
      })
      .catch(cause => {if (!signal.aborted) setError(cause instanceof Error ? cause.message : 'Could not open the simulator.')})
    return () => controller.abort()
  }, [read, refresh, refreshState])

  // Runs that end calibrate the simulator while the page is open.
  useEffect(() => {
    const controller = new AbortController()
    const timer = window.setInterval(() => void refreshState(controller.signal).catch(() => {}), stateInterval)
    return () => {window.clearInterval(timer); controller.abort()}
  }, [refreshState])

  useEffect(() => {
    if (!running) return
    const controller = new AbortController()
    const {signal} = controller
    let timer = 0
    const poll = async () => {
      try {
        const simulation = await read(running, signal)
        if (signal.aborted) return
        setShown(current => current?.id === running ? simulation : current)
        if (simulation.status !== 'running') return void refresh().catch(() => {})
      } catch { /* The next attempt may succeed. */ }
      if (!signal.aborted) timer = window.setTimeout(() => void poll(), pollInterval)
    }
    timer = window.setTimeout(() => void poll(), pollInterval)
    return () => {window.clearTimeout(timer); controller.abort()}
  }, [running, read, refresh])

  const send = (path: string, method: string, body?: unknown) => request<{id: string}>(path, {method, ...(body !== undefined && {body: JSON.stringify(body)})}, session.csrfToken)
  const start = (simulation: SimulationRequest) => attempt(async () => {
    const {id} = await send(simulations, 'POST', simulation)
    await Promise.all([open(id), refresh()])
  }, 'Could not start the simulation.')
  const startCalibration = (body: CalibrationRequest) => attempt(async () => {
    await send(`${api}/calibrations`, 'POST', body)
    await refreshState()
  }, 'Could not start the calibration run.')
  const edit = (simulation: Simulation, patch: {name?: string; kept?: boolean}) => attempt(async () => {
    await send(`${simulations}/${simulation.id}`, 'PATCH', patch)
    setShown(current => current?.id === simulation.id ? {...current, ...patch} : current)
    await refresh()
  }, 'Could not change the simulation.')
  const remove = async (chosen: Simulation[]) => {
    const kept = chosen.filter(item => item.kept).length
    const question = chosen.length === 1 ? `Delete “${simulationTitle(chosen[0])}”?` : `Delete ${chosen.length} simulations${kept ? `, ${kept} of them kept` : ''}?`
    if (!await confirmDelete(question)) return
    await attempt(async () => {
      await send(`${simulations}?${new URLSearchParams(chosen.map(item => ['id', item.id]))}`, 'DELETE')
      if (chosen.some(item => item.id === shown?.id)) {
        setShown(undefined)
        setPage('simulations')
      }
      await refresh()
    }, 'Could not delete the simulations.')
  }

  const target = (clusterId = '', applicationId = '') => {
    const cluster = state?.clusters.find(item => item.id === clusterId)
    const application = state?.applications.find(item => item.id === applicationId)
    return cluster && application && {cluster, application, profile: profileOf(state!, clusterId, applicationId)}
  }
  const create = (initial?: SimulationRequest) => {
    setDraft(initial)
    setPage('new')
  }
  const actionsOf = (simulation: Simulation): ResultActions => {
    const {settings} = simulation
    const again = requestOf(settings)
    const place = target(settings.cluster?.id, settings.application?.id)
    return {
      calibrate: place?.cluster.ready && !calibrating(place.profile) ? () => setCalibration({clusterId: place.cluster.id, applicationId: place.application.id, load: settings.load}) : undefined,
      changeHPA: again && place && state?.available && !running ? () => setRival(again) : undefined,
      reuse: again && (() => {
        create(again)
      }),
      keep: () => void edit(simulation, {kept: !simulation.kept}),
      rename: () => setRenamed(simulation),
      remove: () => void remove([simulation]),
      stop: () => void attempt(() => send(`${simulations}/${simulation.id}/stop`, 'POST', {}), 'Could not stop the simulation.'),
    }
  }
  const listing = page === 'simulations' || page === 'calibration'
  const calibrated = calibration && target(calibration.clusterId, calibration.applicationId)
  return <>{confirmationDialog}
    {calibration && calibrated && <CalibrationDialog cluster={calibrated.cluster} initial={calibrated.application} applications={state!.applications} load={calibrationLoad(calibration.load, calibrated.profile?.profile?.coverage.load)} minutes={state!.calibrationMinutes} runsLimit={state!.calibrationRuns} start={startCalibration} close={() => setCalibration(undefined)} />}
    {rival && <HPADialog current={rival.hpa} start={hpa => start({...rival, hpa})} close={() => setRival(undefined)} />}
    {renamed && <RenameDialog simulation={renamed} rename={name => edit(renamed, {name: name.trim()})} close={() => setRenamed(undefined)} />}
    {listing ? <ResourceListHeading title="Simulator" icon="autoscaler" badge={<BetaBadge />} action={<ResourceAction action="create" label="New simulation" disabled={!state} onClick={() => create()} />} />
      : <DetailBreadcrumb parent="Simulations" current={page === 'new' ? 'New simulation' : 'Result'} back={() => setPage('simulations')} />}
    <ErrorFeedback message={error} />
    {state && !state.available && <p className="connection-notice" role="status">The simulator is not running. Check its container on the KubePhos server; saved simulations stay available.</p>}
    {!state && !error && <p role="status">Loading the simulator…</p>}
    {state && saved && <div className="simulator">
      {listing && <nav className="resource-tabs" aria-label="Simulator">{tabs.map(({id, name}) => <button type="button" key={id} className={page === id ? 'active' : ''} aria-current={page === id ? 'page' : undefined} onClick={() => setPage(id)}>{name}{id === 'simulations' && saved.items.length > 0 && <span>{saved.items.length}</span>}</button>)}</nav>}
      {page === 'simulations' && (saved.items.length
        ? <SimulatorHistory items={saved.items} limit={saved.saved} open={item => void attempt(() => open(item.id), 'Could not open the simulation.')} edit={(item, patch) => void edit(item, patch)} remove={items => void remove(items)} />
        : <div className="performance-empty"><strong>No simulations yet</strong><p>Find out in seconds whether an autoscaler beats the HPA, then confirm with a real experiment.</p></div>)}
      {page === 'calibration' && <Calibrations state={state} calibrate={(clusterId, applicationId) => setCalibration({clusterId, applicationId})} />}
      {page === 'new' && <><h2 className="simulator-title">New simulation</h2><SimulatorForm state={state} initial={draft} busy={Boolean(running)} start={start} calibrate={setCalibration} /></>}
      {page === 'result' && shown && <SimulatorResult simulation={shown} reference={state.reference} actions={actionsOf(shown)} />}
    </div>}
  </>
}
