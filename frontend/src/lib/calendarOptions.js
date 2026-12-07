// FullCalendar option factory.
//
// The options live in a plain function so the contract can be asserted in node
// without a DOM: plugins, editable rules, the drop → binding mapping and the
// click handlers are all observable here.

import timeGridPlugin from '@fullcalendar/timegrid'
import interactionPlugin from '@fullcalendar/interaction'
import zhCnLocale from '@fullcalendar/core/locales/zh-cn'

import {
  DRAG_BINDINGS,
  createDraftFromClick,
  dropIntent,
  eventChipHTML,
  isExternalOccurrence,
  toCalendarEvent,
} from './calendarModel.js'
import { swatchForCalendar } from './calendarColors.js'
import { dayHeaderHTML, dayHeaderModel, scrollTimeFor, toDateKey } from './weekView.js'

// timegrid gives the 7-column week grid + all-day row; interaction gives
// drag/drop, event resizing and click-to-create.
export const CALENDAR_PLUGINS = [timeGridPlugin, interactionPlugin]

export const CALENDAR_VIEW = 'timeGridWeek'

function noop() {}

// A drag or a resize ends with a stray `click` on the same slip: the browser
// dispatches one whenever mousedown and mouseup share an element, and
// FullCalendar does not cancel it. Left click opens the series editor, so
// without this flag every drop would pop a dialog. The flag lives at module
// scope because the drop re-renders the grid and rebuilds this options object.
// eventDragStop runs inside mouseup, before the click, so a 0ms timer is late
// enough to clear it.
let movedJustNow = false

function markMoved() {
  movedJustNow = true
  setTimeout(() => {
    movedJustNow = false
  }, 0)
}

// contextMenuHandlers is the per-slip contextmenu listener. FullCalendar has no
// contextmenu callback and reuses DOM elements between renders, so the listener
// is remembered per element to be detached again on unmount.
const contextMenuHandlers = new WeakMap()

function attachContextMenu(el, handler) {
  if (!el || typeof el.addEventListener !== 'function') return
  detachContextMenu(el)
  contextMenuHandlers.set(el, handler)
  el.addEventListener('contextmenu', handler)
}

function detachContextMenu(el) {
  const handler = el && contextMenuHandlers.get(el)
  if (!handler) return
  el.removeEventListener('contextmenu', handler)
  contextMenuHandlers.delete(el)
}

// buildCalendarOptions wires one week of occurrences to the callbacks the dialogs
// provide.
//
// calendarColors is { calendarId: swatch } from the store, so an external event
// is painted in the colour of the calendar it belongs to. loads is the day-load
// bucket of weekView.dayLoads and drives the custom day headers.
export function buildCalendarOptions({
  occurrences = [],
  handlers = {},
  initialDate,
  calendarColors = {},
  loads = null,
  scrollTime = '',
} = {}) {
  const on = {
    overrideOccurrence: handlers.overrideOccurrence || noop,
    resetOccurrence: handlers.resetOccurrence || noop,
    openMenu: handlers.openMenu || noop,
    openSeries: handlers.openSeries || noop,
    openDetail: handlers.openDetail || noop,
    createAt: handlers.createAt || noop,
    rangeChange: handlers.rangeChange || noop,
  }
  const colorOf = (occurrence) => {
    if (!occurrence || !isExternalOccurrence(occurrence)) return ''
    const id = occurrence.calendarId || ''
    return swatchForCalendar(id, calendarColors ? calendarColors[id] : '')
  }

  return {
    plugins: CALENDAR_PLUGINS,
    initialView: CALENDAR_VIEW,
    locale: zhCnLocale,
    headerToolbar: false,
    firstDay: 1, // Monday first, like the hand-written grid it replaces
    weekends: true,
    allDaySlot: true,
    allDayText: '全天',
    // The day header is the page's instrument: weekday, date and the load strip
    // of that day (see dayHeaderHTML).
    dayHeaderContent: (arg) => {
      const date = arg?.date instanceof Date ? arg.date : new Date(arg?.date ?? Date.now())
      const minutes = readLoadMinutes(loads, date)
      const model = dayHeaderModel(date, {
        minutes,
        maxMinutes: loads && Number.isFinite(loads.maxMinutes) ? loads.maxMinutes : 0,
        allDayCount: readAllDayCount(loads, date),
        isToday: typeof arg?.isToday === 'boolean' ? arg.isToday : isToday(date),
      })
      return { html: dayHeaderHTML(model) }
    },
    // A full 30-minute grid from midnight to midnight; the window scrolls to the
    // week's earliest meeting (minus half an hour, never later than 08:00) so a
    // 06:30 Monday is visible when the week is opened. See scrollTimeFor.
    slotDuration: '00:30:00',
    slotMinTime: '00:00:00',
    slotMaxTime: '24:00:00',
    // Partial overlaps get their own lane instead of being drawn on top of the
    // longer event: FullCalendar's timeGrid default (true) doubles the width of a
    // nested event and lays it over its container, which reads as "叠在一起".
    // false keeps every event readable side by side; the .ol-chip container
    // queries already drop the clock and the meeting icon in a narrow lane.
    slotEventOverlap: false,
    scrollTime: scrollTime || scrollTimeFor(occurrences),
    slotLabelFormat: { hour: '2-digit', minute: '2-digit', hour12: false },
    eventTimeFormat: { hour: '2-digit', minute: '2-digit', hour12: false },
    // The end time never fits in a 27px slip: show the start only.
    displayEventEnd: false,
    // One custom slip: time · title · 腾讯会议 icon, drawn as a single
    // ellipsised line.
    eventContent: (arg) => {
      const occurrence = arg?.event?.extendedProps?.occurrence
      return {
        html: eventChipHTML(arg, occurrence, { external: isExternalOccurrence(occurrence) }),
      }
    },
    // The all-day row grows with its events (28px base) instead of folding them
    // into a "+N" link: nothing may be cut off.
    dayMaxEventRows: false,
    dayMaxEvents: false,
    height: '100%',
    expandRows: true,
    nowIndicator: true,
    editable: true,
    selectable: true,
    selectMirror: true,
    eventResizableFromStart: true,
    initialDate,
    events: (occurrences || []).map((occurrence) =>
      toCalendarEvent(occurrence, { color: colorOf(occurrence) }),
    ),
    // External events must never enter a drag interaction.
    eventAllow: (_dropInfo, draggedEvent) => !isExternalOccurrence(draggedEvent?.extendedProps?.occurrence),
    // Left click on a local plan goes straight to the series editor: no menu
    // latency, and the five actions stay one right-click away.
    eventClick: (info) => {
      const occurrence = info?.event?.extendedProps?.occurrence
      if (!occurrence) return
      if (isExternalOccurrence(occurrence)) {
        on.openDetail(occurrence)
        return
      }
      if (movedJustNow) return // the click that trails a drop or a resize
      on.openSeries(occurrence)
    },
    // Right click is the menu. External events stay read-only: no menu, no
    // listener, nothing to edit.
    eventDidMount: (info) => {
      const occurrence = info?.event?.extendedProps?.occurrence
      if (!occurrence || isExternalOccurrence(occurrence)) return
      attachContextMenu(info.el, (ev) => {
        if (typeof ev?.preventDefault === 'function') ev.preventDefault()
        on.openMenu({
          occurrence,
          x: ev ? ev.clientX : 0,
          y: ev ? ev.clientY : 0,
        })
      })
    },
    eventWillUnmount: (info) => detachContextMenu(info?.el),
    // A drop or a resize must not be read as a click on the slip.
    eventDragStart: markMoved,
    eventDragStop: markMoved,
    eventResizeStart: markMoved,
    eventResizeStop: markMoved,
    eventDrop: (info) => {
      const occurrence = info?.event?.extendedProps?.occurrence
      if (!occurrence || isExternalOccurrence(occurrence)) {
        // Defensive: an external event can never be dropped.
        info?.revert?.()
        return
      }
      const event = info.event
      const intent = dropIntentFor(occurrence, event)
      if (!intent.method) {
        info?.revert?.()
        return
      }
      if (intent.method === DRAG_BINDINGS.reset) {
        on.resetOccurrence(occurrence.id)
        return
      }
      on.overrideOccurrence(occurrence.id, intent.args[1])
    },
    dateClick: (info) => on.createAt(createDraftFromClick(info)),
    datesSet: (info) => {
      const view = info?.view
      if (!view?.currentStart || !view?.currentEnd) return
      on.rangeChange({
        startMs: view.currentStart.getTime(),
        endMs: view.currentEnd.getTime(),
      })
    },
  }
}

// readLoadMinutes looks one day up in the dayLoads bucket.
function readLoadMinutes(loads, date) {
  if (!loads || !loads.minutes || typeof loads.minutes.get !== 'function') return 0
  const value = loads.minutes.get(toDateKey(date.getTime()))
  return Number.isFinite(value) ? value : 0
}

// readAllDayCount looks up the all-day events of one day.
function readAllDayCount(loads, date) {
  if (!loads || !loads.allDay || typeof loads.allDay.get !== 'function') return 0
  const value = loads.allDay.get(toDateKey(date.getTime()))
  return Number.isFinite(value) ? value : 0
}

// isToday is the fallback when FullCalendar does not hand an isToday flag.
function isToday(date) {
  return toDateKey(date.getTime()) === toDateKey(Date.now())
}

// dropIntentFor reads the new times out of a FullCalendar event.
function dropIntentFor(occurrence, event) {
  const startMs = event?.start ? event.start.getTime() : occurrence.startMs
  // A single-day all-day event has no end; keep the occurrence's own duration.
  const previousDuration =
    occurrence.startMs && occurrence.endMs > occurrence.startMs
      ? occurrence.endMs - occurrence.startMs
      : 0
  const duration =
    event?.start && event?.end ? event.end.getTime() - event.start.getTime() : previousDuration
  const allDay = Boolean(event?.allDay)
  const endMs = duration > 0 ? startMs + duration : occurrence.endMs
  return dropIntent(occurrence, { startMs, endMs, allDay })
}
