// Preview the next N slots of a draft rule (PLAN 8.2 "预览接下来 3 次").
//
// The backend returns the authoritative preview for a stored series
// (SeriesView.preview); this module only covers the draft being edited, so the
// dialog can react to every keystroke without a round trip.

import { ONE_OFF, parseDate, sortWeekdays, weekdayCode } from './rrulePresets.js'
import { toDateKey } from './weekView.js'

// Five years of walking is plenty for a preview and bounds the loop.
const MAX_DAYS = 365 * 5

export function previewSlots(options = {}) {
  const take = Math.max(1, Number(options.take) || 3)
  const startDate = parseDate(options.startDate)
  if (!startDate) return []

  const rule = {
    preset: options.preset ?? ONE_OFF.id,
    interval: Math.max(1, Number.parseInt(options.interval, 10) || 1),
    byDay: sortWeekdays(options.byDay),
    monthDay: Number.parseInt(options.monthDay, 10) || startDate.getDate(),
    ordinal: Number.parseInt(options.ordinal, 10) || 1,
    end: options.end || { mode: 'never' },
  }
  if (rule.preset === 'weekly' && rule.byDay.length === 0) {
    rule.byDay = [weekdayCode(startDate)]
  }
  if (rule.preset === 'monthly-weekday' && rule.byDay.length === 0) {
    rule.byDay = [weekdayCode(startDate)]
  }

  const from = parseDate(toDateKey(options.from ?? new Date()))
  const until = rule.end.mode === 'until' ? rule.end.until : ''
  const count = rule.end.mode === 'count' ? Math.max(1, Number.parseInt(rule.end.count, 10) || 1) : 0

  const out = []
  let seen = 0
  const cursor = new Date(startDate.getTime())
  for (let day = 0; day < MAX_DAYS && out.length < take; day += 1) {
    const key = toDateKey(cursor)
    if (until && key > until) break
    if (matchesRule(cursor, startDate, rule)) {
      seen += 1
      if (count && seen > count) break
      if (!from || cursor.getTime() >= from.getTime()) {
        out.push({ date: key, index: seen })
      }
    }
    cursor.setDate(cursor.getDate() + 1)
  }
  return out
}

// matchesRule reports whether one calendar day is a slot of the draft rule.
export function matchesRule(date, startDate, rule) {
  const diffDays = daysBetween(startDate, date)
  if (diffDays < 0) return false
  const preset = rule.preset ?? ONE_OFF.id

  switch (preset) {
    case ONE_OFF.id:
      return diffDays === 0
    case 'daily':
      return diffDays % rule.interval === 0
    case 'weekly': {
      const weekIndex = Math.floor(diffDays / 7)
      return weekIndex % rule.interval === 0 && rule.byDay.includes(weekdayCode(date))
    }
    case 'weekdays':
      return weekdayCode(date) !== 'SA' && weekdayCode(date) !== 'SU'
    case 'monthly-date': {
      if (date.getDate() !== rule.monthDay) return false
      return monthsBetween(startDate, date) % rule.interval === 0
    }
    case 'monthly-weekday': {
      if (!rule.byDay.includes(weekdayCode(date))) return false
      if (monthsBetween(startDate, date) % rule.interval !== 0) return false
      return matchesOrdinal(date, rule.ordinal)
    }
    case 'yearly': {
      if (date.getMonth() !== startDate.getMonth() || date.getDate() !== startDate.getDate()) return false
      return (date.getFullYear() - startDate.getFullYear()) % rule.interval === 0
    }
    default:
      return false
  }
}

// matchesOrdinal implements BYDAY=1WE / 2WE / 4WE / -1WE.
export function matchesOrdinal(date, ordinal) {
  if (ordinal === -1) {
    const lastDay = new Date(date.getFullYear(), date.getMonth() + 1, 0).getDate()
    return date.getDate() + 7 > lastDay
  }
  const occurrence = Math.floor((date.getDate() - 1) / 7) + 1
  return occurrence === ordinal
}

function daysBetween(from, to) {
  const a = Date.UTC(from.getFullYear(), from.getMonth(), from.getDate())
  const b = Date.UTC(to.getFullYear(), to.getMonth(), to.getDate())
  return Math.round((b - a) / (24 * 60 * 60 * 1000))
}

function monthsBetween(from, to) {
  return (to.getFullYear() - from.getFullYear()) * 12 + (to.getMonth() - from.getMonth())
}
