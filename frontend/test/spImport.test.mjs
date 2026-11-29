// AC-12: the settings page imports the three fixed SP rules.
//
// The contract has three parts:
//  1. ImportSPRules only runs after a second confirmation (二次确认);
//  2. the created/skipped counters are shown, and a repeated import
//     (created=0 / skipped=3) is NOT an error;
//  3. the week view is refreshed afterwards, without waiting for a sync round.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { createPinia, setActivePinia } from 'pinia'

import {
  SP_IMPORT_ACTION_LABEL,
  SP_IMPORT_CONFIRM_TEXT,
  SP_IMPORT_RULES,
  spImportSummary,
} from '../src/lib/settingsModel.js'
import { usePlannerStore } from '../src/stores/planner.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')

// The button block of one data-testid, so "which click runs the import" can be
// asserted without a DOM.
function buttonBlock(source, testid) {
  const at = source.indexOf(`data-testid="${testid}"`)
  assert.ok(at > 0, `missing data-testid="${testid}"`)
  const open = source.lastIndexOf('<button', at)
  const close = source.indexOf('</button>', at)
  assert.ok(open >= 0 && close > at, `malformed button block for ${testid}`)
  return source.slice(open, close + '</button>'.length)
}

test('spImportSummary renders the created/skipped counters', () => {
  assert.equal(spImportSummary({ created: 3, skipped: 0 }), '新建 3 条，已存在 0 条')
  assert.equal(spImportSummary({ created: 0, skipped: 3 }), '新建 0 条，已存在 3 条')
  // A missing answer must not print "undefined".
  assert.equal(spImportSummary(null), '新建 0 条，已存在 0 条')
  assert.equal(spImportSummary({ created: '2', skipped: undefined }), '新建 2 条，已存在 0 条')
})

test('the confirmation text says "3 fixed rules, no history"', () => {
  assert.match(SP_IMPORT_CONFIRM_TEXT, /3 条/)
  assert.match(SP_IMPORT_CONFIRM_TEXT, /不导入历史/)
  assert.equal(SP_IMPORT_ACTION_LABEL, '导入 SP 三条规则')
  assert.equal(SP_IMPORT_RULES.length, 3)
  assert.deepEqual(
    SP_IMPORT_RULES.map((rule) => rule.title),
    ['更新净值', '更新代销材料', '后维月报 图片'],
  )
})

test('the dialog gates ImportSPRules behind the second confirmation', () => {
  const dialog = src('src', 'components', 'SettingsDialog.vue')

  // The first button only opens the confirmation box.
  const first = buttonBlock(dialog, 'sp-import')
  assert.match(first, /spConfirm = true/)
  assert.doesNotMatch(first, /store\.importSPRules/, '导入 must not run before the confirmation')

  // The confirmation box exists, explains itself and holds the real action.
  assert.match(dialog, /data-testid="sp-import-confirm"/)
  assert.match(dialog, /SP_IMPORT_CONFIRM_TEXT/)
  const confirm = buttonBlock(dialog, 'sp-import-ok')
  assert.match(confirm, /runImport\(\)/)
  const cancel = buttonBlock(dialog, 'sp-import-cancel')
  assert.match(cancel, /spConfirm = false/)

  // The action calls the store and the result is rendered.
  assert.match(dialog, /const result = await store\.importSPRules\(\)/)
  assert.match(dialog, /spResult\.value = result/)
  assert.match(dialog, /data-testid="sp-import-result">\{\{ spImportSummary\(spResult\) \}\}/)

  // The rules rendered in the confirmation come from the model, not from a
  // hard-coded template list.
  assert.match(dialog, /v-for="rule in SP_IMPORT_RULES"/)
})

test('the store imports the rules and refreshes the week view', async () => {
  const calls = []
  let answer = { created: 3, skipped: 0, materialized: 2 }
  globalThis.go = {
    main: {
      App: {
        ImportSPRules: () => {
          calls.push('ImportSPRules')
          return answer
        },
        GetOccurrences: () => {
          calls.push('GetOccurrences')
          return []
        },
        GetSkippedOccurrences: () => {
          calls.push('GetSkippedOccurrences')
          return []
        },
        GetSyncStatus: () => {
          calls.push('GetSyncStatus')
          return { state: 'idle', lastSyncAt: 0, lastError: '', pendingChanges: 0 }
        },
      },
    },
  }
  try {
    setActivePinia(createPinia())
    const store = usePlannerStore()

    const first = await store.importSPRules()
    assert.deepEqual(first, { created: 3, skipped: 0, materialized: 2 })
    assert.equal(spImportSummary(first), '新建 3 条，已存在 0 条')
    assert.ok(calls.includes('ImportSPRules'))
    assert.ok(calls.includes('GetOccurrences'), '导入后必须刷新周视图')
    assert.equal(store.error, '')

    // A second click is idempotent: created 0 / skipped 3 and no error.
    const before = calls.length
    answer = { created: 0, skipped: 3, materialized: 0 }
    const second = await store.importSPRules()
    assert.equal(second.created, 0)
    assert.equal(second.skipped, 3)
    assert.equal(spImportSummary(second), '新建 0 条，已存在 3 条')
    assert.equal(store.error, '', '重复导入不是错误')
    const refresh = calls.slice(before)
    assert.equal(refresh.filter((m) => m === 'GetOccurrences').length, 1, 'repeated import still refreshes the week')
  } finally {
    delete globalThis.go
  }
})

test('a genuine import failure surfaces as an error instead of a fake success', async () => {
  globalThis.go = {
    main: {
      App: {
        ImportSPRules: () => Promise.reject(new Error('onelook: app is not ready')),
      },
    },
  }
  try {
    setActivePinia(createPinia())
    const store = usePlannerStore()
    await assert.rejects(() => store.importSPRules(), /not ready/)
    assert.match(store.error, /not ready/)
  } finally {
    delete globalThis.go
  }
})
