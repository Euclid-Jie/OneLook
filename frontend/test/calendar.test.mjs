// AC-11 (part 1): FullCalendar contract.
//
// The week grid is driven by src/lib/calendarOptions.js, so the plugin
// registration, the editable rules and the drop → binding mapping can be
// asserted in plain node without a DOM.

import { test } from 'node:test'
import assert from 'node:assert/strict'

import { buildCalendarOptions, CALENDAR_PLUGINS, CALENDAR_VIEW } from '../src/lib/calendarOptions.js'
import {
  DRAG_BINDINGS,
  MENU_ITEMS,
  createDraftFromClick,
  dropIntent,
  isDefaultSlot,
  menuItemsFor,
  toCalendarEvent,
} from '../src/lib/calendarModel.js'

const T0 = new Date(2026, 2, 4, 9, 0, 0).getTime() // 2026-03-04 09:00 local
const HALF_HOUR = 30 * 60 * 1000

const localOccurrence = {
  id: 'occ-1',
  seriesId: 'series-1',
  title: '更新净值',
  startMs: T0,
  endMs: T0 + HALF_HOUR,
  defaultStartMs: T0,
  defaultEndMs: T0 + HALF_HOUR,
  allDay: false,
  status: 'active',
  source: 'local',
  readOnly: false,
}

const externalOccurrence = {
  id: 'ext-1-1',
  seriesId: '',
  title: '外部会议',
  startMs: T0,
  endMs: T0 + HALF_HOUR,
  defaultStartMs: 0,
  defaultEndMs: 0,
  allDay: false,
  status: 'external',
  source: 'wecom',
  calendarId: 'cal-1',
  readOnly: true,
}

function stubHandlers() {
  const calls = []
  return {
    calls,
    handlers: {
      overrideOccurrence: (id, payload) => calls.push({ name: 'override', id, payload }),
      resetOccurrence: (id) => calls.push({ name: 'reset', id }),
      openMenu: (payload) => calls.push({ name: 'menu', payload }),
      openDetail: (occurrence) => calls.push({ name: 'detail', occurrence }),
      createAt: (draft) => calls.push({ name: 'create', draft }),
      rangeChange: (range) => calls.push({ name: 'range', range }),
    },
  }
}

test('timegrid + interaction plugins are registered', () => {
  assert.equal(CALENDAR_PLUGINS.length, 2)
  const names = CALENDAR_PLUGINS.map((plugin) => plugin.name).sort()
  assert.deepEqual(names, ['@fullcalendar/interaction', '@fullcalendar/timegrid'])

  const options = buildCalendarOptions()
  assert.equal(options.plugins.length, 2)
  assert.ok(options.plugins.includes(CALENDAR_PLUGINS[0]))
  assert.ok(options.plugins.includes(CALENDAR_PLUGINS[1]))
})

test('week view is a 7-column timegrid with an all-day row', () => {
  const options = buildCalendarOptions()
  assert.equal(options.initialView, CALENDAR_VIEW)
  assert.equal(options.initialView, 'timeGridWeek')
  assert.equal(options.firstDay, 1) // Monday, like PLAN 8.1
  assert.equal(options.allDaySlot, true)
  assert.equal(options.headerToolbar, false)
  assert.equal(options.slotDuration, '00:30:00')
})

test('external events are read-only and never editable', () => {
  const event = toCalendarEvent(externalOccurrence)
  assert.equal(event.editable, false)
  assert.equal(event.durationEditable, false)
  assert.equal(event.startEditable, false)
  assert.equal(event.extendedProps.readOnly, true)
  assert.ok(event.classNames.includes('ol-event-external'))

  const local = toCalendarEvent(localOccurrence)
  assert.equal(local.editable, true)
  assert.equal(local.durationEditable, true)
  assert.equal(local.startEditable, true)
  assert.equal(local.extendedProps.readOnly, false)

  // A defensive guard on top of the per-event flags.
  const options = buildCalendarOptions()
  assert.equal(options.eventAllow({}, { extendedProps: { occurrence: externalOccurrence } }), false)
  assert.equal(options.eventAllow({}, { extendedProps: { occurrence: localOccurrence } }), true)
})

test('dragging a local occurrence calls OverrideOccurrence with the new times', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [localOccurrence], handlers })

  const movedStart = new Date(2026, 2, 5, 14, 0, 0)
  const movedEnd = new Date(2026, 2, 5, 15, 0, 0)
  options.eventDrop({
    event: {
      extendedProps: { occurrence: localOccurrence },
      start: movedStart,
      end: movedEnd,
      allDay: false,
    },
    revert: () => calls.push({ name: 'revert' }),
  })

  assert.equal(calls.length, 1, 'exactly one binding must be called')
  const call = calls[0]
  assert.equal(call.name, 'override')
  assert.equal(call.id, localOccurrence.id)
  assert.deepEqual(call.payload, {
    startMs: movedStart.getTime(),
    endMs: movedEnd.getTime(),
    allDay: false,
  })
})

test('dropping back on the series default calls ResetOccurrence', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [localOccurrence], handlers })

  options.eventDrop({
    event: {
      extendedProps: { occurrence: localOccurrence },
      start: new Date(localOccurrence.defaultStartMs),
      end: new Date(localOccurrence.defaultEndMs),
      allDay: false,
    },
    revert: () => calls.push({ name: 'revert' }),
  })

  assert.deepEqual(calls, [{ name: 'reset', id: localOccurrence.id }])
})

test('an all-day drop back on its own day resets instead of overriding', () => {
  const allDay = {
    ...localOccurrence,
    allDay: true,
    startMs: new Date(2026, 2, 4).getTime(),
    endMs: new Date(2026, 2, 5).getTime(),
    defaultStartMs: new Date(2026, 2, 4).getTime(),
    defaultEndMs: new Date(2026, 2, 5).getTime(),
  }
  assert.equal(
    isDefaultSlot(allDay, {
      startMs: new Date(2026, 2, 4).getTime(),
      endMs: new Date(2026, 2, 5).getTime(),
      allDay: true,
    }),
    true,
  )
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [allDay], handlers })
  options.eventDrop({
    event: {
      extendedProps: { occurrence: allDay },
      start: new Date(2026, 2, 4),
      end: new Date(2026, 2, 5),
      allDay: true,
    },
    revert: () => {},
  })
  assert.deepEqual(calls, [{ name: 'reset', id: allDay.id }])
})

test('moving an all-day occurrence keeps its one-day length', () => {
  const allDay = {
    ...localOccurrence,
    allDay: true,
    startMs: new Date(2026, 2, 4).getTime(),
    endMs: new Date(2026, 2, 5).getTime(),
    defaultStartMs: new Date(2026, 2, 4).getTime(),
    defaultEndMs: new Date(2026, 2, 5).getTime(),
  }
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [allDay], handlers })
  // FullCalendar omits `end` for a single-day all-day event.
  options.eventDrop({
    event: {
      extendedProps: { occurrence: allDay },
      start: new Date(2026, 2, 6),
      end: null,
      allDay: true,
    },
    revert: () => calls.push({ name: 'revert' }),
  })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'override')
  assert.deepEqual(calls[0].payload, {
    startMs: new Date(2026, 2, 6).getTime(),
    endMs: new Date(2026, 2, 7).getTime(),
    allDay: true,
  })
})

test('external events never reach a drag handler', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [externalOccurrence], handlers })
  options.eventDrop({
    event: {
      extendedProps: { occurrence: externalOccurrence },
      start: new Date(T0 + 7 * 3600 * 1000),
      end: new Date(T0 + 8 * 3600 * 1000),
      allDay: false,
    },
    revert: () => calls.push({ name: 'revert' }),
  })
  assert.deepEqual(calls, [{ name: 'revert' }])
})

test('dropIntent picks the binding and payload', () => {
  const home = dropIntent(localOccurrence, {
    startMs: localOccurrence.defaultStartMs,
    endMs: localOccurrence.defaultEndMs,
    allDay: false,
  })
  assert.equal(home.method, DRAG_BINDINGS.reset)
  assert.deepEqual(home.args, [localOccurrence.id])

  const away = dropIntent(localOccurrence, { startMs: T0 + 3600 * 1000, endMs: T0 + 7200 * 1000, allDay: false })
  assert.equal(away.method, DRAG_BINDINGS.override)
  assert.deepEqual(away.args[1], { startMs: T0 + 3600 * 1000, endMs: T0 + 7200 * 1000, allDay: false })
})

test('clicking a local occurrence opens the five-item menu', () => {
  assert.equal(MENU_ITEMS.length, 5)
  const labels = MENU_ITEMS.map((item) => item.label)
  assert.deepEqual(labels, ['编辑本次', '编辑整个系列', '跳过本次', '恢复本次', '删除整个系列'])

  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [localOccurrence], handlers })
  options.eventClick({
    event: { extendedProps: { occurrence: localOccurrence } },
    jsEvent: { clientX: 120, clientY: 240 },
  })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'menu')
  assert.equal(calls[0].payload.occurrence.id, localOccurrence.id)
  assert.equal(calls[0].payload.x, 120)
  assert.equal(calls[0].payload.y, 240)

  // The menu always offers five items; skip/restore mirror the status.
  assert.equal(menuItemsFor(localOccurrence).length, 5)
  const activeItems = menuItemsFor(localOccurrence)
  assert.equal(activeItems.find((i) => i.id === 'skip').disabled, false)
  assert.equal(activeItems.find((i) => i.id === 'restore').disabled, true)
  const skippedItems = menuItemsFor({ ...localOccurrence, status: 'skipped' })
  assert.equal(skippedItems.find((i) => i.id === 'skip').disabled, true)
  assert.equal(skippedItems.find((i) => i.id === 'restore').disabled, false)
})

test('clicking an external event opens the read-only detail', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [externalOccurrence], handlers })
  options.eventClick({
    event: { extendedProps: { occurrence: externalOccurrence } },
    jsEvent: { clientX: 10, clientY: 10 },
  })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'detail')
  assert.equal(calls[0].occurrence.id, externalOccurrence.id)
})

test('clicking empty space pre-fills a new plan', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [localOccurrence], handlers })
  const date = new Date(2026, 2, 6, 10, 30, 0)
  options.dateClick({ date, allDay: false, dateStr: '2026-03-06', jsEvent: {} })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'create')
  assert.deepEqual(
    {
      startDate: calls[0].draft.startDate,
      defaultTime: calls[0].draft.defaultTime,
      durationMinutes: calls[0].draft.durationMinutes,
      allDay: calls[0].draft.allDay,
    },
    { startDate: '2026-03-06', defaultTime: '10:30', durationMinutes: 30, allDay: false },
  )

  // An all-day click keeps the day but drops the time.
  const allDayDraft = createDraftFromClick({ date: new Date(2026, 2, 6), allDay: true })
  assert.equal(allDayDraft.allDay, true)
  assert.equal(allDayDraft.defaultTime, '')
  assert.equal(allDayDraft.startDate, '2026-03-06')
})

test('the visible range is reported back so the store can fetch it', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ handlers })
  const start = new Date(2026, 2, 2)
  const end = new Date(2026, 2, 9)
  options.datesSet({ view: { currentStart: start, currentEnd: end } })
  assert.deepEqual(calls, [{ name: 'range', range: { startMs: start.getTime(), endMs: end.getTime() } }])
})
