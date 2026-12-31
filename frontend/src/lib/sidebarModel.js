// Sidebar calendar model.
//
// The sidebar lists only the calendars that actually feed the week grid: the
// local plans plus every calendar ticked as read (is_read) that is NOT the write
// target (is_write). The backend already filters GetOccurrences with
// `is_read=1 AND is_write=0`, so the sidebar must mirror that rule instead of
// walking all registered calendars.
//
// The settings page keeps using the full GetCalendars list (store.calendars) so
// an unticked calendar can still be ticked there: the two lists are different
// data sources on purpose.

import { swatchForCalendar } from './calendarColors.js'

export const LOCAL_CALENDAR_ID = 'local'

// LOCAL_CALENDAR is the "本地计划" entry the sidebar always shows first.
export const LOCAL_CALENDAR = Object.freeze({
  id: LOCAL_CALENDAR_ID,
  source: 'local',
  displayName: '本地计划',
  url: '',
  color: '',
  isRead: true,
  isWrite: false,
  local: true,
})

// isSidebarCalendar: ticked as read and not the write target.
export function isSidebarCalendar(calendar) {
  if (!calendar) return false
  return Boolean(calendar.isRead) && !calendar.isWrite
}

// sidebarCalendars returns [本地计划, ...visible read calendars].
export function sidebarCalendars(calendars) {
  const list = Array.isArray(calendars) ? calendars : []
  return [LOCAL_CALENDAR, ...list.filter(isSidebarCalendar)]
}

// sidebarCalendarLabel is the row text (never empty).
export function sidebarCalendarLabel(calendar) {
  if (!calendar) return ''
  return calendar.displayName || calendar.url || calendar.id || ''
}

// sidebarCalendarBadge: 本地/只读 — the write calendar never reaches the sidebar.
export function sidebarCalendarBadge(calendar) {
  if (!calendar) return ''
  if (calendar.source === 'local') return '本地'
  return '只读'
}

// calendarSwatch is the colour painted next to a calendar name: 本地计划 uses
// the rail colour of the local slips themselves, every external calendar uses
// the colour the server publishes (or its stable fallback).
export function calendarSwatch(calendar) {
  if (!calendar) return swatchForCalendar('', '')
  if (calendar.local || calendar.source === 'local') return 'var(--ol-event-local-rail)'
  return swatchForCalendar(calendar.id, calendar.color)
}
