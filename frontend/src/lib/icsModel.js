// ICS subscription model.
//
// A subscription is a URL the user pastes: there is no discovery round for it, so
// the settings page owns the whole lifecycle (add → tick → delete). The Go side
// validates the address again (a `.ics` feed is read-only and its URL may carry a
// token), this module only makes the form fail fast with a readable message.

import { formatSyncTime } from './weekView.js'

export const ICS_SOURCE = 'ics'

// EMPTY_SUBSCRIPTION is the draft of the add form.
export const EMPTY_SUBSCRIPTION = Object.freeze({ url: '', name: '', color: '' })

const HEX = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/

// emptySubscription returns a fresh draft (the form mutates it in place).
export function emptySubscription() {
  return { ...EMPTY_SUBSCRIPTION }
}

// subscriptionsOf keeps the subscribed feeds, in backend order.
export function subscriptionsOf(calendars) {
  return (Array.isArray(calendars) ? calendars : []).filter(
    (cal) => cal && typeof cal === 'object' && cal.source === ICS_SOURCE,
  )
}

// pickerCalendars is the CalDAV list of the "日历" fieldset: subscriptions have
// their own list, so one feed is never rendered twice.
export function pickerCalendars(calendars) {
  return (Array.isArray(calendars) ? calendars : []).filter(
    (cal) => cal && typeof cal === 'object' && cal.source !== ICS_SOURCE,
  )
}

// validateSubscription turns the draft into the AddICSSubscription request.
//
// url must be an absolute http(s) address without userinfo: credentials inside a
// URL would be written to SQLite and to the JSON export, which the DPAPI rule
// forbids. A token in the query string is fine — that is how iCloud/Google hand
// out a read-only feed.
export function validateSubscription(draft) {
  const source = draft && typeof draft === 'object' ? draft : {}
  const url = trim(source.url)
  if (!url) return { ok: false, error: '请填写订阅地址' }

  let parsed
  try {
    parsed = new URL(url)
  } catch {
    return { ok: false, error: '订阅地址必须是完整的链接（含 http:// 或 https://）' }
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    return { ok: false, error: '只支持 http(s) 订阅地址' }
  }
  if (!parsed.hostname) return { ok: false, error: '订阅地址没有主机名' }
  if (parsed.username || parsed.password) {
    return { ok: false, error: '订阅地址里不能带账号密码' }
  }

  const color = trim(source.color)
  if (color && !HEX.test(color)) return { ok: false, error: '颜色必须是 #RGB 或 #RRGGBB' }

  return { ok: true, request: { url, name: trim(source.name), color } }
}

// subscriptionLabel is the row text: the user's name, the host, the raw URL.
export function subscriptionLabel(calendar) {
  if (!calendar || typeof calendar !== 'object') return ''
  const name = trim(calendar.displayName)
  if (name) return name
  return subscriptionHost(calendar.url) || calendar.id || ''
}

// subscriptionHost is the default name of a feed.
export function subscriptionHost(url) {
  try {
    return new URL(String(url ?? '')).hostname || ''
  } catch {
    return ''
  }
}

// subscriptionState summarises the last round of one feed for its row badge:
// a failure is red and keeps the detail in the tooltip, a success shows the time.
export function subscriptionState(calendar) {
  const cal = calendar && typeof calendar === 'object' ? calendar : {}
  const failure = trim(cal.lastError)
  if (failure) return { text: '失败', error: true, detail: failure }

  const at = formatSyncTime(cal.lastSyncAt)
  if (at) return { text: `已同步 ${at}`, error: false, detail: '' }
  return { text: '未同步', error: false, detail: '' }
}

function trim(value) {
  return String(value ?? '').trim()
}
