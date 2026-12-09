// The ICS subscription model: what the settings page accepts, what it refuses,
// and how one feed row renders.
//
// The Go side proves the fetch/parse/prune rules; these tests prove the form
// never pastes something the backend would have to reject, and that a
// subscription is never rendered twice (its own list vs. the CalDAV picker).

import { test } from 'node:test'
import assert from 'node:assert/strict'

import {
  EMPTY_SUBSCRIPTION,
  ICS_SOURCE,
  emptySubscription,
  pickerCalendars,
  subscriptionHost,
  subscriptionLabel,
  subscriptionState,
  subscriptionsOf,
  validateSubscription,
} from '../src/lib/icsModel.js'

test('validateSubscription accepts a plain feed URL', () => {
  const check = validateSubscription({
    url: '  https://feeds.example.com/holidays.ics?token=abc  ',
    name: '  节假日  ',
    color: '#2f6fed',
  })
  assert.equal(check.ok, true)
  assert.deepEqual(check.request, {
    url: 'https://feeds.example.com/holidays.ics?token=abc',
    name: '节假日',
    color: '#2f6fed',
  })
})

test('validateSubscription trims an empty name and colour instead of inventing them', () => {
  const check = validateSubscription({ url: 'https://example.com/a.ics', name: '   ', color: '' })
  assert.equal(check.ok, true)
  assert.equal(check.request.name, '')
  assert.equal(check.request.color, '')
})

test('validateSubscription refuses what the backend would refuse', () => {
  const cases = [
    [{ url: '' }, '请填写订阅地址'],
    [{ url: '   ' }, '请填写订阅地址'],
    [{}, '请填写订阅地址'],
    [null, '请填写订阅地址'],
    [{ url: 'not a url' }, '订阅地址必须是完整的链接（含 http:// 或 https://）'],
    [{ url: 'feeds.example.com/a.ics' }, '订阅地址必须是完整的链接（含 http:// 或 https://）'],
    [{ url: 'ftp://example.com/a.ics' }, '只支持 http(s) 订阅地址'],
    [{ url: 'https://user:secret@example.com/a.ics' }, '订阅地址里不能带账号密码'],
    [{ url: 'https://example.com/a.ics', color: 'blue' }, '颜色必须是 #RGB 或 #RRGGBB'],
  ]
  for (const [draft, expected] of cases) {
    const check = validateSubscription(draft)
    assert.equal(check.ok, false, `${JSON.stringify(draft)} must be refused`)
    assert.equal(check.error, expected)
  }
})

test('a subscription is listed once: its own list, never the CalDAV picker', () => {
  const calendars = [
    { id: 'cal-1', source: 'wecom', displayName: '企微' },
    { id: 'sub-1', source: ICS_SOURCE, displayName: '节假日' },
    { id: 'cal-2', source: 'icloud', displayName: 'Sp Sync', isWrite: true },
    { id: 'sub-2', source: ICS_SOURCE, displayName: '' },
  ]
  assert.deepEqual(subscriptionsOf(calendars).map((c) => c.id), ['sub-1', 'sub-2'])
  assert.deepEqual(pickerCalendars(calendars).map((c) => c.id), ['cal-1', 'cal-2'])
  assert.deepEqual(subscriptionsOf(null), [])
  assert.deepEqual(pickerCalendars(undefined), [])
  // Malformed rows must not crash the settings page.
  assert.deepEqual(subscriptionsOf([null, 42, {}]), [])
})

test('labels never render an empty row', () => {
  assert.equal(subscriptionLabel({ displayName: '节假日' }), '节假日')
  assert.equal(subscriptionLabel({ displayName: '', url: 'https://feeds.example.com/a.ics' }), 'feeds.example.com')
  assert.equal(subscriptionLabel({ displayName: '   ', url: 'https://feeds.example.com/a.ics' }), 'feeds.example.com')
  // A URL that does not parse falls back to the id, never to "".
  assert.equal(subscriptionLabel({ displayName: '', url: 'oops', id: 'abc123' }), 'abc123')
  assert.equal(subscriptionLabel(null), '')
  assert.equal(subscriptionHost('https://feeds.example.com/x.ics'), 'feeds.example.com')
  assert.equal(subscriptionHost('oops'), '')
  assert.equal(subscriptionHost(undefined), '')
})

test('subscriptionState reports the last round in one badge', () => {
  const stamp = Date.UTC(2026, 10, 30, 1, 30) // 09:30 CST
  const ok = subscriptionState({ lastSyncAt: stamp, lastError: '' })
  assert.equal(ok.error, false)
  assert.match(ok.text, /^已同步 \d{2}:\d{2}$/)
  assert.equal(ok.detail, '')

  assert.deepEqual(subscriptionState({ lastSyncAt: 0, lastError: '' }), {
    text: '未同步',
    error: false,
    detail: '',
  })

  const failed = subscriptionState({ lastSyncAt: stamp, lastError: 'feed: HTTP 401' })
  assert.equal(failed.error, true)
  assert.equal(failed.text, '失败')
  assert.equal(failed.detail, 'feed: HTTP 401')

  // A null row reads as "never synced" instead of throwing.
  assert.equal(subscriptionState(null).text, '未同步')
})

test('emptySubscription hands out a fresh mutable draft', () => {
  assert.deepEqual(emptySubscription(), { url: '', name: '', color: '' })
  assert.equal(emptySubscription() === emptySubscription(), false)
  assert.equal(EMPTY_SUBSCRIPTION.url, '')
})
