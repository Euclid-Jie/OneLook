// FullCalendar event model (pure, node-testable).
//
// Rules pinned here (PLAN 6.3 + 8.1):
//   - local occurrences are editable / draggable / clickable;
//   - external (WeCom / iCloud) events are read-only: editable, startEditable
//     and durationEditable are all false and they never reach a drag handler;
//   - a drop back on the series default slot resets the occurrence to `active`
//     (ResetOccurrence), anything else moves it (OverrideOccurrence).

import { formatTime, escapeHTML, toDateKey } from './weekView.js'
import { hexToRgba, normalizeHex } from './calendarColors.js'

// Binding names, so the components and the tests agree on the contract.
export const DRAG_BINDINGS = {
  override: 'OverrideOccurrence',
  reset: 'ResetOccurrence',
}

export const DEFAULT_DURATION_MINUTES = 30

// A timed drop within this window of the series default counts as "back home".
export const RESET_TOLERANCE_MS = 60 * 1000

// The five-item menu of a local occurrence (PLAN 8.1).
export const MENU_ITEMS = [
  { id: 'edit-occurrence', label: '编辑本次' },
  { id: 'edit-series', label: '编辑整个系列' },
  { id: 'skip', label: '跳过本次' },
  { id: 'restore', label: '恢复本次' },
  { id: 'delete-series', label: '删除整个系列', danger: true },
]

export const EXTERNAL_EVENT_FLAGS = {
  editable: false,
  durationEditable: false,
  startEditable: false,
}

export const LOCAL_EVENT_FLAGS = {
  editable: true,
  durationEditable: true,
  startEditable: true,
}

// isExternalOccurrence: never draggable, never editable (PLAN 6.3).
export function isExternalOccurrence(occurrence) {
  if (!occurrence) return false
  if (occurrence.readOnly) return true
  if (occurrence.status === 'external') return true
  return occurrence.source !== 'local'
}

// menuItemsFor returns the five local-occurrence actions with their state.
// "跳过本次" and "恢复本次" stay in the list (five items) and are disabled when
// they make no sense for the current status.
export function menuItemsFor(occurrence) {
  const skipped = occurrence?.status === 'skipped'
  return MENU_ITEMS.map((item) => {
    const disabled =
      (item.id === 'skip' && skipped) || (item.id === 'restore' && !skipped)
    return { ...item, disabled: Boolean(disabled) }
  })
}

// eventChipHTML is the inside of one event slip: time, title, and the 只读
// stamp of an external calendar. One line, always ellipsised — a 30-minute slot
// is 27px tall, so a second line would be clipped mid-glyph.
export function eventChipHTML({ timeText = '' } = {}, occurrence, { external = false } = {}) {
  const title = escapeHTML(occurrence && occurrence.title ? occurrence.title : '')
  const time = escapeHTML(timeText || '')
  const timePart = time ? `<span class="ol-chip-time">${time}</span>` : ''
  const readPart = external ? '<span class="ol-chip-read">只读</span>' : ''
  // The native tooltip always carries the full text, so a narrow lane can
  // ellipsise the slip without hiding what the event is.
  const tooltip = [timeText, occurrence && occurrence.title, external ? '只读' : '']
    .filter(Boolean)
    .join(' · ')
  return (
    `<div class="ol-chip" title="${escapeHTML(tooltip)}">` +
    timePart +
    `<span class="ol-chip-title">${title}</span>` +
    readPart +
    '</div>'
  )
}

// toCalendarEvent maps one OccurrenceView to a FullCalendar event input.
//
// `color` is the swatch of the calendar the event came from. A local plan is
// always painted with the one ink of the app (it is the thing you own); an
// external event carries its own calendar's colour, so the week shows WHERE an
// event lives instead of one grey read-only mass. FullCalendar applies
// backgroundColor/borderColor inline, which is why the rail survives the theme
// switch while the text colour still comes from CSS.
export function toCalendarEvent(occurrence, { color = '' } = {}) {
  const external = isExternalOccurrence(occurrence)
  const flags = external ? EXTERNAL_EVENT_FLAGS : LOCAL_EVENT_FLAGS
  const classes = external ? ['ol-event', 'ol-event-external'] : ['ol-event', 'ol-event-local']
  if (!external && occurrence.status === 'overridden') classes.push('ol-event-overridden')
  const swatch = external ? normalizeHex(color) : ''
  const event = {
    id: occurrence.id,
    title: occurrence.title,
    start: occurrence.startMs,
    end: defineEnd(occurrence),
    allDay: Boolean(occurrence.allDay),
    ...flags,
    overlap: true,
    classNames: classes,
    extendedProps: {
      occurrence,
      readOnly: external,
      status: occurrence.status,
      calendarColor: swatch,
    },
  }
  if (swatch) {
    event.backgroundColor = hexToRgba(swatch, 0.14)
    event.borderColor = swatch
  }
  return event
}

function defineEnd(occurrence) {
  if (occurrence.endMs > occurrence.startMs) return occurrence.endMs
  return undefined
}

// isDefaultSlot reports whether a drop landed back on the series default.
export function isDefaultSlot(occurrence, { startMs, endMs, allDay }) {
  if (!occurrence || !occurrence.defaultStartMs) return false
  if (Boolean(allDay) !== Boolean(occurrence.allDay)) return false
  if (allDay) {
    // All-day drops snap to midnight; compare the calendar day.
    return toDateKey(startMs) === toDateKey(occurrence.defaultStartMs)
  }
  return (
    Math.abs(startMs - occurrence.defaultStartMs) <= RESET_TOLERANCE_MS &&
    Math.abs(endMs - occurrence.defaultEndMs) <= RESET_TOLERANCE_MS
  )
}

// dropIntent decides which binding a drag must call and with which payload.
//
// An all-day plan dropped INTO the timed grid becomes a 30-minute block: keeping
// FullCalendar's 24h end would turn "季度总结" into an all-day-long meeting at
// 14:00. Timed → all-day keeps the whole day, as the all-day row means.
export function dropIntent(occurrence, next) {
  const startMs = Number(next.startMs)
  const endMs = Number(next.endMs)
  const allDay = Boolean(next.allDay)
  if (!Number.isFinite(startMs)) {
    return { method: null, reason: 'missing-start' }
  }
  // An all-day drop without an end still occupies exactly one day.
  let resolvedEnd =
    Number.isFinite(endMs) && endMs > startMs ? endMs : startMs + 24 * 60 * 60 * 1000
  if (!allDay && occurrence && occurrence.allDay) {
    resolvedEnd = startMs + DEFAULT_DURATION_MINUTES * 60 * 1000
  }
  if (isDefaultSlot(occurrence, { startMs, endMs: resolvedEnd, allDay })) {
    return { method: DRAG_BINDINGS.reset, args: [occurrence.id] }
  }
  return {
    method: DRAG_BINDINGS.override,
    args: [occurrence.id, { startMs, endMs: resolvedEnd, allDay }],
  }
}

// createDraftFromClick builds the new-plan prefill for a click on empty space
// (PLAN 8.1 "点击空白：新建计划（预填日期/时间）").
export function createDraftFromClick(info) {
  const source = info?.date instanceof Date ? info.date : new Date(info?.date ?? info?.dateMs ?? Date.now())
  const allDay = Boolean(info?.allDay)
  return {
    startDate: toDateKey(source),
    allDay,
    defaultTime: allDay ? '' : formatTime(source.getTime()),
    durationMinutes: allDay ? 0 : DEFAULT_DURATION_MINUTES,
    allDayEnd: undefined,
  }
}

// defaultSlotMs returns the effective [start, end) of a draft inside a week grid.
// Used by the tests and by the "恢复默认" button of the occurrence dialog.
export function defaultSlotMs(occurrence) {
  if (!occurrence || !occurrence.defaultStartMs) return null
  return { startMs: occurrence.defaultStartMs, endMs: occurrence.defaultEndMs }
}
