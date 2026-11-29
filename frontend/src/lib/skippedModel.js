// "已跳过" list model (PLAN 4.4).
//
// The week grid keeps hiding skipped occurrences (GetOccurrences contract), so
// RestoreOccurrence is only reachable through this list. Every row comes from
// GetSkippedOccurrences — a one-off plan that was skipped shows up here even
// though it never appears in the week view.
//
// The reason matters: "手动跳过" is a local decision, "手机删除" is a confirmed
// phone-side deletion (PLAN 5.4) and carries the detection timestamp.

import { UNGROUPED_LABEL } from './projectModel.js'
import { formatTime, toDateKey } from './weekView.js'

export const SKIP_REASON_LABELS = {
  user: '手动跳过',
  phone_deleted: '手机删除',
}

export const SKIP_REASON_FALLBACK = '已跳过'

export const SKIPPED_PANEL_TITLE = '本周已跳过'

export const SKIPPED_EMPTY_TEXT = '本周无跳过'

export const RESTORE_LABEL = '恢复本次'

const WEEKDAY_LABELS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']

// skipReasonLabel renders the reason of one skipped occurrence.
export function skipReasonLabel(skipReason) {
  return SKIP_REASON_LABELS[skipReason] || SKIP_REASON_FALLBACK
}

// formatSlotDay renders "11-30 周日" from epoch ms.
export function formatSlotDay(ms) {
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return ''
  return `${toDateKey(d).slice(5)} ${WEEKDAY_LABELS[d.getDay()]}`
}

// formatStamp renders "11-29 00:22" for the phone-deletion timestamp.
export function formatStamp(ms) {
  const d = new Date(ms)
  if (!Number.isFinite(ms) || ms <= 0 || Number.isNaN(d.getTime())) return ''
  return `${toDateKey(d).slice(5)} ${formatTime(ms)}`
}

// formatSlotRange renders the slot of one skipped occurrence:
// "11-30 周日 09:00–09:30", "11-30 周日 全天".
export function formatSlotRange(occurrence) {
  if (!occurrence) return ''
  const day = formatSlotDay(occurrence.startMs)
  if (!day) return ''
  if (occurrence.allDay) return `${day} 全天`
  const start = formatTime(occurrence.startMs)
  if (!Number.isFinite(occurrence.endMs) || occurrence.endMs <= occurrence.startMs) return `${day} ${start}`
  return `${day} ${start}–${formatTime(occurrence.endMs)}`
}

// skipReasonLine is the "原因" column: the bare label, plus the detection time
// for a phone deletion so the two causes are tellable apart at a glance.
export function skipReasonLine(occurrence) {
  const label = skipReasonLabel(occurrence?.skipReason)
  const stamp = formatStamp(occurrence?.phoneDeletedAt)
  if (occurrence?.skipReason === 'phone_deleted' && stamp) return `${label} · ${stamp}`
  return label
}

// skippedRow maps one OccurrenceView to what the panel renders. `projects` is the
// project list, so a row can show 项目名 / 未分组 next to the reason (the project
// filter applies to this list exactly like it does to the week grid).
export function skippedRow(occurrence, projects = []) {
  const skipReason = occurrence?.skipReason || ''
  const projectId = typeof occurrence?.projectId === 'string' ? occurrence.projectId : ''
  return {
    id: occurrence?.id || '',
    title: occurrence?.title || '（无标题）',
    // ISO day, handy for keying and for tests.
    slotDate: occurrence?.slotDate || '',
    slotLabel: formatSlotRange(occurrence),
    reasonCode: skipReason || 'unknown',
    reasonLabel: skipReasonLabel(skipReason),
    reasonLine: skipReasonLine(occurrence),
    phoneDeletedAt: Number(occurrence?.phoneDeletedAt) || 0,
    restoreLabel: RESTORE_LABEL,
    projectId,
    projectLabel: projectLineLabel(projectId, projects),
  }
}

// projectLineLabel renders the project of one row: its name, or 未分组.
export function projectLineLabel(projectId, projects = []) {
  const id = projectId === null || projectId === undefined ? '' : String(projectId)
  if (id === '') return UNGROUPED_LABEL
  const found = (Array.isArray(projects) ? projects : []).find((p) => p && p.id === id)
  return found && typeof found.name === 'string' && found.name.trim() ? found.name : UNGROUPED_LABEL
}

export function skippedRows(list, projects = []) {
  return (Array.isArray(list) ? list : []).map((item) => skippedRow(item, projects))
}

// skippedButtonLabel keeps the toolbar entry compact: the count, or the empty
// state when the current week has nothing skipped.
export function skippedButtonLabel(count) {
  const n = Math.max(0, Number(count) || 0)
  return n > 0 ? `已跳过 ${n}` : SKIPPED_EMPTY_TEXT
}

export function skippedButtonTitle(count) {
  const n = Math.max(0, Number(count) || 0)
  return n > 0 ? `查看${SKIPPED_PANEL_TITLE}（${n}）` : `${SKIPPED_EMPTY_TEXT}：当前周没有可恢复的安排`
}
