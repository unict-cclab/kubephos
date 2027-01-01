import {ExplainedError} from '../errors/ExplainedError'
import {gib, type AIServer} from './settings'

type Step = AIServer['steps'][number]

const stepLabel: Record<string, string> = {succeeded: 'Done', running: 'In progress', failed: 'Failed', canceled: 'Stopped'}

// The AI server KubePhos created for Angelo: what it runs on, how its setup is going,
// and what protects it.
export function ServerCard({server, model, enabled, busy, onEnable, onRetry, onDelete}: {server: AIServer; model?: string; enabled: boolean; busy: boolean; onEnable: (enabled: boolean) => void; onRetry: () => void; onDelete: () => void}) {
  const ready = server.status === 'connected'
  return <section className="assistant-server" aria-label={`AI server ${server.name}`} data-status={server.status}>
    <header>
      <span className="assistant-server-icon"><ServerGlyph /></span>
      <span><strong>{server.name}</strong><span>{server.address} · {server.node}</span></span>
    </header>
    <dl className="assistant-server-specs">
      <div><dt>CPU</dt><dd>{server.cores} cores</dd></div>
      <div><dt>Memory</dt><dd>{gib(server.memoryMiB)}</dd></div>
      <div><dt>Disk</dt><dd>{server.diskGiB} GiB</dd></div>
      <div><dt>Model</dt><dd>{model}</dd></div>
    </dl>
    {server.status === 'preparing' && <ol className="assistant-steps" aria-label="Setup progress">{server.steps.map(step => <SetupStep key={step.title} step={step} />)}</ol>}
    {server.status === 'failed' && <div className="assistant-server-error" role="alert"><strong>The setup did not complete.</strong><ExplainedError message={server.error || 'Open the infrastructure operations for details.'} /><p>Retry to set it up again with the same settings, or delete it and create it with another size.</p></div>}
    <ul className="assistant-protections" aria-label="Protections">
      <li>Reachable only from KubePhos</li>
      <li>TLS with a pinned certificate</li>
      <li>API key required</li>
      <li>Verified downloads</li>
    </ul>
    <div className="dialog-actions">
      {ready && <label className="checkbox-field"><input type="checkbox" checked={enabled} disabled={busy} onChange={event => onEnable(event.target.checked)} />Let users chat with Angelo</label>}
      {server.status === 'failed' && <button type="button" className="button primary" disabled={busy} onClick={onRetry}>Retry</button>}
      <button type="button" className="button danger" disabled={busy} onClick={onDelete}>Delete AI server</button>
    </div>
  </section>
}

// A setup step; a running one that reports its progress shows a bar and what it is doing.
function SetupStep({step}: {step: Step}) {
  const {progress} = step
  return <li data-status={step.status}>
    <span aria-hidden="true" />{step.title}<em>{progress ? `${progress.percent}%` : stepLabel[step.status] ?? 'Waiting'}</em>
    {progress && <div className="assistant-progress">
      <div role="progressbar" aria-label={step.title} aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress.percent} aria-valuetext={`${progress.percent}%: ${progress.detail}`}><i style={{width: `${progress.percent}%`}} /></div>
      <small>{progress.detail}</small>
    </div>}
  </li>
}

const ServerGlyph = () => <svg viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="7" rx="1.5" /><rect x="3" y="13" width="18" height="7" rx="1.5" /><path d="M7 7.5h.01M7 16.5h.01" /></svg>
