import {useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent} from 'react'

const step = 32

// The left edge of the docked window: dragged, or moved with the arrow keys, it gives the
// window or the page more room, and a double click gives back the usual width. The page's
// CSS keeps both wide enough to use, so the width kept is the one the window ends up with.
// While dragging, the width goes straight to the page, and is kept once the edge is let go.
export function DockEdge({width, resize}: {width: number | null; resize: (width: number | null) => void}) {
  const edge = useRef<HTMLDivElement>(null)
  const [shown, setShown] = useState(0)
  const root = document.documentElement
  const frame = () => edge.current?.parentElement?.getBoundingClientRect()
  const measure = () => Math.round(frame()?.width ?? 0)
  const preview = (next: number) => root.style.setProperty('--assistant-width', `${Math.round(next)}px`)
  useLayoutEffect(() => {
    if (width) preview(width)
    setShown(measure())
    return () => {root.style.removeProperty('--assistant-width')}
  }, [width])
  const keep = () => {
    const next = measure()
    setShown(next)
    resize(next)
  }

  const drag = (event: PointerEvent<HTMLDivElement>) => {
    const right = frame()?.right
    if (event.button !== 0 || right === undefined) return
    event.preventDefault()
    const target = event.currentTarget
    const move = (moved: globalThis.PointerEvent) => preview(right - moved.clientX)
    const end = () => {
      target.removeEventListener('pointermove', move)
      target.removeEventListener('pointerup', end)
      target.removeEventListener('pointercancel', end)
      delete root.dataset.assistantResizing
      keep()
    }
    target.setPointerCapture(event.pointerId)
    target.addEventListener('pointermove', move)
    target.addEventListener('pointerup', end)
    target.addEventListener('pointercancel', end)
    root.dataset.assistantResizing = ''
  }
  const keyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const by = {ArrowLeft: step, ArrowRight: -step}[event.key]
    if (!by) return
    event.preventDefault()
    preview(measure() + by)
    keep()
  }

  return <div ref={edge} className="assistant-resize" role="separator" aria-orientation="vertical" aria-label="Resize the window" title="Drag to resize, double-click for the usual width"
    tabIndex={0} aria-valuenow={shown} aria-valuetext={`${shown} pixels wide`} onPointerDown={drag} onKeyDown={keyDown} onDoubleClick={() => resize(null)} />
}
