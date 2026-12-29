import {textWidth} from '../../../charts'
import type {FigureSettings} from '../figureSettings'
import type {ModelAnnotation, ModelPanel} from './figureModel'

// The load of each phase, in a strip above the plot. The figure and the exported scripts
// show the same labels.

// Height, space below, which keeps clear of the tick labels, and text size, in font sizes.
// The unit is written once, on the left.
export const phaseStrip = {height: 1.6, gap: .4, size: .78, unit: 'req/s'}

// label is missing when the phase is too short for it; what the user wrote always shows.
export interface PhaseBlock {item: ModelAnnotation; from: number; to: number; label?: string}

export const hasPhaseStrip = (panel: ModelPanel) => panel.annotations.some(item => item.kind === 'span')

export function phaseBlocks(panel: ModelPanel, {left, right}: {left: number; right: number}, {font, fontSize}: Pick<FigureSettings, 'font' | 'fontSize'>): PhaseBlock[] {
  const {lower, upper} = panel.x.scale
  const at = (value: number) => left + Math.min(1, Math.max(0, (value - lower) / (upper - lower))) * (right - left)
  return panel.annotations.filter(item => item.kind === 'span').flatMap(item => {
    const from = at(item.x!), to = at(item.x2!)
    if (to <= from) return []
    const fits = textWidth(item.label ?? '', fontSize * phaseStrip.size, font) + fontSize * .4 <= to - from
    return [{item, from, to, label: fits || item.written ? item.label : undefined}]
  })
}
