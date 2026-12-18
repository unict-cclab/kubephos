// New Year easter egg: on 31 December the overview counts down to midnight, then, and all
// day on 1 January, it wishes a happy new year. Everything lives in this folder; to remove
// it, delete the folder and its import in main.tsx. To see it on any other day add
// ?season=new-year-eve or ?season=new-year to the address. The styles load only when they
// are needed, so the rest of the year they cost nothing.

export function newYearMoment(date: Date): 'eve' | 'day' | undefined {
  if (date.getMonth() === 11 && date.getDate() === 31) return 'eve'
  if (date.getMonth() === 0 && date.getDate() === 1) return 'day'
}

// The year that begins, or that has just begun.
export const celebratedYear = (date: Date) => date.getMonth() === 0 ? date.getFullYear() : date.getFullYear() + 1

// Hours, minutes and seconds, as the countdown shows them: "03 25 09".
export function countdown(milliseconds: number): string {
  const seconds = Math.ceil(milliseconds / 1000)
  return [seconds / 3600, seconds / 60 % 60, seconds % 60].map(part => String(Math.floor(part)).padStart(2, '0')).join(' ')
}

export function applyNewYear(search = window.location.search) {
  const now = new Date()
  const forced = new URLSearchParams(search).get('season')
  const moment = forced === 'new-year-eve' ? 'eve' : forced === 'new-year' ? 'day' : newYearMoment(now)
  if (!moment) return
  const root = document.documentElement
  root.dataset.newYear = moment
  root.style.setProperty('--new-year', `"${celebratedYear(now)}"`)
  void import('./new-year.css')
  if (moment === 'day') return
  const midnight = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1).getTime()
  const tick = () => {
    const left = midnight - Date.now()
    if (left <= 0) {
      root.dataset.newYear = 'day'
      return
    }
    root.style.setProperty('--new-year-countdown', `"${countdown(left)}"`)
    // The next whole second, so that none is skipped.
    window.setTimeout(tick, left % 1000 || 1000)
  }
  tick()
}

applyNewYear()
