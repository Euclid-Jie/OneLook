// Compact layout contract.
//
// The layout is CSS + one option factory + one Go literal, so the contract is
// asserted statically: the design tokens (13px type, 1.4 line height, 4/8/12
// spacing), the sidebar widths (188/44), the 12px week grid, the 28px all-day
// row, the FullCalendar slot options and the 1100x720 / 900x600 window.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { buildCalendarOptions } from '../src/lib/calendarOptions.js'
import { DRAG_BINDINGS, toCalendarEvent } from '../src/lib/calendarModel.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')
const repo = (...parts) => readFileSync(join(here, '..', '..', ...parts), 'utf8')

const escapeRe = (value) => value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

// cssRule returns the declaration block of one selector.
function cssRule(css, selector) {
  const pattern = new RegExp(`(?:^|\\n)\\s*${escapeRe(selector)}\\s*\\{([^}]*)\\}`, 'm')
  const match = css.match(pattern)
  assert.ok(match, `missing CSS rule for ${selector}`)
  return match[1]
}

function decl(body, property) {
  const pattern = new RegExp(`(?:^|;|\\s)${escapeRe(property)}\\s*:\\s*([^;]+);`, 'm')
  const match = body.match(pattern)
  assert.ok(match, `missing declaration ${property}`)
  return match[1].trim()
}

test('the design tokens are 13px / 1.4 / 4|8|12 with one radius+shadow scale', () => {
  const root = cssRule(src('src', 'styles.css'), ':root')
  assert.equal(decl(root, '--ol-font-size'), '13px')
  assert.equal(decl(root, '--ol-line-height'), '1.4')
  assert.equal(decl(root, '--ol-space-1'), '4px')
  assert.equal(decl(root, '--ol-space-2'), '8px')
  assert.equal(decl(root, '--ol-space-3'), '12px')
  // Base font and line height are actually applied to the document.
  assert.equal(decl(root, 'font-size'), 'var(--ol-font-size)')
  assert.equal(decl(root, 'line-height'), 'var(--ol-line-height)')
  const body = cssRule(src('src', 'styles.css'), 'body')
  assert.equal(decl(body, 'font-size'), 'var(--ol-font-size)')

  // Colors / shape are tokens too, so light and dark stay in one place.
  for (const token of ['--ol-paper', '--ol-surface', '--ol-ink', '--ol-rule', '--ol-signal']) {
    assert.ok(decl(root, token), `missing colour token ${token}`)
  }
  assert.ok(decl(root, '--ol-radius'))
  assert.ok(decl(root, '--ol-radius-sm'))
  assert.ok(decl(root, '--ol-radius-lg'))
  assert.ok(decl(root, '--ol-shadow-1'))
  assert.ok(decl(root, '--ol-shadow-2'))

  // The theme setting drives one attribute; the dark tokens are declared once
  // more for the system preference.
  const css = src('src', 'styles.css')
  assert.ok(css.includes("[data-theme='dark']"))
  assert.ok(css.includes('prefers-color-scheme: dark'))
  assert.ok(css.includes(":root:not([data-theme='light'])"))
})

test('the toolbar is 48px high and the sidebar folds 188px → 44px', () => {
  const css = src('src', 'styles.css')
  const root = cssRule(css, ':root')
  assert.equal(decl(root, '--ol-toolbar-height'), '48px')
  assert.equal(decl(root, '--ol-sidebar-width'), '188px')
  assert.equal(decl(root, '--ol-sidebar-collapsed'), '44px')

  const toolbar = cssRule(css, '.app-toolbar')
  assert.equal(decl(toolbar, 'height'), 'var(--ol-toolbar-height)')

  assert.equal(decl(cssRule(css, '.app-sidebar'), 'width'), 'var(--ol-sidebar-width)')
  assert.equal(decl(cssRule(css, '.app-sidebar.is-collapsed'), 'width'), 'var(--ol-sidebar-collapsed)')

  // The folded state is remembered by the app, not by the stylesheet.
  const app = src('src', 'App.vue')
  assert.match(app, /SIDEBAR_STORAGE_KEY = 'onelook\.sidebar\.collapsed'/)
  assert.match(app, /localStorage\?\.getItem\(SIDEBAR_STORAGE_KEY\)/)
  assert.match(app, /localStorage\?\.setItem\(SIDEBAR_STORAGE_KEY/)
  assert.match(app, /data-testid="sidebar-toggle"/)
  assert.match(app, /:data-collapsed="sidebarCollapsed \? 'true' : 'false'"/)
})

test('the week grid is 12px with a 28px all-day row that never clips', () => {
  const css = src('src', 'styles.css')
  const root = cssRule(css, ':root')
  assert.equal(decl(root, '--ol-font-size-week'), '12px')
  assert.equal(decl(root, '--ol-allday-height'), '28px')

  const fc = cssRule(css, '.week-calendar .fc')
  assert.equal(decl(fc, 'font-size'), 'var(--ol-font-size-week)')

  const allday = cssRule(css, '.week-calendar .fc .fc-daygrid-day-frame')
  assert.equal(decl(allday, 'min-height'), 'var(--ol-allday-height)')
  const alldayEvents = cssRule(css, '.week-calendar .fc .fc-daygrid-day-events')
  assert.equal(decl(alldayEvents, 'max-height'), 'none')

  // Events are not folded into a "+N more" link: the row grows instead.
  const options = buildCalendarOptions()
  assert.equal(options.dayMaxEventRows, false)
  assert.equal(options.dayMaxEvents, false)
})

test('FullCalendar keeps the 30-minute / 00:00-24:00 grid and scrolls to the computed start', () => {
  const options = buildCalendarOptions()
  assert.equal(options.slotDuration, '00:30:00')
  assert.equal(options.slotMinTime, '00:00:00')
  assert.equal(options.slotMaxTime, '24:00:00')
  // No occurrences → the old 08:00 landing is still the fallback.
  assert.equal(options.scrollTime, '08:00:00')
  assert.equal(options.firstDay, 1)
  assert.equal(options.allDaySlot, true)
  assert.equal(options.initialView, 'timeGridWeek')
  assert.equal(options.height, '100%')
  // Partial overlaps must never be drawn on top of a longer event: timeGrid's
  // default slotEventOverlap=true doubles a nested event's width and stacks it.
  assert.equal(options.slotEventOverlap, false)

  const module = src('src', 'lib', 'calendarOptions.js')
  assert.ok(module.includes("slotMinTime: '00:00:00'"))
  assert.ok(module.includes("slotMaxTime: '24:00:00'"))
  assert.ok(module.includes('scrollTime: scrollTime || scrollTimeFor(occurrences)'))
  assert.ok(module.includes('scrollTimeFor'))
})

test('the window is 1100x720 with a 900x600 minimum', () => {
  const mainGo = repo('main.go')
  assert.match(mainGo, /Width:\s+1100/)
  assert.match(mainGo, /Height:\s+720/)
  assert.match(mainGo, /MinWidth:\s+900/)
  assert.match(mainGo, /MinHeight:\s+600/)
})

test('dialogs stay compact and no UI framework was added', () => {
  const css = src('src', 'styles.css')
  const dialog = cssRule(css, '.dialog')
  assert.match(decl(dialog, 'width'), /^min\(\d+px, 100%\)$/)
  assert.match(decl(dialog, 'max-height'), /calc\(100vh - \d+px\)/)
  assert.match(decl(cssRule(css, '.dialog-small'), 'width'), /min\(\d+px, 100%\)/)
  assert.match(decl(cssRule(css, '.dialog-settings'), 'width'), /min\(\d+px, 100%\)/)

  const pkg = JSON.parse(src('package.json'))
  const deps = Object.keys(pkg.dependencies || {})
  for (const heavy of ['element-plus', 'naive-ui', 'ant-design-vue', 'vuetify', 'quasar', '@arco-design/web-vue']) {
    assert.equal(deps.includes(heavy), false, `${heavy} is a heavy UI framework`)
  }
  for (const dep of deps) {
    assert.doesNotMatch(dep, /element|naive|ant-design|vuetify|quasar/i, `unexpected UI framework ${dep}`)
  }
})

// ------------------------------------------------------- no regression

const T0 = new Date(2026, 2, 4, 9, 0, 0).getTime()
const HALF_HOUR = 30 * 60 * 1000

const external = {
  id: 'ext-1',
  title: '外部会议',
  startMs: T0,
  endMs: T0 + HALF_HOUR,
  allDay: false,
  status: 'external',
  source: 'icloud',
  calendarId: 'cal-1',
  readOnly: true,
}

const local = {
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

test('external events stay read-only under the new options', () => {
  const options = buildCalendarOptions({ occurrences: [external, local] })
  const event = toCalendarEvent(external)
  assert.equal(event.editable, false)
  assert.equal(event.durationEditable, false)
  assert.equal(event.startEditable, false)
  assert.equal(options.eventAllow({}, { extendedProps: { occurrence: external } }), false)

  // ...and the read-only styling survives: a 3px colour rail, no italic, and no
  // extra stamp eating the 27px slip (only the meeting camera may sit there).
  const css = src('src', 'styles.css')
  const readonly = cssRule(css, '.week-calendar .ol-event-external')
  assert.equal(decl(readonly, 'cursor'), 'default')
  assert.equal(decl(readonly, 'border-width'), '0 0 0 3px')
  assert.equal(css.includes('font-style: italic'), false)
  assert.equal(css.includes('.ol-chip-read'), false, 'the 只读 stamp was dropped')
  assert.match(src('src', 'lib', 'calendarModel.js'), /ol-chip-meeting"[^>]*>\$\{MEETING_ICON\}/)

  // The meeting camera is pinned to the slip's top-right corner, and the slip
  // reserves that corner so a wrapped title never runs under it.
  assert.equal(decl(cssRule(css, '.week-calendar .ol-chip-meeting'), 'position'), 'absolute')
  assert.equal(decl(cssRule(css, '.week-calendar .ol-chip-meeting'), 'right'), '3px')
  assert.match(css, /\.week-calendar \.ol-chip-has-meeting \{\s*padding-right: 15px;/)

  // A plan longer than half an hour may wrap its title, clamped per line budget.
  assert.match(css, /\.ol-chip\[data-lines='2'\] \.ol-chip-title \{\s*-webkit-line-clamp: 2;/)
  assert.match(css, /\.ol-chip\[data-lines='4'\] \.ol-chip-title \{\s*-webkit-line-clamp: 4;/)
  assert.equal(css.includes('-webkit-box-orient: vertical'), true)
})

test('a local drag still goes to OverrideOccurrence / ResetOccurrence', () => {
  const calls = []
  const options = buildCalendarOptions({
    occurrences: [local, external],
    handlers: {
      overrideOccurrence: (id, payload) => calls.push({ name: 'override', id, payload }),
      resetOccurrence: (id) => calls.push({ name: 'reset', id }),
    },
  })

  // Moving away → override with the new times.
  options.eventDrop({
    event: {
      extendedProps: { occurrence: local },
      start: new Date(2026, 2, 5, 14, 0, 0),
      end: new Date(2026, 2, 5, 15, 0, 0),
      allDay: false,
    },
    revert: () => calls.push({ name: 'revert' }),
  })
  assert.equal(calls.length, 1)
  assert.equal(calls[0].name, 'override')
  assert.equal(calls[0].id, local.id)

  // Dropping back on the series default → reset.
  options.eventDrop({
    event: {
      extendedProps: { occurrence: local },
      start: new Date(local.defaultStartMs),
      end: new Date(local.defaultEndMs),
      allDay: false,
    },
    revert: () => {},
  })
  assert.deepEqual(calls[1], { name: 'reset', id: local.id })

  // An external event never reaches a binding: it is reverted.
  options.eventDrop({
    event: {
      extendedProps: { occurrence: external },
      start: new Date(T0 + 3600 * 1000),
      end: new Date(T0 + 7200 * 1000),
      allDay: false,
    },
    revert: () => calls.push({ name: 'revert' }),
  })
  assert.deepEqual(calls[2], { name: 'revert' })
  assert.equal(DRAG_BINDINGS.override, 'OverrideOccurrence')
  assert.equal(DRAG_BINDINGS.reset, 'ResetOccurrence')
})
