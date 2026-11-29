// AC-13 (frontend half) / AC-11 (settings page): the password fields are
// write-only and an untouched field is never sent back.
//
// The Go side proves the sentinel never reaches SQLite/logs; these tests prove
// the UI never renders or echoes it.

import { test } from 'node:test'
import assert from 'node:assert/strict'

import {
  EMPTY_SETTINGS,
  PASSWORD_FIELDS,
  passwordPlaceholder,
  selectWrite,
  testResultLine,
  toForm,
  toPayload,
  toggleRead,
  writeCandidates,
} from '../src/lib/settingsModel.js'

const STORED_SENTINEL = 'onlk-sentinel-do-not-echo'

test('toForm never prefills a password', () => {
  const form = toForm({
    wecomUrl: 'https://caldav.wecom.example/',
    wecomUsername: 'user',
    icloudUrl: 'https://caldav.icloud.com/',
    icloudUsername: 'user@example.com',
    writeCalendarId: 'cal-1',
    syncIntervalMinutes: 15,
    readWindowWeeks: 3,
    windowDays: 21,
    launchAtStartup: true,
    theme: 'dark',
    readCalendarIds: ['cal-2'],
    wecomPasswordStored: true,
    icloudPasswordStored: true,
    // Even if a broken backend echoed one, the form must drop it.
    wecomPassword: STORED_SENTINEL,
    icloudPassword: STORED_SENTINEL,
  })
  for (const field of PASSWORD_FIELDS) {
    assert.equal(form[field], '', `${field} must stay empty`)
  }
  assert.equal(form.wecomPasswordStored, true)
  assert.equal(form.icloudPasswordStored, true)
  assert.equal(form.syncIntervalMinutes, 15)
  assert.deepEqual(form.readCalendarIds, ['cal-2'])
})

test('toPayload never carries a stored password', () => {
  const settings = {
    ...EMPTY_SETTINGS,
    wecomUsername: 'user',
    wecomPasswordStored: true,
    icloudPasswordStored: true,
    readCalendarIds: [],
  }
  const payload = toPayload(toForm(settings))
  for (const field of PASSWORD_FIELDS) {
    assert.equal(Object.prototype.hasOwnProperty.call(payload, field), false, `${field} must be omitted`)
  }
  assert.equal(JSON.stringify(payload).includes(STORED_SENTINEL), false)
  assert.ok(Array.isArray(payload.readCalendarIds))
})

test('toPayload sends a password only when the user typed one', () => {
  const form = toForm(EMPTY_SETTINGS)
  form.wecomPassword = 'typed-wecom-password'
  const payload = toPayload(form)
  assert.equal(payload.wecomPassword, 'typed-wecom-password')
  assert.equal(Object.prototype.hasOwnProperty.call(payload, 'icloudPassword'), false)
})

test('numbers are clamped to the ranges the backend accepts', () => {
  const payload = toPayload({ ...toForm(EMPTY_SETTINGS), syncIntervalMinutes: 99999, readWindowWeeks: 99, windowDays: 999 })
  assert.equal(payload.syncIntervalMinutes, 24 * 60)
  assert.equal(payload.readWindowWeeks, 8)
  assert.equal(payload.windowDays, 31)

  const low = toPayload({ ...toForm(EMPTY_SETTINGS), syncIntervalMinutes: -4, readWindowWeeks: 0, windowDays: 1 })
  assert.equal(low.syncIntervalMinutes, 1)
  assert.equal(low.readWindowWeeks, 4) // 0 means "unset" → default, same as the backend
  assert.equal(low.windowDays, 7)

  // Defaults of EMPTY_SETTINGS match PLAN 8.3.
  const empty = toPayload(toForm(EMPTY_SETTINGS))
  assert.equal(empty.syncIntervalMinutes, 5)
  assert.equal(empty.readWindowWeeks, 4)
  assert.equal(empty.windowDays, 14)
})

test('calendar selection helpers', () => {
  assert.deepEqual(toggleRead([], 'a'), ['a'])
  assert.deepEqual(toggleRead(['a', 'b'], 'a'), ['b'])
  assert.deepEqual(toggleRead(undefined, 'x'), ['x'])

  const calendars = [
    { id: 'wecom-1', source: 'wecom' },
    { id: 'sync-1', source: 'icloud' },
    { id: 'other-1', source: 'icloud' },
  ]
  assert.deepEqual(writeCandidates(calendars).map((c) => c.id), ['sync-1', 'other-1'])

  const selected = selectWrite(calendars, 'sync-1')
  assert.equal(selected.filter((c) => c.isWrite).length, 1)
  assert.equal(selected.find((c) => c.id === 'sync-1').isWrite, true)

  const cleared = selectWrite(calendars, '')
  assert.equal(cleared.filter((c) => c.isWrite).length, 0)
})

test('password placeholder explains the write-only field', () => {
  assert.equal(passwordPlaceholder(true), '已保存（留空表示不修改）')
  assert.equal(passwordPlaceholder(false), '未保存')
})

test('testResultLine renders the redacted connection result', () => {
  assert.equal(testResultLine({ ok: true, message: '发现 3 个日历' }), '连接成功：发现 3 个日历')
  assert.equal(testResultLine({ ok: false, message: '认证失败' }), '连接失败：认证失败')
  assert.equal(testResultLine({ ok: true, message: '' }), '连接成功')
  assert.equal(testResultLine(null), '')
})
