// FullCalendar option factory (PLAN 8.1 / 11.6).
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
  isExternalOccurrence,
  toCalendarEvent,
} from './calendarModel.js'

// timegrid gives the 7-column week grid + all-day row; interaction gives
// drag/drop, event resizing and click-to-create.
export const CALENDAR_PLUGINS = [timeGridPlugin, interactionPlugin]

export const CALENDAR_VIEW = 'timeGridWeek'

function noop() {}

// buildCalendarOptions wires one week of occurrences to the callbacks the dialogs
// provide.
export function buildCalendarOptions({ occurrences = [], handlers = {}, initialDate } = {}) {
  const on = {
    overrideOccurrence: handlers.overrideOccurrence || noop,
    resetOccurrence: handlers.resetOccurrence || noop,
    openMenu: handlers.openMenu || noop,
    openDetail: handlers.openDetail || noop,
    createAt: handlers.createAt || noop,
    rangeChange: handlers.rangeChange || noop,
  }

  return {
    plugins: CALENDAR_PLUGINS,
    initialView: CALENDAR_VIEW,
    locale: zhCnLocale,
    headerToolbar: false,
    firstDay: 1, // Monday first, like the hand-written grid it replaces
    weekends: true,
    allDaySlot: true,
    dayHeaderFormat: { weekday: 'short', day: 'numeric', month: 'numeric' },
    // A full 30-minute grid from midnight to midnight; the window scrolls to
    // 08:00 on open instead of starting at 00:00 (compact layout, PLAN 8.1).
    slotDuration: '00:30:00',
    slotMinTime: '00:00:00',
    slotMaxTime: '24:00:00',
    scrollTime: '08:00:00',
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
    events: (occurrences || []).map(toCalendarEvent),
    // External events must never enter a drag interaction (PLAN 6.3).
    eventAllow: (_dropInfo, draggedEvent) => !isExternalOccurrence(draggedEvent?.extendedProps?.occurrence),
    eventClick: (info) => {
      const occurrence = info?.event?.extendedProps?.occurrence
      if (!occurrence) return
      if (isExternalOccurrence(occurrence)) {
        on.openDetail(occurrence)
        return
      }
      const jsEvent = info.jsEvent
      on.openMenu({
        occurrence,
        x: jsEvent ? jsEvent.clientX : 0,
        y: jsEvent ? jsEvent.clientY : 0,
      })
    },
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
