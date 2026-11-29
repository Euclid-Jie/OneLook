import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { formatTime, toDateKey, weekRangeMs } from '../src/lib/weekView.js'
import {
  dayHeaderHTML,
  dayHeaderModel,
  dayLoads,
  formatRangeLabel,
  formatSyncTime,
  loadLabel,
  loadPercent,
} from '../src/lib/weekView.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')

test('week range is Monday 00:00 .. next Monday', () => {
  // 2026-12-02 is a Wednesday; its week starts on Monday 2026-11-30.
  const wednesday = new Date(2026, 11, 2, 15, 0, 0)
  const { startMs, endMs } = weekRangeMs(wednesday)
  assert.equal(toDateKey(startMs), '2026-11-30')
  assert.equal(toDateKey(endMs), '2026-12-07')
  assert.equal(new Date(startMs).getHours(), 0)
  assert.equal((endMs - startMs) / (24 * 3600 * 1000), 7)
  // Idempotent on the Monday itself.
  assert.equal(toDateKey(weekRangeMs(startMs).startMs), '2026-11-30')
})

test('formatTime renders HH:MM', () => {
  const at = new Date(2026, 11, 1, 9, 5, 0).getTime()
  assert.equal(formatTime(at), '09:05')
})

test('WeekCalendar.vue renders the week through FullCalendar timegrid', () => {
  const calendar = src('src', 'components', 'WeekCalendar.vue')
  assert.match(calendar, /import FullCalendar from '@fullcalendar\/vue3'/)
  assert.match(calendar, /buildCalendarOptions/)
  assert.match(calendar, /data-testid="week-calendar"/)
  // The option factory owns the plugins, the Monday-first 7-day week and the
  // editable rules (external events are read-only).
  const optionsModule = src('src', 'lib', 'calendarOptions.js')
  assert.match(optionsModule, /@fullcalendar\/timegrid/)
  assert.match(optionsModule, /@fullcalendar\/interaction/)
  assert.ok(optionsModule.includes('allDaySlot: true'))
  assert.ok(optionsModule.includes("initialView: CALENDAR_VIEW"))
  assert.ok(optionsModule.includes('firstDay: 1'))
})

test('styles declare the read-only external style and the calendar shell', () => {
  const css = src('src', 'styles.css')
  assert.ok(css.includes('.week-calendar'))
  assert.ok(css.includes('.ol-event-external'))
  assert.ok(css.includes('.ol-event-local'))
  // External events are no longer italic grey: the calendar colour paints a rail.
  assert.ok(css.includes('border-width: 0 0 0 3px'))
})

test('the toolbar range reads 12.15 – 12.21 and the sync stamp is a clock', () => {
  const start = new Date(2026, 11, 15).getTime()
  const end = new Date(2026, 11, 22).getTime()
  assert.equal(formatRangeLabel(start, end), '12.15 – 12.21')
  assert.equal(formatRangeLabel(0, 0), '')
  assert.equal(formatRangeLabel(end, start), '')

  assert.equal(formatSyncTime(0), '')
  assert.equal(formatSyncTime(NaN), '')
  assert.equal(formatSyncTime(new Date(2026, 11, 15, 9, 4).getTime()), '09:04')
})

test('dayLoads counts timed minutes per day and clips overnight events', () => {
  const day = (d, h, m = 0) => new Date(2026, 11, d, h, m).getTime()
  const loads = dayLoads([
    { startMs: day(15, 9), endMs: day(15, 11), allDay: false }, // 120
    { startMs: day(15, 13), endMs: day(15, 13, 30), allDay: false }, // +30
    { startMs: day(16, 10), endMs: day(16, 10, 45), allDay: false }, // 45
    // Crossing midnight: one hour on each side of the day boundary.
    { startMs: day(17, 23), endMs: day(18, 0), allDay: false },
    { startMs: day(18, 0), endMs: day(18, 1), allDay: false },
    // All-day plans carry no clock time.
    { startMs: day(19, 0), endMs: day(20, 0), allDay: true },
    // Junk never throws and never counts.
    null,
    { startMs: 'x', endMs: 1 },
    { startMs: day(20, 10), endMs: day(20, 10), allDay: false },
  ])
  assert.equal(loads.minutes.get('2026-12-15'), 150)
  assert.equal(loads.minutes.get('2026-12-16'), 45)
  assert.equal(loads.minutes.get('2026-12-17'), 60)
  assert.equal(loads.minutes.get('2026-12-18'), 60)
  assert.equal(loads.minutes.has('2026-12-19'), false)
  // All-day plans are counted separately, not as clock time.
  assert.equal(loads.allDay.get('2026-12-19'), 1)
  assert.equal(loads.minutes.has('2026-12-20'), false)
  assert.equal(loads.maxMinutes, 150)

  assert.deepEqual(dayLoads(undefined).minutes.size, 0)
})

test('the load strip is relative to the busiest day and keeps a visible minimum', () => {
  assert.equal(loadPercent(0, 120), 0)
  assert.equal(loadPercent(60, 0), 0)
  assert.equal(loadPercent(120, 120), 100)
  assert.equal(loadPercent(60, 120), 50)
  // One short meeting in an almost empty week still draws a bar.
  assert.equal(loadPercent(5, 600), 6)
  assert.equal(loadPercent(900, 600), 100)

  assert.equal(loadLabel(0), '')
  assert.equal(loadLabel(30), '0.5h')
  assert.equal(loadLabel(120), '2h')
  assert.equal(loadLabel(150), '2.5h')
})

test('dayHeaderModel + dayHeaderHTML carry the weekday, date and load', () => {
  const date = new Date(2026, 11, 17, 12, 0, 0) // Thursday
  const model = dayHeaderModel(date, { minutes: 150, maxMinutes: 300, allDayCount: 1, isToday: true })
  assert.equal(model.weekday, '周四')
  assert.equal(model.day, 17)
  assert.equal(model.month, 12)
  assert.equal(model.isToday, true)
  assert.equal(model.loadPercent, 50)
  assert.equal(model.loadLabel, '2.5h')
  assert.equal(model.loadTitle, '已排 2.5h · 全天 1 项')

  const html = dayHeaderHTML(model)
  assert.match(html, /class="ol-day is-today"/)
  assert.match(html, /周四/)
  assert.match(html, /class="ol-day-num">17</)
  assert.match(html, /12月/)
  assert.match(html, /已排 2.5h · 全天 1 项/)
  assert.match(html, /width:50%/) // the bar is inline-styled from the model

  // An empty day has no hours label and an empty bar.
  const empty = dayHeaderModel(date, { minutes: 0, maxMinutes: 300 })
  assert.equal(empty.hasLoad, false)
  assert.equal(empty.loadPercent, 0)
  assert.doesNotMatch(dayHeaderHTML(empty), /ol-day-hours/)
  assert.match(dayHeaderHTML(empty), /width:0%/)
  // All-day only: no bar, but the header still says what the day holds.
  const allDayOnly = dayHeaderModel(date, { allDayCount: 2 })
  assert.equal(allDayOnly.loadTitle, '全天 2 项')
  assert.equal(allDayOnly.loadPercent, 0)
  assert.doesNotMatch(dayHeaderHTML(allDayOnly), /ol-day-hours/)
  assert.match(dayHeaderHTML(allDayOnly), /全天 2 项/)
  assert.equal(dayHeaderModel(new Date('nope')), null)
  assert.equal(dayHeaderHTML(null), '')
})
