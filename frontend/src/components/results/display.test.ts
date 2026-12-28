import {expect, it} from 'vitest'
import {formatClock} from './display'

it('writes a time from the start, in days beyond the first', () => {
  expect([65, 3600, 86_399, 86_400, 100_800, 30 * 86_400].map(formatClock)).toEqual(['1:05', '1:00:00', '23:59:59', '1d', '1d 04:00', '30d'])
})
