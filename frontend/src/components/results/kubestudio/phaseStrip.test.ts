import {expect, it} from 'vitest'
import type {ModelPanel} from './figureModel'
import {phaseBlocks} from './phaseStrip'

const phase = (x: number, x2: number, label: string, written = false) => ({kind: 'span', axis: 'left', x, x2, label, written, source: 'phase', color: '#555555'})
const blocks = (...annotations: unknown[]) => phaseBlocks({annotations, x: {scale: {lower: 0, upper: 40}}} as unknown as ModelPanel, {left: 10, right: 410}, {font: 'serif', fontSize: 8}).map(({from, to, label}) => [from, to, label])

it('gives each phase its block, with the label only where it fits', () => {
  expect(blocks(phase(0, 4, '100'), phase(4, 5, '100→271'), phase(5, 6, 'My own text', true))).toEqual([[10, 50, '100'], [50, 60, undefined], [60, 70, 'My own text']])
})

it('cuts the phases at the edges of the plot', () => {
  expect(blocks(phase(-10, 4, '100'), phase(30, 60, '271'), phase(50, 60, '5'))).toEqual([[10, 50, '100'], [310, 410, '271']])
})
