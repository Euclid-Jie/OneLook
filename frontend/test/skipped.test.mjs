// AC-2: the "已跳过" entry (PLAN 4.4).
//
// Two halves:
//  1. the pure model renders the reason ("手动跳过" / "手机删除" + time) and the
//     slot of one skipped occurrence;
//  2. the store really reads GetSkippedOccurrences and calls RestoreOccurrence,
//     so a skipped ONE-OFF plan is reachable even though GetOccurrences keeps
//     hiding it from the week grid (the two data sources are asserted apart).

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { createPinia, setActivePinia } from 'pinia'

import {
  RESTORE_LABEL,
  SKIPPED_EMPTY_TEXT,
  skippedButtonLabel,
  skippedButtonTitle,
  skippedRow,
  skippedRows,
  skipReasonLabel,
  skipReasonLine,
} from '../src/lib/skippedModel.js'
import { weekRangeMs } from '../src/lib/weekView.js'
import { usePlannerStore } from '../src/stores/planner.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')

// A skipped one-off plan: no RRULE, one slot, hidden from the week view.
const ONE_OFF_SKIPPED = {
  id: 'occ-once-1',
  seriesId: 'series-once',
  title: '一次性体检',
  slotDate: '2026-12-03',
  startMs: new Date(2026, 11, 3, 9, 0, 0).getTime(),
  endMs: new Date(2026, 11, 3, 9, 30, 0).getTime(),
  allDay: false,
  status: 'skipped',
  skipReason: 'user',
  source: 'local',
  readOnly: false,
}

const PHONE_DELETED = {
  ...ONE_OFF_SKIPPED,
  id: 'occ-phone-1',
  title: '更新净值',
  slotDate: '2026-12-08',
  startMs: new Date(2026, 11, 8, 9, 0, 0).getTime(),
  endMs: new Date(2026, 11, 8, 9, 30, 0).getTime(),
  skipReason: 'phone_deleted',
  phoneDeletedAt: new Date(2026, 10, 29, 0, 22, 0).getTime(),
}

// ---------------------------------------------------------------- pure model

test('a skipped occurrence renders its title, slot and 恢复本次', () => {
  const row = skippedRow(ONE_OFF_SKIPPED)
  assert.equal(row.id, 'occ-once-1')
  assert.equal(row.title, '一次性体检')
  assert.equal(row.slotLabel, '12-03 周四 09:00–09:30')
  assert.equal(row.reasonLabel, '手动跳过')
  assert.equal(row.reasonLine, '手动跳过')
  assert.equal(row.restoreLabel, RESTORE_LABEL)
  assert.equal(row.restoreLabel, '恢复本次')
  assert.equal(row.phoneDeletedAt, 0)

  // The panel is rendered from a plain list, not from the week view.
  assert.deepEqual(skippedRows([ONE_OFF_SKIPPED]).map((r) => r.id), ['occ-once-1'])
  assert.deepEqual(skippedRows(undefined), [])
})

test('the two skip reasons are told apart, a phone deletion carries its time', () => {
  assert.equal(skipReasonLabel('user'), '手动跳过')
  assert.equal(skipReasonLabel('phone_deleted'), '手机删除')
  assert.equal(skipReasonLabel(''), '已跳过')

  assert.equal(skipReasonLine(ONE_OFF_SKIPPED), '手动跳过')
  const phone = skipReasonLine(PHONE_DELETED)
  assert.equal(phone, '手机删除 · 11-29 00:22')
  assert.match(phone, /^手机删除/)

  const row = skippedRow(PHONE_DELETED)
  assert.equal(row.reasonCode, 'phone_deleted')
  assert.equal(row.reasonLine, '手机删除 · 11-29 00:22')
  assert.equal(row.phoneDeletedAt, PHONE_DELETED.phoneDeletedAt)
})

test('an all-day skipped slot has no clock times', () => {
  const row = skippedRow({ ...ONE_OFF_SKIPPED, allDay: true })
  assert.equal(row.slotLabel, '12-03 周四 全天')
  // A missing title is never rendered as an empty row.
  assert.equal(skippedRow({ ...ONE_OFF_SKIPPED, title: '' }).title, '（无标题）')
})

test('the toolbar entry shows the count, and 本周无跳过 when the week is clean', () => {
  assert.equal(skippedButtonLabel(2), '已跳过 2')
  assert.equal(skippedButtonLabel(0), SKIPPED_EMPTY_TEXT)
  assert.equal(skippedButtonLabel(0), '本周无跳过')
  assert.equal(skippedButtonLabel(undefined), '本周无跳过')
  assert.match(skippedButtonTitle(0), /本周无跳过/)
  assert.match(skippedButtonTitle(3), /已跳过/)
})

// ----------------------------------------------------------- store behaviour

function installBackend({ week = [], skipped = [] } = {}) {
  const calls = []
  const state = { week: [...week], skipped: [...skipped] }
  const app = {
    GetOccurrences: (from, to) => {
      calls.push({ method: 'GetOccurrences', from, to })
      return state.week
    },
    GetSkippedOccurrences: (from, to) => {
      calls.push({ method: 'GetSkippedOccurrences', from, to })
      return state.skipped
    },
    RestoreOccurrence: (id) => {
      calls.push({ method: 'RestoreOccurrence', id })
      // Restoring puts the slot back into the week view and out of the list.
      const row = state.skipped.find((o) => o.id === id)
      state.skipped = state.skipped.filter((o) => o.id !== id)
      if (row) state.week = [...state.week, { ...row, status: 'active', skipReason: '', phoneDeletedAt: 0 }]
      return row ? { ...row, status: 'active' } : null
    },
    GetSyncStatus: () => ({ state: 'idle', lastSyncAt: 0, lastError: '', pendingChanges: 0 }),
    GetCalendars: () => [],
    GetSettings: () => ({}),
  }
  globalThis.go = { main: { App: app } }
  return { calls, state }
}

function freshStore() {
  setActivePinia(createPinia())
  return usePlannerStore()
}

test('the list comes from GetSkippedOccurrences, so a skipped one-off is found', async () => {
  const { calls } = installBackend({ week: [], skipped: [ONE_OFF_SKIPPED] })
  try {
    const store = freshStore()
    const { startMs, endMs } = weekRangeMs(new Date(2026, 11, 3).getTime())
    await store.loadRange(startMs, endMs)

    // The week grid shows nothing (GetOccurrences hides skipped rows)...
    assert.deepEqual(store.occurrences, [])
    // ...yet the one-off plan is in the list.
    assert.equal(store.skipped.length, 1)
    assert.equal(skippedRows(store.skipped)[0].title, '一次性体检')

    const methods = calls.map((c) => c.method)
    assert.ok(methods.includes('GetSkippedOccurrences'), 'the list must read GetSkippedOccurrences')
    const call = calls.find((c) => c.method === 'GetSkippedOccurrences')
    assert.equal(call.from, startMs)
    assert.equal(call.to, endMs)
    assert.equal(store.skippedCount, 1)
  } finally {
    delete globalThis.go
  }
})

test('恢复本次 calls RestoreOccurrence(id) and refreshes the week + the list', async () => {
  const { calls } = installBackend({ week: [], skipped: [ONE_OFF_SKIPPED] })
  try {
    const store = freshStore()
    const { startMs, endMs } = weekRangeMs(new Date(2026, 11, 3).getTime())
    await store.loadRange(startMs, endMs)
    assert.equal(store.skipped.length, 1)
    assert.equal(store.occurrences.length, 0)

    const before = calls.length
    await store.restoreSkipped('occ-once-1')
    const after = calls.slice(before)
    const methods = after.map((c) => c.method)

    const restore = after.find((c) => c.method === 'RestoreOccurrence')
    assert.ok(restore, 'the restore button must call RestoreOccurrence')
    assert.equal(restore.id, 'occ-once-1', 'RestoreOccurrence takes the occurrence id')
    // The refresh happens in the same click: no sync round is needed.
    assert.equal(methods.filter((m) => m === 'GetOccurrences').length, 1)
    assert.equal(methods.filter((m) => m === 'GetSkippedOccurrences').length, 1)

    assert.equal(store.skipped.length, 0, 'the restored row leaves the list')
    assert.equal(store.occurrences.length, 1, 'the restored row is back in the week view')
    assert.equal(store.error, '')
  } finally {
    delete globalThis.go
  }
})

test('a failing skipped query never breaks the week view', async () => {
  installBackend({ week: [ONE_OFF_SKIPPED], skipped: [ONE_OFF_SKIPPED] })
  // The old backend has no GetSkippedOccurrences: the week must still load.
  delete globalThis.go.main.App.GetSkippedOccurrences
  try {
    const store = freshStore()
    const { startMs, endMs } = weekRangeMs(new Date(2026, 11, 3).getTime())
    await store.loadRange(startMs, endMs)
    assert.deepEqual(store.skipped, [])
    assert.equal(store.occurrences.length, 1)
  } finally {
    delete globalThis.go
  }
})

// ------------------------------------------------------------------ UI wiring

test('App.vue renders the 已跳过 entry and routes the restore to the store', () => {
  const app = src('src', 'App.vue')
  assert.match(app, /import SkippedList from '\.\/components\/SkippedList\.vue'/)
  assert.match(app, /data-testid="open-skipped"/)
  assert.match(app, /:disabled="!skippedCount"/)
  assert.match(app, /:items="store\.visibleSkipped"/)
  assert.match(app, /:projects="store\.projects"/)
  assert.match(app, /skippedButtonLabel/)
  assert.match(app, /await store\.restoreSkipped\(id\)/)
  // The store owns the two bindings of this feature.
  const store = src('src', 'stores', 'planner.js')
  assert.match(store, /invoke\('GetSkippedOccurrences'/)
  assert.match(store, /async restoreSkipped\(id\)[\s\S]{0,120}RestoreOccurrence/)

  // The panel renders the reason + the restore button per row, and the project
  // label so a filtered list still says which project each skip belongs to.
  const panel = src('src', 'components', 'SkippedList.vue')
  assert.match(panel, /skippedRows\(props\.items, props\.projects\)/)
  assert.match(panel, /data-testid="skipped-restore"/)
  assert.match(panel, /row\.reasonLine/)
  assert.match(panel, /row\.slotLabel/)
  assert.match(panel, /row\.projectLabel/)
  assert.match(panel, /data-testid="skipped-empty"/)
})
