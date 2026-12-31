// The sidebar only lists the calendars that feed the week grid.
//
// Backend rule: GetOccurrences reads `is_read=1 AND is_write=0`. The sidebar has
// to mirror it — 本地计划 plus the ticked read calendars, never the write
// calendar. The settings page deliberately keeps the FULL GetCalendars list so
// an unticked calendar can be ticked there: the two lists are different data
// sources and both are asserted here.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { createPinia, setActivePinia } from 'pinia'

import {
  LOCAL_CALENDAR,
  LOCAL_CALENDAR_ID,
  calendarSwatch,
  isSidebarCalendar,
  sidebarCalendarBadge,
  sidebarCalendarLabel,
  sidebarCalendars,
} from '../src/lib/sidebarModel.js'
import { usePlannerStore } from '../src/stores/planner.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')

const WECOM_READ = {
  id: 'wecom-1',
  source: 'wecom',
  displayName: '企业微信日程',
  isRead: true,
  isWrite: false,
  color: '#2f6fed',
}

const ICLOUD_READ = {
  id: 'icloud-2',
  source: 'icloud',
  displayName: '家庭',
  isRead: true,
  isWrite: false,
  color: '#34a853',
}

// The write target: isRead AND isWrite in the backend, but never in the sidebar.
const SP_SYNC = {
  id: 'icloud-sp-sync',
  source: 'icloud',
  displayName: 'Sp Sync',
  isRead: true,
  isWrite: true,
  color: '#fbbc04',
}

// Registered but not ticked as read: it is not read, so nothing shows it.
const UNTICKED = {
  id: 'icloud-3',
  source: 'icloud',
  displayName: '生日',
  isRead: false,
  isWrite: false,
  color: '#ea4335',
}

const ALL = [WECOM_READ, SP_SYNC, ICLOUD_READ, UNTICKED]

test('sidebarCalendars keeps 本地计划 + is_read and drops write / unticked', () => {
  const list = sidebarCalendars(ALL)
  assert.deepEqual(list.map((c) => c.id), [LOCAL_CALENDAR_ID, 'wecom-1', 'icloud-2'])

  // 本地计划 always comes first and is never the write target.
  assert.equal(list[0], LOCAL_CALENDAR)
  assert.equal(list[0].displayName, '本地计划')
  assert.equal(list.filter((c) => c.local).length, 1)

  // The write calendar and the unticked one must not appear.
  assert.equal(list.some((c) => c.id === SP_SYNC.id), false)
  assert.equal(list.some((c) => c.displayName === 'Sp Sync'), false)
  assert.equal(list.some((c) => c.id === UNTICKED.id), false)
})

test('isSidebarCalendar pins the backend read filter', () => {
  assert.equal(isSidebarCalendar(WECOM_READ), true)
  assert.equal(isSidebarCalendar(ICLOUD_READ), true)
  assert.equal(isSidebarCalendar(SP_SYNC), false, 'the write calendar is excluded even when is_read')
  assert.equal(isSidebarCalendar(UNTICKED), false)
  assert.equal(isSidebarCalendar(null), false)
  assert.equal(isSidebarCalendar({}), false)

  // Nothing registered: only the local plans remain.
  assert.deepEqual(sidebarCalendars([]).map((c) => c.id), [LOCAL_CALENDAR_ID])
  assert.deepEqual(sidebarCalendars(undefined).map((c) => c.id), [LOCAL_CALENDAR_ID])
})

test('sidebar row helpers never render an empty label', () => {
  assert.equal(sidebarCalendarLabel(WECOM_READ), '企业微信日程')
  assert.equal(sidebarCalendarLabel({ id: 'x', url: 'https://caldav.example/x/' }), 'https://caldav.example/x/')
  assert.equal(sidebarCalendarLabel({ id: 'x' }), 'x')
  assert.equal(sidebarCalendarLabel(null), '')
  assert.equal(sidebarCalendarBadge(LOCAL_CALENDAR), '本地')
  assert.equal(sidebarCalendarBadge(WECOM_READ), '只读')
})

test('a calendar row always has a colour: server value, else a stable fallback', () => {
  // 本地计划 is painted with the rail colour of the local slips themselves.
  assert.equal(calendarSwatch(LOCAL_CALENDAR), 'var(--ol-event-local-rail)')
  // The server colour wins (iCloud sends one once discovery asks the Apple ns).
  assert.equal(calendarSwatch(ICLOUD_READ), '#34a853')
  // WeCom publishes none: the fallback is stable, not random.
  assert.match(calendarSwatch({ id: 'wecom-9', source: 'wecom', color: '' }), /^#[0-9a-f]{6}$/)
  assert.equal(
    calendarSwatch({ id: 'wecom-9', source: 'wecom', color: '' }),
    calendarSwatch({ id: 'wecom-9', source: 'wecom', color: 'red' }),
  )
  assert.match(calendarSwatch(null), /^#[0-9a-f]{6}$/)
})

test('the store exposes the filtered sidebar list next to the full calendar list', async () => {
  const calls = []
  globalThis.go = {
    main: {
      App: {
        GetCalendars: () => {
          calls.push('GetCalendars')
          return ALL
        },
        GetOccurrences: () => {
          calls.push('GetOccurrences')
          return []
        },
        GetSkippedOccurrences: () => {
          calls.push('GetSkippedOccurrences')
          return []
        },
        GetSyncStatus: () => ({ state: 'idle', lastSyncAt: 0, lastError: '', pendingChanges: 0 }),
        GetSettings: () => ({}),
      },
    },
  }
  try {
    setActivePinia(createPinia())
    const store = usePlannerStore()
    await store.loadCalendars()

    // Settings page data source: everything (so it can be ticked).
    assert.deepEqual(store.calendars.map((c) => c.id), ALL.map((c) => c.id))
    // Sidebar data source: the filtered list.
    assert.deepEqual(store.sidebarCalendars.map((c) => c.id), [LOCAL_CALENDAR_ID, 'wecom-1', 'icloud-2'])
    assert.equal(store.calendars.length, 4)
    assert.equal(store.sidebarCalendars.length, 3)
    // The week grid paints external events with the same swatches.
    assert.deepEqual(store.calendarColors, {
      'wecom-1': '#2f6fed',
      'icloud-sp-sync': '#fbbc04',
      'icloud-2': '#34a853',
      'icloud-3': '#ea4335',
    })

    // Saving settings refreshes GetCalendars + GetOccurrences immediately.
    const before = calls.length
    await store.loadSidebar()
    const fresh = calls.slice(before)
    assert.ok(fresh.includes('GetCalendars'), '保存后必须重新读取 GetCalendars')
    assert.ok(fresh.includes('GetOccurrences'), '保存后必须立即刷新当前周')
  } finally {
    delete globalThis.go
  }
})

test('App.vue renders the filtered list, SettingsDialog keeps the full one', () => {
  const app = src('src', 'App.vue')
  assert.match(app, /v-for="cal in store\.sidebarCalendars"/)
  assert.doesNotMatch(app, /v-for="cal in store\.calendars"/)
  assert.match(app, /calendarSwatch\(cal\)/)
  assert.match(app, /@saved="onSettingsSaved"/)
  assert.match(app, /async function onSettingsSaved\(\)[\s\S]{0,160}store\.loadSidebar\(\)/)

  const settings = src('src', 'components', 'SettingsDialog.vue')
  assert.match(settings, /const calendars = computed\(\(\) => store\.calendars \|\| \[\]\)/)
  assert.doesNotMatch(settings, /sidebarCalendars/, 'the settings page must show every calendar')

  const store = src('src', 'stores', 'planner.js')
  assert.match(store, /sidebarCalendars\(state\) \{[\s\S]{0,120}buildSidebarCalendars\(state\.calendars\)/)
  assert.match(store, /async loadSidebar\(\)[\s\S]{0,160}this\.loadCalendars\(\)[\s\S]{0,80}this\.loadWeek\(\)/)
})
