// FullCalendar contract.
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
  chipLineCount,
  createDraftFromClick,
  dropIntent,
  eventChipHTML,
  isDefaultSlot,
  menuItemsFor,
  toCalendarEvent,
} from '../src/lib/calendarModel.js'
import { calendarColorMap, hexToRgba, swatchForCalendar } from '../src/lib/calendarColors.js'
import { dayLoads } from '../src/lib/weekView.js'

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
      openSeries: (occurrence) => calls.push({ name: 'series', occurrence }),
      openDetail: (occurrence) => calls.push({ name: 'detail', occurrence }),
      createAt: (draft) => calls.push({ name: 'create', draft }),
      rangeChange: (range) => calls.push({ name: 'range', range }),
    },
  }
}

// stubElement is the DOM slip FullCalendar hands to eventDidMount.
function stubElement() {
  const listeners = new Map()
  return {
    listeners,
    addEventListener: (type, fn) => listeners.set(type, fn),
    removeEventListener: (type, fn) => {
      if (listeners.get(type) === fn) listeners.delete(type)
    },
    fire: (type, ev) => listeners.get(type)?.(ev),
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
  assert.equal(options.firstDay, 1) // Monday first
  assert.equal(options.allDaySlot, true)
  assert.equal(options.headerToolbar, false)
  assert.equal(options.slotDuration, '00:30:00')
})

test('the grid opens at the earliest meeting of the week', () => {
  const at = (h, m = 0) => new Date(2026, 11, 1, h, m, 0).getTime()
  const event = (startMs) => ({
    ...localOccurrence,
    startMs,
    endMs: startMs + HALF_HOUR,
  })
  // 12-01 06:30 → open at 06:00 (30 minutes of context, floored to the slot).
  assert.equal(buildCalendarOptions({ occurrences: [event(at(6, 30))] }).scrollTime, '06:00:00')
  // Late weeks keep the 08:00 default.
  assert.equal(buildCalendarOptions({ occurrences: [event(at(9))] }).scrollTime, '08:00:00')
  // No timed occurrence at all (only all-day) → default.
  assert.equal(
    buildCalendarOptions({ occurrences: [{ ...event(at(6, 30)), allDay: true }] }).scrollTime,
    '08:00:00',
  )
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

test('left click on a local occurrence opens the whole series', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [localOccurrence], handlers })
  options.eventClick({
    event: { extendedProps: { occurrence: localOccurrence } },
    jsEvent: { button: 0, clientX: 120, clientY: 240 },
  })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'series')
  assert.equal(calls[0].occurrence.id, localOccurrence.id)
  assert.equal(calls[0].occurrence.seriesId, 'series-1')
})

test('right click on a local occurrence opens the five-item menu', () => {
  assert.equal(MENU_ITEMS.length, 5)
  const labels = MENU_ITEMS.map((item) => item.label)
  assert.deepEqual(labels, ['编辑本次', '编辑整个系列', '跳过本次', '恢复本次', '删除整个系列'])

  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [localOccurrence], handlers })
  const el = stubElement()
  options.eventDidMount({ el, event: { extendedProps: { occurrence: localOccurrence } } })
  assert.equal(calls.length, 0) // mounting a slip must not open anything

  let prevented = false
  el.fire('contextmenu', {
    clientX: 120,
    clientY: 240,
    preventDefault: () => {
      prevented = true
    },
  })
  assert.equal(prevented, true) // the WebView's own context menu stays away
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'menu')
  assert.equal(calls[0].payload.occurrence.id, localOccurrence.id)
  assert.equal(calls[0].payload.x, 120)
  assert.equal(calls[0].payload.y, 240)

  // Unmount detaches it again: FullCalendar reuses elements between renders.
  options.eventWillUnmount({ el })
  assert.equal(el.listeners.size, 0)
  el.fire('contextmenu', { clientX: 1, clientY: 1, preventDefault() {} })
  assert.equal(calls.length, 1)

  // The menu always offers five items; skip/restore mirror the status.
  assert.equal(menuItemsFor(localOccurrence).length, 5)
  const activeItems = menuItemsFor(localOccurrence)
  assert.equal(activeItems.find((i) => i.id === 'skip').disabled, false)
  assert.equal(activeItems.find((i) => i.id === 'restore').disabled, true)
  const skippedItems = menuItemsFor({ ...localOccurrence, status: 'skipped' })
  assert.equal(skippedItems.find((i) => i.id === 'skip').disabled, true)
  assert.equal(skippedItems.find((i) => i.id === 'restore').disabled, false)
})

test('an external event gets no menu at all', () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [externalOccurrence], handlers })
  const el = stubElement()
  options.eventDidMount({ el, event: { extendedProps: { occurrence: externalOccurrence } } })
  assert.equal(el.listeners.size, 0) // read-only: not even a contextmenu listener
  assert.equal(calls.length, 0)
})

test('the click that trails a drop or a resize opens nothing', async () => {
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [localOccurrence], handlers })
  const click = () =>
    options.eventClick({
      event: { extendedProps: { occurrence: localOccurrence } },
      jsEvent: { button: 0 },
    })

  for (const start of ['eventDragStart', 'eventResizeStart']) {
    options[start]()
    options[start.replace('Start', 'Stop')]()
    const before = calls.length
    click()
    assert.equal(calls.length, before, `${start} must swallow the trailing click`)
    await new Promise((resolve) => setTimeout(resolve, 0))
    click()
    assert.equal(calls[calls.length - 1].name, 'series') // and only that click
  }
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

// ------------------------------------------------- calendar colours (iCloud)

test('an external event wears the colour of its calendar', () => {
  const event = toCalendarEvent(externalOccurrence, { color: '#1BADF8' })
  assert.equal(event.extendedProps.calendarColor, '#1badf8')
  assert.equal(event.borderColor, '#1badf8') // the 3px rail
  assert.equal(event.backgroundColor, 'rgba(27, 173, 248, 0.14)') // the soft wash

  // Without a colour nothing is painted inline: the CSS chip takes over.
  const plain = toCalendarEvent(externalOccurrence)
  assert.equal(plain.backgroundColor, undefined)
  assert.equal(plain.extendedProps.calendarColor, '')

  // A local plan is always the one ink of the app, never a calendar colour.
  const local = toCalendarEvent(localOccurrence, { color: '#1badf8' })
  assert.equal(local.backgroundColor, undefined)
  assert.equal(local.borderColor, undefined)
})

test('the option factory resolves the calendar colour from the id', () => {
  const options = buildCalendarOptions({
    occurrences: [externalOccurrence],
    calendarColors: { 'cal-1': '#ff2968' },
  })
  const event = options.events[0]
  assert.equal(event.borderColor, '#ff2968')

  // A calendar that is missing from the map still gets its stable fallback.
  const fallback = buildCalendarOptions({ occurrences: [externalOccurrence] }).events[0]
  assert.equal(fallback.borderColor, swatchForCalendar('cal-1', ''))
})

test('calendarColorMap is defensive and never paints garbage', () => {
  assert.deepEqual(calendarColorMap(null), {})
  assert.deepEqual(calendarColorMap('nope'), {})
  const map = calendarColorMap([
    { id: 'a', color: '#FF2968FF' }, // not a hex the UI accepts → fallback
    { id: 'b', color: '#1BADF8' },
    { id: 'c', color: 'red' },
    null,
    { color: '#123456' }, // no id → skipped
  ])
  assert.equal(map.b, '#1badf8')
  assert.equal(map.a, swatchForCalendar('a', ''))
  assert.equal(map.c, swatchForCalendar('c', ''))
  assert.equal(Object.keys(map).length, 3)

  // Stable across calls: the same calendar never changes swatch by accident.
  assert.equal(swatchForCalendar('x', ''), swatchForCalendar('x', ''))
  assert.equal(swatchForCalendar('x', '#abc'), '#aabbcc')
  assert.equal(hexToRgba('#abc', 0.2), 'rgba(170, 187, 204, 0.2)')
  assert.equal(hexToRgba('', 0.2), '')
})

test('the day header is rendered with the load strip of that day', () => {
  const start = new Date(2026, 2, 4, 9, 0, 0).getTime()
  const occurrences = [
    { ...localOccurrence, startMs: start, endMs: start + 2 * 3600 * 1000 },
    { ...localOccurrence, id: 'occ-2', startMs: start, endMs: start + 3600 * 1000 },
  ]
  const options = buildCalendarOptions({ occurrences, loads: dayLoads(occurrences) })
  const html = options.dayHeaderContent({ date: new Date(2026, 2, 4), isToday: true }).html
  assert.match(html, /class="ol-day is-today"/)
  assert.match(html, /周三/)
  assert.match(html, /已排 3h/)
  assert.match(html, /width:100%/)

  // Without loads the header still renders (empty bar).
  const bare = buildCalendarOptions().dayHeaderContent({ date: new Date(2026, 2, 5) }).html
  assert.match(bare, /width:0%/)
  assert.doesNotMatch(bare, /is-today/)
})

test('the event slip carries time, escaped title, line budget and the meeting camera', () => {
  const short = eventChipHTML(
    { timeText: '09:00' },
    { title: '更新净值', startMs: T0, endMs: T0 + HALF_HOUR },
    { external: false },
  )
  assert.match(short, /class="ol-chip-time">09:00</)
  assert.match(short, /class="ol-chip-title">更新净值</)
  assert.match(short, /data-lines="1"/)
  // No 只读 stamp any more: the colour rail and the dialog carry that.
  assert.doesNotMatch(short, /ol-chip-read/)

  const external = eventChipHTML({ timeText: '08:30' }, { title: '晨会' }, { external: true })
  assert.doesNotMatch(external, /ol-chip-read/)
  assert.match(external, /只读/, 'the tooltip still says the event is read-only')

  // A title can never inject markup.
  const evil = eventChipHTML({ timeText: '' }, { title: '<img src=x onerror=alert(1)>' })
  assert.equal(evil.includes('<img'), false)
  assert.match(evil, /&lt;img/)

  // A Tencent Meeting gets the 9px camera, pinned by CSS to the top-right corner,
  // and the slip reserves that corner so the title never runs under it.
  const meeting = eventChipHTML(
    { timeText: '10:00' },
    {
      title: '周会',
      notes: '#腾讯会议：299-294-644',
      source: 'icloud',
      startMs: T0,
      endMs: T0 + 2 * HALF_HOUR,
    },
    { external: true },
  )
  assert.match(meeting, /class="ol-chip ol-chip-has-meeting"/)
  assert.match(meeting, /class="ol-chip-meeting" title="腾讯会议"><svg/)
  assert.match(meeting, /data-lines="2"/)
  assert.match(meeting, /腾讯会议/, 'the tooltip names the product')
  // A plain title is not a meeting, and neither is a phone number.
  assert.doesNotMatch(
    eventChipHTML({ timeText: '11:00' }, { title: '更新净值', notes: '电话 13800138000' }),
    /ol-chip-meeting/,
  )

  // All-day events carry no clock text, and a missing occurrence is empty.
  assert.doesNotMatch(eventChipHTML({}, { title: '季度总结' }), /ol-chip-time/)
  assert.match(eventChipHTML({}, null), /class="ol-chip"/)
})

// A long title only gets more room when the plan is longer than half an hour.
test('the line budget follows the plan length', () => {
  const half = 30 * 60 * 1000
  const at = (minutes, extra = {}) => ({ startMs: T0, endMs: T0 + minutes * 60000, ...extra })
  assert.equal(chipLineCount(at(30)), 1)
  assert.equal(chipLineCount(at(45)), 2, 'a 45-minute plan already fits two lines')
  assert.equal(chipLineCount(at(60)), 2)
  assert.equal(chipLineCount(at(90)), 3)
  assert.equal(chipLineCount(at(120)), 4)
  assert.equal(chipLineCount(at(300)), 4, 'the budget is capped at four lines')
  // All-day slips are one 22px row whatever the duration, and a draft with no
  // end cannot claim a second line.
  assert.equal(chipLineCount({ startMs: T0, endMs: T0 + 24 * 60 * 60 * 1000, allDay: true }), 1)
  assert.equal(chipLineCount({ startMs: T0, endMs: T0 }), 1)
  assert.equal(chipLineCount(null), 1)
  assert.equal(chipLineCount({ startMs: T0, endMs: T0 + half / 2 }), 1)
})

test('an all-day plan dropped into the grid becomes a 30-minute block', () => {
  const allDay = {
    ...localOccurrence,
    allDay: true,
    startMs: new Date(2026, 2, 4).getTime(),
    endMs: new Date(2026, 2, 5).getTime(),
    defaultStartMs: new Date(2026, 2, 4).getTime(),
    defaultEndMs: new Date(2026, 2, 5).getTime(),
  }
  const start = new Date(2026, 2, 5, 14, 0, 0)
  // FullCalendar reports a 24h span for an event that used to be all-day.
  const intent = dropIntent(allDay, {
    startMs: start.getTime(),
    endMs: start.getTime() + 24 * 3600 * 1000,
    allDay: false,
  })
  assert.equal(intent.method, DRAG_BINDINGS.override)
  assert.deepEqual(intent.args[1], {
    startMs: start.getTime(),
    endMs: start.getTime() + 30 * 60 * 1000,
    allDay: false,
  })

  // The whole way through the option factory, too.
  const { calls, handlers } = stubHandlers()
  const options = buildCalendarOptions({ occurrences: [allDay], handlers })
  options.eventDrop({
    event: {
      extendedProps: { occurrence: allDay },
      start: start,
      end: new Date(start.getTime() + 24 * 3600 * 1000),
      allDay: false,
    },
    revert: () => calls.push({ name: 'revert' }),
  })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'override')
  assert.equal(calls[0].payload.allDay, false)
  assert.equal(calls[0].payload.endMs - calls[0].payload.startMs, 30 * 60 * 1000)

  // A timed plan dropped onto the all-day row still takes the whole day.
  const timed = dropIntent(localOccurrence, {
    startMs: new Date(2026, 2, 5).getTime(),
    endMs: new Date(2026, 2, 6).getTime(),
    allDay: true,
  })
  assert.equal(timed.method, DRAG_BINDINGS.override)
  assert.equal(timed.args[1].allDay, true)
  assert.equal(timed.args[1].endMs - timed.args[1].startMs, 24 * 3600 * 1000)
})
