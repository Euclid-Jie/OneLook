// Settings page model (PLAN 8.3).
//
// The password rule is the important part: GetSettings never carries a stored
// password, and an empty password input means "keep the stored one", so the
// payload never contains a password unless the user typed a new one.

export const EMPTY_SETTINGS = {
  wecomUrl: '',
  wecomUsername: '',
  icloudUrl: '',
  icloudUsername: '',
  writeCalendarId: '',
  syncIntervalMinutes: 5,
  readWindowWeeks: 4,
  windowDays: 14,
  launchAtStartup: false,
  theme: 'system',
  readCalendarIds: [],
}

export const SYNC_INTERVAL_RANGE = { min: 1, max: 24 * 60 }
export const READ_WINDOW_RANGE = { min: 1, max: 8 }
export const WINDOW_DAYS_RANGE = { min: 7, max: 31 }
export const THEMES = [
  { id: 'system', label: '跟随系统' },
  { id: 'light', label: '浅色' },
  { id: 'dark', label: '深色' },
]

// PASSWORD_FIELDS are write-only: they are never prefilled from GetSettings.
export const PASSWORD_FIELDS = ['wecomPassword', 'icloudPassword']

// --------------------------------------------------------------- SP migration
//
// ImportSPRules is a one-shot, fixed migration (PLAN 10): the three SP rules,
// no history. The dialog asks for a second confirmation first and then renders
// the created/skipped counters — a repeated click answers 0/3, which is a
// normal answer, not an error.
export const SP_IMPORT_RULES = [
  { title: '更新净值', cadence: '每周二' },
  { title: '更新代销材料', cadence: '每周二' },
  { title: '后维月报 图片', cadence: '每月第一个周三' },
]

export const SP_IMPORT_CONFIRM_TEXT =
  '只导入固定 3 条循环规则（更新净值 / 更新代销材料 / 后维月报 图片），不导入历史已完成任务；已存在的规则不会覆盖。'

export const SP_IMPORT_ACTION_LABEL = '导入 SP 三条规则'

// spImportSummary renders the ImportResult counters, e.g. "新建 3 条，已存在 0 条".
export function spImportSummary(result) {
  const created = Math.max(0, Number(result?.created) || 0)
  const skipped = Math.max(0, Number(result?.skipped) || 0)
  return `新建 ${created} 条，已存在 ${skipped} 条`
}

// toForm maps a GetSettings payload to the form state.
export function toForm(settings) {
  const source = settings || {}
  return {
    wecomUrl: source.wecomUrl || '',
    wecomUsername: source.wecomUsername || '',
    icloudUrl: source.icloudUrl || '',
    icloudUsername: source.icloudUsername || '',
    writeCalendarId: source.writeCalendarId || '',
    syncIntervalMinutes: clamp(source.syncIntervalMinutes, SYNC_INTERVAL_RANGE, 5),
    readWindowWeeks: clamp(source.readWindowWeeks, READ_WINDOW_RANGE, 4),
    windowDays: clamp(source.windowDays, WINDOW_DAYS_RANGE, 14),
    launchAtStartup: Boolean(source.launchAtStartup),
    theme: source.theme || 'system',
    readCalendarIds: Array.isArray(source.readCalendarIds) ? [...source.readCalendarIds] : [],
    // Always empty: a stored password is only reported through the flags.
    wecomPassword: '',
    icloudPassword: '',
    wecomPasswordStored: Boolean(source.wecomPasswordStored),
    icloudPasswordStored: Boolean(source.icloudPasswordStored),
  }
}

// toPayload builds the SaveSettings body. Empty password fields are omitted so
// the backend keeps whatever the vault already holds.
export function toPayload(form) {
  const payload = {
    wecomUrl: trim(form.wecomUrl),
    wecomUsername: trim(form.wecomUsername),
    icloudUrl: trim(form.icloudUrl),
    icloudUsername: trim(form.icloudUsername),
    writeCalendarId: trim(form.writeCalendarId),
    syncIntervalMinutes: clamp(form.syncIntervalMinutes, SYNC_INTERVAL_RANGE, 5),
    readWindowWeeks: clamp(form.readWindowWeeks, READ_WINDOW_RANGE, 4),
    windowDays: clamp(form.windowDays, WINDOW_DAYS_RANGE, 14),
    launchAtStartup: Boolean(form.launchAtStartup),
    theme: trim(form.theme) || 'system',
    readCalendarIds: Array.isArray(form.readCalendarIds) ? [...form.readCalendarIds] : [],
  }
  for (const field of PASSWORD_FIELDS) {
    const value = form[field]
    if (typeof value === 'string' && value !== '') payload[field] = value
  }
  return payload
}

// toggleRead adds/removes one calendar from the read selection.
export function toggleRead(ids, id) {
  const list = Array.isArray(ids) ? [...ids] : []
  const index = list.indexOf(id)
  if (index >= 0) list.splice(index, 1)
  else list.push(id)
  return list
}

// writeCandidates keeps only iCloud calendars: only they can hold is_write.
export function writeCandidates(calendars = []) {
  return calendars.filter((cal) => cal.source === 'icloud')
}

// selectWrite enforces "is_write 最多一个": the returned list has at most one.
export function selectWrite(calendars = [], writeID) {
  return calendars.map((cal) => ({ ...cal, isWrite: Boolean(writeID) && cal.id === writeID }))
}

// passwordPlaceholder explains the write-only field.
export function passwordPlaceholder(stored) {
  return stored ? '已保存（留空表示不修改）' : '未保存'
}

// testResultLine renders the redacted "测试连接" result.
export function testResultLine(result) {
  if (!result) return ''
  const ok = result.ok ? '连接成功' : '连接失败'
  return result.message ? `${ok}：${result.message}` : ok
}

function trim(value) {
  return String(value ?? '').trim()
}

function clamp(value, range, fallback) {
  const n = Number.parseInt(value, 10)
  if (!Number.isFinite(n) || n === 0) return fallback
  return Math.min(range.max, Math.max(range.min, n))
}
