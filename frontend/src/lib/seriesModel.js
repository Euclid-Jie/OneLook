// Series dialog model: draft ⇄ SeriesRequest, rule-change detection and the
// confirm gate for destroyed overrides/skips.

import { buildRRule, parseRRule, parseDate, weekdayCode } from './rrulePresets.js'
import { toDateKey } from './weekView.js'

export const MAX_TITLE = 200

// emptyDraft builds a new plan; `prefill` comes from a click on empty space or
// from an LLM schedule proposal: title / notes / rrule are all optional prefill
// fields so the dialog opens with what the proposal already knows.
export function emptyDraft(prefill = {}) {
  const startDate = prefill.startDate || toDateKey(new Date())
  const rule = prefill.rrule ? parseRRule(prefill.rrule) : null
  const byDay = prefill.byDay || (rule && rule.byDay.length ? rule.byDay : [weekdayCode(startDate)])
  return {
    title: typeof prefill.title === 'string' ? prefill.title : '',
    notes: typeof prefill.notes === 'string' ? prefill.notes : '',
    category: '',
    // Project attribution: "" means 未分组. A prefill from the sidebar carries
    // the currently selected project so a plan never lands in a hidden bucket.
    projectId: typeof prefill.projectId === 'string' ? prefill.projectId : '',
    allDay: Boolean(prefill.allDay),
    startDate,
    defaultTime: prefill.defaultTime || '09:00',
    durationMinutes: prefill.durationMinutes > 0 ? prefill.durationMinutes : 30,
    preset: rule ? rule.preset : prefill.preset || 'none',
    interval: rule ? rule.interval : prefill.interval || 1,
    byDay,
    monthDay: rule && rule.monthDay ? rule.monthDay : prefill.monthDay || (parseDate(startDate) || new Date()).getDate(),
    ordinal: rule ? rule.ordinal : prefill.ordinal || 1,
    end: rule ? rule.end : prefill.end || { mode: 'never', until: '', count: 12 },
    timezone: prefill.timezone || 'Asia/Shanghai',
  }
}

// draftFromSeries fills the form from a SeriesView (GetSeries).
export function draftFromSeries(series) {
  if (!series) return emptyDraft()
  const rule = parseRRule(series.rrule)
  return {
    ...emptyDraft({
      startDate: series.startDate,
      allDay: series.allDay,
      defaultTime: series.defaultTime || '09:00',
      durationMinutes: series.durationMinutes > 0 ? series.durationMinutes : 30,
      timezone: series.timezone || 'Asia/Shanghai',
    }),
    title: series.title || '',
    notes: series.notes || '',
    category: series.category || '',
    projectId: typeof series.projectId === 'string' ? series.projectId : '',
    preset: rule.preset,
    interval: rule.interval,
    byDay: rule.byDay.length ? rule.byDay : [weekdayCode(series.startDate)],
    monthDay: rule.monthDay || (parseDate(series.startDate) || new Date()).getDate(),
    ordinal: rule.ordinal,
    end: rule.end,
  }
}

// draftToRequest is what CreateSeries / UpdateSeries receive.
export function draftToRequest(draft) {
  const allDay = Boolean(draft.allDay)
  return {
    title: String(draft.title || '').trim(),
    notes: String(draft.notes || '').trim(),
    category: String(draft.category || '').trim(),
    // Always an explicit value: "" clears the attribution, an id sets it. The
    // dialog keeps the current project in the list even when it is archived, so
    // an untouched dropdown round-trips to the same grouping.
    projectId: typeof draft.projectId === 'string' ? draft.projectId : '',
    rrule: buildRRule(draft),
    startDate: draft.startDate,
    defaultTime: allDay ? '' : draft.defaultTime,
    durationMinutes: allDay ? 0 : Number(draft.durationMinutes) || 0,
    allDay,
    timezone: draft.timezone || 'Asia/Shanghai',
  }
}

// validateDraft mirrors the Go validation (buildSeries) so the dialog can show
// the error before the round trip.
export function validateDraft(draft) {
  const request = draftToRequest(draft)
  if (!request.title) return { ok: false, error: '标题不能为空' }
  if ([...request.title].length > MAX_TITLE) return { ok: false, error: '标题过长' }
  if (!parseDate(request.startDate)) return { ok: false, error: '开始日期必须是 YYYY-MM-DD' }
  if (!request.allDay) {
    if (!/^([01]\d|2[0-3]):[0-5]\d$/.test(request.defaultTime)) {
      return { ok: false, error: '开始时间必须是 HH:MM' }
    }
    if (request.durationMinutes <= 0 || request.durationMinutes > 24 * 60) {
      return { ok: false, error: '时长必须在 1 到 1440 分钟之间' }
    }
  }
  if (draft.end?.mode === 'until' && !parseDate(draft.end.until)) {
    return { ok: false, error: '结束日期必须是 YYYY-MM-DD' }
  }
  if (draft.end?.mode === 'count' && !(Number(draft.end.count) > 0)) {
    return { ok: false, error: '次数必须大于 0' }
  }
  return { ok: true, error: '', request }
}

// ruleChanged mirrors recurrence.ruleChanged: only these fields destroy window
// rows, a title/notes edit must not nag the user.
export function ruleChanged(original, request) {
  if (!original || !request) return false
  const before = normaliseTiming(original)
  const after = normaliseTiming(request)
  return (
    before.rrule !== after.rrule ||
    before.startDate !== after.startDate ||
    before.allDay !== after.allDay ||
    before.defaultTime !== after.defaultTime ||
    before.durationMinutes !== after.durationMinutes
  )
}

function normaliseTiming(value) {
  const allDay = Boolean(value.allDay)
  return {
    rrule: String(value.rrule || '').trim().toUpperCase(),
    startDate: String(value.startDate || '').trim(),
    allDay,
    defaultTime: allDay ? '' : String(value.defaultTime || '').trim(),
    durationMinutes: allDay ? 0 : Number(value.durationMinutes) || 0,
  }
}

// affectedAdjustments lists the window rows a rule change would delete.
export function affectedAdjustments(occurrences = [], seriesID) {
  return occurrences
    .filter((o) => (!seriesID || o.seriesId === seriesID) && (o.status === 'overridden' || o.status === 'skipped'))
    .map((o) => ({ slotDate: o.slotDate, status: o.status }))
}

// preflightWarnings predicts the backend's RuleChangeWarnings message.
export function preflightWarnings({ original, request, occurrences = [], seriesID } = {}) {
  if (!original || !request) return []
  if (!ruleChanged(original, request)) return []
  const affected = affectedAdjustments(occurrences, seriesID || original.id)
  if (affected.length === 0) return []

  const moved = affected.filter((a) => a.status === 'overridden').map((a) => a.slotDate).sort()
  const skipped = affected.filter((a) => a.status === 'skipped').map((a) => a.slotDate).sort()
  const parts = []
  if (moved.length) parts.push(`已移动：${moved.join('、')}`)
  if (skipped.length) parts.push(`已跳过：${skipped.join('、')}`)
  return [
    `修改循环规则会删除这些日期的单独调整/跳过记录（共 ${affected.length} 条）— ${parts.join('；')}`,
  ]
}

// saveGate is the single decision point for "save or ask first".
//
//   saveGate({ warnings: preflight, confirmed: false }) → { action: 'confirm' }
//   saveGate({ warnings: preflight, confirmed: true })  → { action: 'save' }
//   saveGate({ warnings: [] })                          → { action: 'save' }
export function saveGate({ warnings = [], confirmed = false } = {}) {
  const list = (warnings || []).filter((w) => typeof w === 'string' && w.trim() !== '')
  if (list.length === 0) return { action: 'save', confirmed: false, warnings: [] }
  if (confirmed) return { action: 'save', confirmed: true, warnings: list }
  return { action: 'confirm', confirmed: false, warnings: list }
}

// previewLabel renders one preview row ("3/4 周三 09:00").
export function previewLabel(dateText, allDay, defaultTime) {
  const date = parseDate(dateText)
  if (!date) return dateText
  const weekday = ['周日', '周一', '周二', '周三', '周四', '周五', '周六'][date.getDay()]
  const head = `${date.getMonth() + 1}/${date.getDate()} ${weekday}`
  return allDay ? `${head} 全天` : `${head} ${defaultTime}`
}
