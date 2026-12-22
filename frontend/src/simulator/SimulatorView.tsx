import {useCallback, useEffect, useState} from 'react'
import {request} from '../api'
import {useDeleteConfirmation} from '../components/ConfirmationDialog'
import {ResourceListHeading} from '../components/ResourceListHeading'
import {ErrorFeedback, useErrorState} from '../components/ToastRegion'
import {formatDate} from '../lib'
import type {Session} from '../types'
import {BetaBadge} from './BetaBadge'
import {CalibrationDialog, type CalibrationRequest} from './CalibrationDialog'
import {SimulatorForm, type SimulationRequest} from './SimulatorForm'
import {SimulatorResult} from './SimulatorResult'
import {calibrating, loadName, profileOf, type HPASettings, type Load, type SimulatorState, type Simulation} from './model'
import '../clusterPerformance/clusterPerformance.css'
import './simulator.css'

const api = '/administration/simulator'
const simulations = `${api}/simulations`
const pollInterval = 1000
const stateInterval = 20_000

const title = (simulation: Simulation) => `${formatDate(simulation.startedAt)} · ${simulation.settings.autoscalers.map(item => item.name).join(', ')} · ${loadName(simulation.settings.load)}`

// calibrationLoad covers what the simulation asked for, and what is already known.
function calibrationLoad(load: Load | string, seen?: [number, number]): [number, number] {
  const [low, high] = typeof load === 'string' ? [100, 270] : [load.low, load.high]
  const range: [number, number] = [Math.floor(Math.min(low, seen?.[0] ?? low)), Math.ceil(Math.max(high, seen?.[1] ?? high))]
  return [Math.max(1, Math.min(range[0], range[1] - 1)), range[1]]
}

// The simulator tries the autoscalers of the Catalog on a model of a cluster, in seconds, before
// an experiment takes a real one.
export function SimulatorView({session}: {session: Session}) {
  const [state, setState] = useState<SimulatorState>()
  const [saved, setSaved] = useState<Simulation[]>()
  const [shown, setShown] = useState<Simulation>()
  const [calibration, setCalibration] = useState<{clusterId: string; applicationId: string; load: Load | string; hpa: HPASettings}>()
  const [error, setError] = useErrorState()
  const {confirmDelete, confirmationDialog} = useDeleteConfirmation()

  const open = useCallback(async (id: string, signal?: AbortSignal) => {
    const simulation = await request<Simulation>(`${simulations}/${id}`, {}, undefined, signal)
    if (!signal?.aborted) setShown(simulation)
    return simulation
  }, [])
  const refresh = useCallback(async (signal?: AbortSignal) => {
    const {items} = await request<{items: Simulation[]}>(simulations, {}, undefined, signal)
    if (!signal?.aborted) setSaved(items)
    return items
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

  // The latest simulation opens with the page: it may still be running.
  useEffect(() => {
    const controller = new AbortController()
    const {signal} = controller
    Promise.all([refresh(signal), refreshState(signal)])
      .then(async ([items]) => {
        if (!signal.aborted && items[0]) await open(items[0].id, signal)
      })
      .catch(cause => {if (!signal.aborted) setError(cause instanceof Error ? cause.message : 'Could not open the simulator.')})
    return () => controller.abort()
  }, [open, refresh, refreshState])

  // Experiments that end calibrate the simulator while the page is open.
  useEffect(() => {
    const controller = new AbortController()
    const timer = window.setInterval(() => void refreshState(controller.signal).catch(() => {}), stateInterval)
    return () => {window.clearInterval(timer); controller.abort()}
  }, [refreshState])

  const running = shown?.status === 'running' ? shown.id : undefined
  useEffect(() => {
    if (!running) return
    const controller = new AbortController()
    let timer = 0
    const poll = async () => {
      try {
        const simulation = await open(running, controller.signal)
        if (simulation.status !== 'running') return void refresh(controller.signal).catch(() => {})
      } catch { /* The next attempt may succeed. */ }
      if (!controller.signal.aborted) timer = window.setTimeout(() => void poll(), pollInterval)
    }
    timer = window.setTimeout(() => void poll(), pollInterval)
    return () => {window.clearTimeout(timer); controller.abort()}
  }, [running, open, refresh])

  const start = async (simulation: SimulationRequest) => {await attempt(async () => {
    const {id} = await request<{id: string}>(simulations, {method: 'POST', body: JSON.stringify(simulation)}, session.csrfToken)
    await open(id)
  }, 'Could not start the simulation.')}
  const stop = async () => {await attempt(() => request(`${simulations}/${running}/stop`, {method: 'POST', body: '{}'}, session.csrfToken), 'Could not stop the simulation.')}
  const startCalibration = (body: CalibrationRequest) => attempt(async () => {
    await request(`${api}/calibrations`, {method: 'POST', body: JSON.stringify(body)}, session.csrfToken)
    await refreshState()
  }, 'Could not start the calibration run.')
  const remove = async (simulation: Simulation) => {
    if (!await confirmDelete(`Delete the simulation of ${title(simulation)}?`)) return
    await attempt(async () => {
      await request(`${simulations}/${simulation.id}`, {method: 'DELETE'}, session.csrfToken)
      const [latest] = await refresh()
      if (latest) await open(latest.id)
      else setShown(undefined)
    }, 'Could not delete the simulation.')
  }

  const target = (clusterId = '', applicationId = '') => {
    const cluster = state?.clusters.find(item => item.id === clusterId)
    const application = state?.applications.find(item => item.id === applicationId)
    return cluster && application && {cluster, application, profile: profileOf(state!, clusterId, applicationId)}
  }
  // The shown simulation can ask for the data it missed.
  const missing = shown && target(shown.settings.cluster?.id, shown.settings.application?.id)
  const improve = missing?.cluster.ready && !calibrating(missing.profile) ? () => setCalibration({clusterId: missing.cluster.id, applicationId: missing.application.id, load: shown!.settings.load, hpa: shown!.settings.hpa}) : undefined
  const calibrated = calibration && target(calibration.clusterId, calibration.applicationId)

  return <>{confirmationDialog}
    {calibration && calibrated && <CalibrationDialog {...calibrated} hpa={calibration.hpa} load={calibrationLoad(calibration.load, calibrated.profile?.profile?.coverage.load)} minutes={state!.calibrationMinutes} start={startCalibration} close={() => setCalibration(undefined)} />}
    <ResourceListHeading title="Simulator" icon="autoscaler" badge={<BetaBadge />} action={saved && saved.length > 0 && <label className="simulator-saved"><span className="visually-hidden">Saved simulations</span>
      <select value={shown?.id ?? ''} disabled={Boolean(running)} onChange={event => void attempt(() => open(event.target.value), 'Could not open the simulation.')}>
        {shown && !saved.some(item => item.id === shown.id) && <option value={shown.id}>{title(shown)}</option>}
        {saved.map(item => <option key={item.id} value={item.id}>{title(item)}</option>)}
      </select></label>} />
    <p className="simulator-about">Try an autoscaler of the Catalog on a simulated cluster, before a real experiment. This is a beta version: use it to compare autoscalers, and confirm with a real run.</p>
    <ErrorFeedback message={error} />
    {state && !state.available && <p className="connection-notice" role="status">The simulator is not running. Check its container on the KubePhos server; saved simulations stay available.</p>}
    {!state && !error && <p role="status">Loading the simulator…</p>}
    {state && <div className="simulator"><div className="simulator-layout">
      <SimulatorForm state={state} running={running ? shown : undefined} start={start} stop={stop} calibrate={setCalibration} />
      <SimulatorResult simulation={shown} reference={state.reference} remove={remove} calibrate={improve} />
    </div></div>}
  </>
}
