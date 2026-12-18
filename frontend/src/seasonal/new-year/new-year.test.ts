import {afterEach, describe, expect, it, vi} from 'vitest'
import {applyNewYear, celebratedYear, countdown, newYearMoment} from '.'

const root = document.documentElement
const shown = () => root.style.getPropertyValue('--new-year-countdown')

afterEach(() => {
  vi.useRealTimers()
  delete root.dataset.newYear
  root.removeAttribute('style')
})

describe('New Year', () => {
  it('is on 31 December and 1 January of every year', () => {
    expect(newYearMoment(new Date(2026, 11, 30, 23, 59))).toBeUndefined()
    expect(newYearMoment(new Date(2026, 11, 31))).toBe('eve')
    expect(newYearMoment(new Date(2027, 0, 1, 23, 59))).toBe('day')
    expect(newYearMoment(new Date(2027, 0, 2))).toBeUndefined()
    expect(newYearMoment(new Date(2031, 11, 31))).toBe('eve')
    expect(celebratedYear(new Date(2026, 11, 31))).toBe(2027)
    expect(celebratedYear(new Date(2027, 0, 1))).toBe(2027)
  })

  it('writes the time left as hours, minutes and seconds', () => {
    expect(countdown(24 * 3600 * 1000)).toBe('24 00 00')
    expect(countdown((3 * 3600 + 25 * 60 + 9) * 1000)).toBe('03 25 09')
    expect(countdown(1)).toBe('00 00 01')
  })

  it('counts down to midnight, then wishes a happy new year', () => {
    vi.useFakeTimers({now: new Date(2026, 11, 31, 23, 59, 57, 400)})
    applyNewYear('')
    expect(root.dataset.newYear).toBe('eve')
    expect(root.style.getPropertyValue('--new-year')).toBe('"2027"')
    expect(shown()).toBe('"00 00 03"')
    vi.advanceTimersByTime(1000)
    expect(shown()).toBe('"00 00 02"')
    vi.advanceTimersByTime(1600)
    expect(root.dataset.newYear).toBe('day')
    expect(vi.getTimerCount()).toBe(0)
  })

  it('stays out of the way on other days, unless asked for with ?season', () => {
    vi.useFakeTimers({now: new Date(2026, 5, 10, 12)})
    applyNewYear('')
    expect(root.dataset.newYear).toBeUndefined()
    applyNewYear('?season=new-year')
    expect(root.dataset.newYear).toBe('day')
    applyNewYear('?season=new-year-eve')
    expect(root.dataset.newYear).toBe('eve')
    expect(shown()).toBe('"12 00 00"')
  })
})
