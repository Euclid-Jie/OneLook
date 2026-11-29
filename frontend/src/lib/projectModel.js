// Project model (方案 A: 侧栏分组 + 项目管理弹窗).
//
// A project is a local label over series. It never touches occurrences, the
// iCloud projection or the external read-only calendars, so ALL filtering in
// this module is display-only:
//   - only occurrences with source === 'local' are ever filtered;
//   - external events always stay visible, whatever the selected project is.
//
// The backend returns real projects plus ONE synthetic 未分组 bucket
// (`id: ''`, `isUngrouped: true`, seriesCount of the series without a project).
// Everything here is defensive: a null reply, a wrong dtype or a duplicated id
// must degrade to a safe list, never to a crash or to a hidden plan.

export const UNGROUPED_ID = ''
export const UNGROUPED_LABEL = '未分组'
export const UNGROUPED_SWATCH = '#8a94a6'
// Sentinel used by the series dialog dropdown ("新建项目…").
export const NEW_PROJECT_ID = '__new__'
export const NEW_PROJECT_LABEL = '新建项目…'
export const PROJECT_NAME_MAX = 60

// Palette for the quick-create form (no colour picker library).
export const PROJECT_COLORS = ['#2f6fed', '#34a853', '#fbbc04', '#ea4335', '#9334e6', '#00897b']

const COLOR_PATTERN = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/

function toInt(value, fallback = 0) {
  const n = Number(value)
  if (!Number.isFinite(n)) return fallback
  return Math.trunc(n)
}

function toCount(value) {
  const n = toInt(value, 0)
  return n < 0 ? 0 : n
}

// normaliseProject maps one backend row to the model shape, or null when the row
// cannot be trusted (not an object, no usable id).
export function normaliseProject(raw) {
  if (!raw || typeof raw !== 'object') return null
  if (typeof raw.id !== 'string') return null
  const id = raw.id
  const ungrouped = raw.isUngrouped === true || id === ''
  if (!ungrouped && id.trim() === '') return null
  const rawName = typeof raw.name === 'string' ? raw.name.trim() : ''
  return {
    id,
    name: rawName || (ungrouped ? UNGROUPED_LABEL : '未命名项目'),
    color: typeof raw.color === 'string' && COLOR_PATTERN.test(raw.color.trim()) ? raw.color.trim() : '',
    sortOrder: toInt(raw.sortOrder, 0),
    isArchived: !ungrouped && raw.isArchived === true,
    seriesCount: toCount(raw.seriesCount),
    ungrouped,
  }
}

// partitionProjects splits a ListProjects reply into real projects (sidebar
// order) and the 未分组 bucket. Duplicate ids keep the FIRST row (identity is the
// id), and a missing ungrouped bucket is synthesised so the UI always has one.
export function partitionProjects(payload) {
  const list = Array.isArray(payload) ? payload : []
  const projects = []
  const seen = new Set()
  let ungrouped = null
  for (const raw of list) {
    const project = normaliseProject(raw)
    if (!project) continue
    if (project.ungrouped) {
      if (!ungrouped) ungrouped = project
      continue
    }
    if (seen.has(project.id)) continue
    seen.add(project.id)
    projects.push(project)
  }
  projects.sort((a, b) => a.sortOrder - b.sortOrder || a.name.localeCompare(b.name))
  if (!ungrouped) {
    ungrouped = {
      id: UNGROUPED_ID,
      name: UNGROUPED_LABEL,
      color: '',
      sortOrder: 0,
      isArchived: false,
      seriesCount: 0,
      ungrouped: true,
    }
  }
  return { projects, ungrouped }
}

// projectLabel resolves the row label of one project id ("" → 未分组).
export function projectLabel(projectId, projects = []) {
  const id = projectId === null || projectId === undefined ? '' : String(projectId)
  if (id === UNGROUPED_ID) return UNGROUPED_LABEL
  const found = (Array.isArray(projects) ? projects : []).find((p) => p && p.id === id)
  return found ? found.name : UNGROUPED_LABEL
}

// projectSwatch is the dot colour of a project row (未分组 has a neutral dot).
export function projectSwatch(project) {
  if (!project || project.ungrouped || !project.color) return UNGROUPED_SWATCH
  return project.color
}

// projectBuckets builds the sidebar groups: every visible project plus 未分组.
//
// Archived projects are hidden from the sidebar — unless they are the ACTIVE
// filter, otherwise the selection would silently disappear (and the week would
// look filtered by something invisible).
export function projectBuckets({ projects = [], ungrouped = null, selectedId = null } = {}) {
  const rows = (Array.isArray(projects) ? projects : [])
    .filter((p) => p && typeof p.id === 'string' && p.id !== UNGROUPED_ID)
    .map((p) => ({
      id: p.id,
      name: p.name,
      color: projectSwatch(p),
      seriesCount: toCount(p.seriesCount),
      isArchived: p.isArchived === true,
      ungrouped: false,
      selected: selectedId === p.id,
    }))
    .filter((p) => !p.isArchived || p.selected)
  rows.push({
    id: UNGROUPED_ID,
    name: UNGROUPED_LABEL,
    color: UNGROUPED_SWATCH,
    seriesCount: toCount(ungrouped && ungrouped.seriesCount),
    isArchived: false,
    ungrouped: true,
    selected: selectedId === UNGROUPED_ID,
  })
  return rows
}

// projectOptions feeds the series dialog dropdown: 未分组 first, the projects the
// user may pick (archived ones only when they are the current value), and the
// "新建项目…" shortcut last.
export function projectOptions(projects = [], currentId = '') {
  const current = currentId === null || currentId === undefined ? '' : String(currentId)
  const options = [{ value: UNGROUPED_ID, label: UNGROUPED_LABEL, archived: false, ungrouped: true }]
  for (const p of Array.isArray(projects) ? projects : []) {
    if (!p || typeof p.id !== 'string' || p.id === UNGROUPED_ID) continue
    if (p.isArchived && p.id !== current) continue
    options.push({ value: p.id, label: p.name, archived: p.isArchived === true, ungrouped: false })
  }
  options.push({ value: NEW_PROJECT_ID, label: NEW_PROJECT_LABEL, create: true, ungrouped: false })
  return options
}

// isKnownProject reports whether a filter id points at something that exists.
// "" (未分组) is always valid.
export function isKnownProject(id, projects = []) {
  if (id === null || id === undefined) return false
  const value = String(id)
  if (value === UNGROUPED_ID) return true
  return (Array.isArray(projects) ? projects : []).some((p) => p && p.id === value)
}

// toggleProjectFilter is the "click to filter, click again to cancel" rule.
export function toggleProjectFilter(current, next) {
  if (next === null || next === undefined) return null
  const id = String(next)
  if (id !== UNGROUPED_ID && id.trim() === '') return null
  return current === id ? null : id
}

// filterOccurrences applies the selected project to LOCAL occurrences only.
// External read-only events are never filtered: they have no project at all.
export function filterOccurrences(occurrences, selectedId) {
  const list = Array.isArray(occurrences) ? occurrences : []
  if (selectedId === null || selectedId === undefined) return list
  const wanted = String(selectedId)
  return list.filter((occ) => {
    if (!occ || typeof occ !== 'object') return false
    if (occ.source !== 'local') return true
    const id = occ.projectId === null || occ.projectId === undefined ? '' : String(occ.projectId)
    return id === wanted
  })
}

// filterSkipped applies the SAME selection to the "已跳过" list.
export function filterSkipped(items, selectedId) {
  const list = Array.isArray(items) ? items : []
  if (selectedId === null || selectedId === undefined) return list
  const wanted = String(selectedId)
  return list.filter((item) => {
    if (!item || typeof item !== 'object') return false
    const id = item.projectId === null || item.projectId === undefined ? '' : String(item.projectId)
    return id === wanted
  })
}

// projectDraftFrom turns one project row into the editable form values.
export function projectDraftFrom(project) {
  return {
    name: project && typeof project.name === 'string' ? project.name : '',
    color: project && typeof project.color === 'string' ? project.color : '',
    sortOrder: project && Number.isFinite(Number(project.sortOrder)) ? toInt(project.sortOrder) : 0,
    isArchived: Boolean(project && project.isArchived),
  }
}

// emptyProjectDraft is the "新建项目" form (next free sort order on the right).
export function emptyProjectDraft(projects = []) {
  const list = Array.isArray(projects) ? projects : []
  const max = list.reduce((acc, p) => Math.max(acc, toInt(p && p.sortOrder, 0)), 0)
  return { name: '', color: PROJECT_COLORS[0], sortOrder: max + 10, isArchived: false }
}

// validateProjectDraft mirrors the Go validation and returns the request body.
export function validateProjectDraft(draft) {
  if (!draft || typeof draft !== 'object') return { ok: false, error: '项目数据无效' }
  if (typeof draft.name !== 'string') return { ok: false, error: '项目名必须是文本' }
  const name = draft.name.trim()
  if (!name) return { ok: false, error: '项目名不能为空' }
  if ([...name].length > PROJECT_NAME_MAX) return { ok: false, error: `项目名过长（最多 ${PROJECT_NAME_MAX} 字）` }
  const rawColor = draft.color === null || draft.color === undefined ? '' : draft.color
  if (typeof rawColor !== 'string') return { ok: false, error: '颜色必须是 #RRGGBB' }
  const color = rawColor.trim()
  if (color !== '' && !COLOR_PATTERN.test(color)) return { ok: false, error: '颜色必须是 #RRGGBB' }
  const rawOrder = draft.sortOrder === '' || draft.sortOrder === null || draft.sortOrder === undefined
    ? 0
    : Number(draft.sortOrder)
  if (!Number.isFinite(rawOrder)) return { ok: false, error: '排序必须是数字' }
  return {
    ok: true,
    error: '',
    request: {
      name,
      color,
      sortOrder: Math.trunc(rawOrder),
      isArchived: draft.isArchived === true,
    },
  }
}

// projectRequestFrom is the "send what is on screen" helper for archive/restore
// toggles: it validates first, so a half-edited row cannot be saved.
export function projectRequestFrom(project, patch = {}) {
  const check = validateProjectDraft({ ...projectDraftFrom(project), ...patch })
  return check
}
