import {Children, forwardRef, isValidElement, useId, useImperativeHandle, useLayoutEffect, useRef, useState, type ReactElement, type ReactNode, type TableHTMLAttributes} from 'react'
import './PaginatedTable.css'

// Keep rows mounted so changing pages preserves edits and selection. Measure the
// semantic rows after rendering, including rows supplied by custom components.
export const PaginatedTable = forwardRef<HTMLTableElement, TableHTMLAttributes<HTMLTableElement>>(function PaginatedTable({children, onInvalidCapture, ...props}, ref) {
  const table = useRef<HTMLTableElement>(null)
  useImperativeHandle(ref, () => table.current!)
  const [page, setPage] = useState(0)
  const [size, setSize] = useState(10)
  const [count, setCount] = useState(0)
  const id = useId()
  const bodies = Children.toArray(children).filter(child => isValidElement(child) && child.type === 'tbody') as ReactElement<{children: ReactNode}>[]
  const signature = bodies.map(body => `${body.key}:${Children.toArray(body.props.children).filter(isValidElement).map(row => row.key).join(',')}`).join('|')
  const [previous, setPrevious] = useState(signature)
  if (previous !== signature) {setPrevious(signature); if (page !== 0) setPage(0)}
  const pages = Math.max(1, Math.ceil(count / size))
  const current = Math.min(page, pages - 1)
  useLayoutEffect(() => {
    const element = table.current
    if (!element) return
    // A table grouped by service keeps the group heading and its metrics together.
    const units: HTMLElement[] = element.tBodies.length > 1 ? Array.from(element.tBodies) : Array.from(element.tBodies[0]?.rows ?? [])
    setCount(units.length)
    const active = Math.min(page, Math.max(0, Math.ceil(units.length / size) - 1))
    units.forEach((unit, index) => {unit.hidden = index < active * size || index >= (active + 1) * size})
  }, [children, page, size])
  return <>
    <table {...props} ref={table} onInvalidCapture={event => {
      const element = event.currentTarget
      const units: HTMLElement[] = element.tBodies.length > 1 ? Array.from(element.tBodies) : Array.from(element.tBodies[0]?.rows ?? [])
      const position = units.findIndex(unit => unit.contains(event.target as Node))
      if (position >= 0) {units[position].hidden = false; setPage(Math.floor(position / size))}
      onInvalidCapture?.(event)
    }}>{children}</table>
    {count > 10 && <nav className="table-pagination" aria-label={`${props['aria-label'] ?? 'Table'} pagination`}>
      <label htmlFor={id}>{bodies.length > 1 ? 'Groups per page' : 'Rows per page'} <select id={id} value={size} onChange={event => {setSize(Number(event.target.value)); setPage(0)}}>{[10,25,50,100].map(value => <option key={value} value={value}>{value}</option>)}</select></label>
      <span role="status">{current * size + 1}–{Math.min((current + 1) * size, count)} of {count}</span>
      <button type="button" className="button secondary compact" disabled={current === 0} onClick={() => setPage(current - 1)}>Previous</button>
      <button type="button" className="button secondary compact" disabled={current + 1 >= pages} onClick={() => setPage(current + 1)}>Next</button>
    </nav>}
  </>
})
