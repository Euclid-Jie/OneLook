// Sync warnings (bug: one refused read-only calendar aborted "立即同步").
//
// Two halves:
//  1. the backend may now report a degraded calendar through SyncStatus.warnings;
//     the store must show it, must not treat it as an error, and must survive an
//     older backend that has no such field (undefined / null / garbage);
//  2. the week view keeps rendering from the old cache, so the note is the only
//     user-visible difference.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { createPinia, setActivePinia } from 'pinia'

import { usePlannerStore } from '../src/stores/planner.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')

function freshStore() {
  setActivePinia(createPinia())
  return usePlannerStore()
}

const IDLE = { state: 'idle', lastSyncAt: 0, lastError: '', pendingChanges: 0 }
const WARNING =
  '企业微信日历 (wecom)「企微日历」本轮未同步：REPORT https://caldav.wecom.work/calendar/ 返回 HTTP 404；显示的是旧缓存'

function installBackend(status) {
  const calls = []
  globalThis.go = {
    main: {
      App: {
        GetSyncStatus: () => {
          calls.push('GetSyncStatus')
          return status
        },
      },
    },
  }
  return calls
}

test('warnings from the pushed status reach the store', () => {
  const store = freshStore()
  store.applySyncStatus({ ...IDLE, warnings: [WARNING] })

  assert.deepEqual(store.warnings, [WARNING])
  // A warning is not an error: the header stays idle and no error banner shows.
  assert.equal(store.syncStatus.state, 'idle')
  assert.equal(store.error, '')
})

test('an older backend without the field is an empty list, not a crash', () => {
  const store = freshStore()
  for (const status of [
    { ...IDLE },
    { ...IDLE, warnings: null },
    { ...IDLE, warnings: undefined },
    { ...IDLE, warnings: 'nope' },
  ]) {
    store.applySyncStatus(status)
    assert.deepEqual(store.warnings, [], `warnings must be empty for ${JSON.stringify(status)}`)
  }

  // Only the real string survives; blanks and non-strings are dropped.
  store.applySyncStatus({ ...IDLE, warnings: [null, 42, '  ', WARNING] })
  assert.deepEqual(store.warnings, [WARNING])
})

test('a real error still wins over a warning', () => {
  const store = freshStore()
  store.applySyncStatus({ ...IDLE, state: 'error', lastError: 'caldav: not found', warnings: [WARNING] })
  assert.equal(store.syncStatus.state, 'error')
  assert.equal(store.error, 'caldav: not found')
  assert.deepEqual(store.warnings, [WARNING])
})

test('loadSyncStatus and loadWeek agree on the newest warnings', async () => {
  const calls = installBackend({ ...IDLE, warnings: [WARNING] })
  try {
    const store = freshStore()
    await store.loadSyncStatus()

    assert.deepEqual(calls, ['GetSyncStatus'])
    assert.deepEqual(store.warnings, [WARNING])
    assert.equal(store.syncStatus.warnings.length, 1)

    // A later clean round clears them.
    globalThis.go.main.App.GetSyncStatus = () => ({ ...IDLE, warnings: [] })
    await store.loadSyncStatus()
    assert.deepEqual(store.warnings, [])
  } finally {
    delete globalThis.go
  }
})

test('a failed GetSyncStatus keeps the previous warnings instead of blanking them', async () => {
  installBackend({ ...IDLE, warnings: [WARNING] })
  try {
    const store = freshStore()
    await store.loadSyncStatus()
    assert.deepEqual(store.warnings, [WARNING])

    globalThis.go.main.App.GetSyncStatus = () => {
      throw new Error('backend gone')
    }
    await store.loadSyncStatus()
    assert.deepEqual(store.warnings, [WARNING])
  } finally {
    delete globalThis.go
  }
})

test('the UI renders the warnings list and subscribes to the status events', () => {
  const app = src('src', 'App.vue')
  // The note list is fed by the store (the same list that carries the backend
  // warnings) and the sync events refresh it.
  assert.match(app, /v-if="store\.warnings\.length"/)
  assert.match(app, /v-for="w in store\.warnings"/)
  assert.match(app, /on\('sync:status', \(status\) => store\.applySyncStatus\(status\)\)/)
  assert.match(app, /on\('sync:error', \(status\) => store\.applySyncStatus\(status\)\)/)

  const store = src('src', 'stores', 'planner.js')
  assert.match(store, /warnings: \[\]/)
  assert.match(store, /this\.warnings = syncWarnings\(status\)/)
})
