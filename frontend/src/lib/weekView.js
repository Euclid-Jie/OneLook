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

// formatRangeLabel renders the week range of the toolbar: 12.15 – 12.21.
export function formatRangeLabel(startMs, endMs) {
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs) return ''
  const start = new Date(startMs)
  const last = new Date(endMs - 1)
  const left = `${start.getMonth() + 1}.${start.getDate()}`
  const right = `${last.getMonth() + 1}.${last.getDate()}`
  return `${left} – ${right}`
}

// formatSyncTime renders the "last synced at" clock of the toolbar ("" = never).
export function formatSyncTime(ms) {
  const value = Number(ms)
  if (!Number.isFinite(value) || value <= 0) return ''
  return formatTime(value)
}

// SCROLL_TIME_DEFAULT is the landing spot for weeks without an early meeting.
export const SCROLL_TIME_DEFAULT = '08:00:00'
const SCROLL_PADDING_MINUTES = 30
const SCROLL_SLOT_MINUTES = 30

// scrollTimeFor picks the initial scroll of one week: earliest timed occurrence
// minus half an hour, rounded down to the 30-minute slot; it never scrolls past
// 08:00, so weeks that start late keep the old default. Occurrences starting
// outside [range.startMs, range.endMs) are ignored — an overnight event from the
// previous Sunday must not pull the grid to 23:00.
export function scrollTimeFor(occurrences, range = null) {
  let earliest = null
  for (const occurrence of Array.isArray(occurrences) ? occurrences : []) {
    if (!occurrence || occurrence.allDay) continue
    const startMs = Number(occurrence.startMs)
    if (!Number.isFinite(startMs)) continue
    if (range && (startMs < range.startMs || startMs >= range.endMs)) continue
    const date = new Date(startMs)
    const minutes = date.getHours() * 60 + date.getMinutes()
    earliest = earliest === null ? minutes : Math.min(earliest, minutes)
  }
  if (earliest === null) return SCROLL_TIME_DEFAULT
  const target =
    Math.floor((earliest - SCROLL_PADDING_MINUTES) / SCROLL_SLOT_MINUTES) * SCROLL_SLOT_MINUTES
  const clamped = Math.max(0, Math.min(8 * 60, target))
  return `${pad(Math.floor(clamped / 60))}:${pad(clamped % 60)}:00`
}

// WEEKDAY_LABELS is Monday-first, like the grid itself.
export const WEEKDAY_LABELS = ['周一', '周二', '周三', '周四', '周五', '周六', '周日']

// dayLoads buckets timed occurrences into local calendar days, clipping events
// that cross midnight. All-day events carry no clock time but are counted per
// day, so a header can still say "全天 1 项". It returns
// { minutes: Map(dateKey -> minutes), allDay: Map(dateKey -> count), maxMinutes }
// and feeds the load strip of the day headers.
export function dayLoads(occurrences) {
  const minutes = new Map()
  const allDay = new Map()
  for (const occurrence of Array.isArray(occurrences) ? occurrences : []) {
    if (!occurrence) continue
    const start = Number(occurrence.startMs)
    if (occurrence.allDay) {
      if (!Number.isFinite(start)) continue
      const key = toDateKey(start)
      allDay.set(key, (allDay.get(key) || 0) + 1)
      continue
    }
    const end = Number(occurrence.endMs)
    if (!Number.isFinite(start) || !Number.isFinite(end) || end <= start) continue
    let cursor = start
    // A single occurrence never spans more than a month; the guard stops a
    // corrupt payload from looping forever.
    for (let guard = 0; cursor < end && guard < 32; guard += 1) {
      const dayStart = new Date(cursor)
      dayStart.setHours(0, 0, 0, 0)
      const dayEnd = new Date(dayStart.getTime())
      dayEnd.setDate(dayEnd.getDate() + 1)
      const pieceEnd = Math.min(end, dayEnd.getTime())
      const key = toDateKey(dayStart.getTime())
      minutes.set(key, (minutes.get(key) || 0) + Math.round((pieceEnd - cursor) / 60000))
      cursor = pieceEnd
    }
  }
  let maxMinutes = 0
  for (const value of minutes.values()) maxMinutes = Math.max(maxMinutes, value)
  return { minutes, allDay, maxMinutes }
}

// loadPercent is the fill of the load bar. A day with any load keeps a visible
// minimum, otherwise a light week would draw a bar so thin it reads as zero.
export function loadPercent(minutes, maxMinutes) {
  const value = Number(minutes) || 0
  const max = Number(maxMinutes) || 0
  if (value <= 0 || max <= 0) return 0
  return Math.min(100, Math.max(6, Math.round((value / max) * 100)))
}

// loadLabel renders booked clock time ("2.5h"); "" when the day is empty.
export function loadLabel(minutes) {
  const value = Number(minutes) || 0
  if (value <= 0) return ''
  const hours = value / 60
  return `${Number.isInteger(hours) ? hours : hours.toFixed(1)}h`
}

// dayHeaderModel is everything the custom day header renders: the date, today's
// mark and the load strip. Pure data, so the header can be asserted in node.
export function dayHeaderModel(
  date,
  { minutes = 0, maxMinutes = 0, allDayCount = 0, isToday = false } = {},
) {
  const d = date instanceof Date ? date : new Date(date)
  if (Number.isNaN(d.getTime())) return null
  const minutesValue = Math.max(0, Number(minutes) || 0)
  const allDayValue = Math.max(0, Number(allDayCount) || 0)
  const parts = []
  if (minutesValue > 0) parts.push(`已排 ${loadLabel(minutesValue)}`)
  if (allDayValue > 0) parts.push(`全天 ${allDayValue} 项`)
  return {
    weekday: WEEKDAY_LABELS[(d.getDay() + 6) % 7],
    day: d.getDate(),
    month: d.getMonth() + 1,
    isToday: Boolean(isToday),
    loadPercent: loadPercent(minutesValue, maxMinutes),
    loadLabel: loadLabel(minutesValue),
    loadTitle: parts.length ? parts.join(' · ') : '没有排期',
    hasLoad: minutesValue > 0,
  }
}

// escapeHTML keeps the custom header markup safe even though every value above
// is a number or a fixed label.
export function escapeHTML(value) {
  return String(value).replace(/[&<>"']/g, (ch) => {
    switch (ch) {
      case '&': return '&amp;'
      case '<': return '&lt;'
      case '>': return '&gt;'
      case '"': return '&quot;'
      default: return '&#39;'
    }
  })
}

// dayHeaderHTML renders one day header. The load bar is the page's signature:
// a week answers "how full is each day" before the grid is even read.
export function dayHeaderHTML(model) {
  if (!model) return ''
  const today = model.isToday ? ' is-today' : ''
  const bar =
    `<span class="ol-day-load" title="${escapeHTML(model.loadTitle)}">` +
    `<i style="width:${model.loadPercent}%"></i></span>`
  const hours = model.hasLoad ? `<span class="ol-day-hours">${escapeHTML(model.loadLabel)}</span>` : ''
  return (
    `<div class="ol-day${today}" title="${escapeHTML(model.loadTitle)}">` +
    `<span class="ol-day-week">${escapeHTML(model.weekday)}</span>` +
    `<span class="ol-day-row"><span class="ol-day-num">${model.day}</span>` +
    `<span class="ol-day-month">${model.month}月</span></span>` +
    `<span class="ol-day-strip">${bar}${hours}</span>` +
    '</div>'
  )
}
