// Date helpers shared by the toolbar, the dialogs and the week range.
//
// The grid itself is FullCalendar's timeGrid week view (see calendarOptions.js),
// so column count, all-day row and read-only rules live there, not here.

function pad(n) {
  return n < 10 ? `0${n}` : `${n}`
}

export function toDateKey(value) {
  const d = value instanceof Date ? value : new Date(value)
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

function startOfWeek(value) {
  const d = new Date(value instanceof Date ? value.getTime() : value)
  d.setHours(0, 0, 0, 0)
  const dow = (d.getDay() + 6) % 7 // Monday = 0
  d.setDate(d.getDate() - dow)
  return d
}

// weekRangeMs returns the [start, end) instants of a Monday-first week.
export function weekRangeMs(anchor) {
  const start = startOfWeek(anchor)
  const end = new Date(start.getTime())
  end.setDate(start.getDate() + 7)
  return { startMs: start.getTime(), endMs: end.getTime() }
}

// formatTime renders HH:MM from epoch ms.
export function formatTime(ms) {
  const d = new Date(ms)
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`
}
