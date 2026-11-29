import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { formatTime, toDateKey, weekRangeMs } from '../src/lib/weekView.js'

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
  assert.ok(css.includes('font-style: italic'))
  assert.ok(css.includes('.ol-event-local'))
})
