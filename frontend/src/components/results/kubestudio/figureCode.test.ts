import {expect, it} from 'vitest'
import {tex} from './figureCode'

it('escapes LaTeX special characters once, keeping the backslash escape intact', () => {
  expect(tex('C:\\data')).toBe('C:\\textbackslash{}data')
  expect(tex('50% & p_95 #1 $5 {x}')).toBe('50\\% \\& p\\_95 \\#1 \\$5 \\{x\\}')
  expect(tex('a~b^c')).toBe('a\\textasciitilde{}b\\textasciicircum{}c')
  expect(tex('2×3 · 4 − 1 – 2 — 3')).toBe('2$\\times$3 $\\cdot$ 4 - 1 -- 2 --- 3')
})
