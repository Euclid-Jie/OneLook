// Pure model for the 对话新建 entry point:
//
//   LLM reply.action → validated prefill → 新建计划 dialog
//
// It writes nothing: it only produces the `prefill` that opens SeriesDialog, and
// the user still saves through the normal CreateSeries binding (the same App
// method onelook-cli drives).

import { parseDate } from './rrulePresets.js'

const CLOCK = /^([01]\d|2[0-3]):[0-5]\d$/

export const AI_PANEL_TITLE = '对话新建日程'

// clampDuration keeps a sane 1..1440 minute span, defaulting to one hour.
export function clampDuration(value) {
  const n = Number.parseInt(value, 10)
  if (!Number.isFinite(n) || n <= 0) return 60
  return Math.min(24 * 60, n)
}

// validateAction turns one LLM plan.action into a SeriesDialog prefill. It
// mirrors the backend buildSeries validation so an unusable action is refused
// here with a readable line instead of failing after the dialog opens.
export function validateAction(action) {
  if (!action || typeof action !== 'object') {
    return { ok: false, error: '没有可保存的日程建议', prefill: null }
  }
  const title = String(action.title || '').trim()
  if (!title) return { ok: false, error: '日程建议缺少标题', prefill: null }
  const startDate = String(action.startDate || '').trim()
  if (!parseDate(startDate)) return { ok: false, error: '日程建议缺少有效日期（YYYY-MM-DD）', prefill: null }
  const allDay = Boolean(action.allDay)
  let defaultTime = ''
  let durationMinutes = 0
  if (!allDay) {
    defaultTime = String(action.defaultTime || '').trim()
    if (!CLOCK.test(defaultTime)) {
      return { ok: false, error: '日程建议缺少有效开始时间（HH:MM）', prefill: null }
    }
    durationMinutes = clampDuration(action.durationMinutes)
  }
  const rrule = String(action.rrule || '').trim().toUpperCase()
  const notes = String(action.notes || '').trim()
  const prefill = { title, notes, rrule, startDate, defaultTime, durationMinutes, allDay }
  return { ok: true, error: '', prefill, summary: actionSummary(prefill) }
}

// actionSummary is the one-line card the AI panel shows before the user accepts.
export function actionSummary(prefill) {
  if (!prefill) return ''
  const when = prefill.allDay ? '全天' : `${prefill.defaultTime} · ${prefill.durationMinutes} 分钟`
  const rule = prefill.rrule ? ` · ${prefill.rrule}` : ' · 一次性'
  return `${prefill.title} · ${prefill.startDate} ${when}${rule}`
}

// aiConfigured reports whether the chat endpoint has what it needs.
export function aiConfigured(settings) {
  if (!settings) return false
  return Boolean(String(settings.aiBaseUrl || '').trim() && String(settings.aiModel || '').trim())
}
