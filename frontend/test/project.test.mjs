// AC-P4 / AC-P5: 「项目」 grouping (方案 A) in the frontend.
//
// The sidebar groups the local plans by project and clicking one filters ONLY the
// local occurrences — external read-only events must always stay visible. The
// same model is exercised with a MIXED week (project + 未分组 + external), not an
// empty list, and the store half proves the bindings and the refresh behaviour.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { createPinia, setActivePinia } from 'pinia'

import {
  NEW_PROJECT_ID,
  UNGROUPED_LABEL,
  emptyProjectDraft,
  filterOccurrences,
  filterSkipped,
  isKnownProject,
  normaliseProject,
  partitionProjects,
  projectBuckets,
  projectDraftFrom,
  projectLabel,
  projectOptions,
  toggleProjectFilter,
  validateProjectDraft,
} from '../src/lib/projectModel.js'
import { skippedRows } from '../src/lib/skippedModel.js'
import { weekRangeMs } from '../src/lib/weekView.js'
import { usePlannerStore } from '../src/stores/planner.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')

// ---------------------------------------------------------------- fixtures

const NAV = { id: 'p-nav', name: '净值', color: '#2f6fed', sortOrder: 10, isArchived: false, seriesCount: 3 }
const MATERIALS = { id: 'p-mat', name: '材料', color: '#34a853', sortOrder: 20, isArchived: false, seriesCount: 1 }
const OLD = { id: 'p-old', name: '旧项目', color: '#fbbc04', sortOrder: 5, isArchived: true, seriesCount: 2 }
const UNGROUPED = {
  id: '',
  name: UNGROUPED_LABEL,
  color: '',
  sortOrder: 0,
  isArchived: false,
  seriesCount: 4,
  isUngrouped: true,
}

const LIST = [OLD, NAV, MATERIALS, UNGROUPED]

const localProject = (id, projectId, extra = {}) => ({
  id,
  seriesId: `s-${projectId || 'ungrouped'}`,
  title: id,
  projectId,
  startMs: new Date(2026, 11, 1, 9, 0, 0).getTime(),
  endMs: new Date(2026, 11, 1, 9, 30, 0).getTime(),
  allDay: false,
  status: 'active',
  source: 'local',
  readOnly: false,
  ...extra,
})

const external = {
  id: 'ext-1',
  seriesId: '',
  title: '外部会议',
  startMs: new Date(2026, 11, 1, 15, 0, 0).getTime(),
  endMs: new Date(2026, 11, 1, 15, 30, 0).getTime(),
  allDay: false,
  status: 'external',
  source: 'wecom',
  calendarId: 'cal-1',
  readOnly: true,
}

// A mixed week: two projects, an ungrouped plan and a read-only external event.
const MIXED_WEEK = [
  localProject('o-nav', 'p-nav'),
  localProject('o-nav-2', 'p-nav'),
  localProject('o-mat', 'p-mat'),
  localProject('o-loose', ''),
  external,
]

// ------------------------------------------------------------------ AC-P5 model

test('partitionProjects is defensive: null, wrong dtypes, duplicates, missing bucket', () => {
  // Not an array at all → empty projects + a synthesised 未分组 bucket.
  for (const reply of [null, undefined, 'nope', 42, {}]) {
    const { projects, ungrouped } = partitionProjects(reply)
    assert.deepEqual(projects, [])
    assert.equal(ungrouped.id, '')
    assert.equal(ungrouped.name, UNGROUPED_LABEL)
    assert.equal(ungrouped.seriesCount, 0)
  }

  const messy = partitionProjects([
    NAV,
    MATERIALS,
    OLD,
    UNGROUPED,
    NAV, // duplicate id: the first row wins
    null, // junk entry
    'junk',
    { id: '   ', name: '空白 id' }, // blank id is rejected
    { id: 'p-broken', name: 42, color: 'red', sortOrder: 'abc', seriesCount: NaN, isArchived: 'yes' },
  ])
  // sortOrder 0 (the broken row) first, then 5, 10, 20.
  assert.deepEqual(messy.projects.map((p) => p.id), ['p-broken', 'p-old', 'p-nav', 'p-mat'])
  assert.equal(messy.projects.filter((p) => p.id === 'p-nav').length, 1)
  assert.equal(messy.ungrouped.seriesCount, 4)

  // A wrong dtype never reaches the DOM as NaN/undefined.
  const broken = messy.projects.find((p) => p.id === 'p-broken')
  assert.equal(broken.name, '未命名项目')
  assert.equal(broken.color, '') // 'red' is not #RRGGBB → dropped, not rendered raw
  assert.equal(broken.sortOrder, 0)
  assert.equal(broken.seriesCount, 0)
  assert.equal(broken.isArchived, false) // only a real boolean true archives

  // normaliseProject alone.
  assert.equal(normaliseProject(null), null)
  assert.equal(normaliseProject({}), null)
  assert.deepEqual(normaliseProject({ id: 'x', name: '  y  ' }), {
    id: 'x',
    name: 'y',
    color: '',
    sortOrder: 0,
    isArchived: false,
    seriesCount: 0,
    ungrouped: false,
  })
})

test('projectBuckets shows counts, hides archived and always lists 未分组', () => {
  const { projects, ungrouped } = partitionProjects(LIST)
  const buckets = projectBuckets({ projects, ungrouped, selectedId: null })
  assert.deepEqual(buckets.map((b) => b.id), ['p-nav', 'p-mat', ''])
  assert.deepEqual(buckets.map((b) => b.seriesCount), [3, 1, 4])
  assert.equal(buckets[2].ungrouped, true)
  assert.equal(buckets[2].name, UNGROUPED_LABEL)
  assert.equal(buckets.some((b) => b.isArchived), false, 'an archived project is hidden by default')
  assert.equal(buckets.every((b) => b.selected === false), true)

  // The ACTIVE filter is always visible, even when it is archived.
  const archivedSelected = projectBuckets({ projects, ungrouped, selectedId: 'p-old' })
  assert.deepEqual(archivedSelected.map((b) => b.id), ['p-old', 'p-nav', 'p-mat', ''])
  assert.equal(archivedSelected[0].selected, true)
  assert.equal(archivedSelected[0].isArchived, true)

  // Selecting 未分组 marks only that row.
  const ungroupedSelected = projectBuckets({ projects, ungrouped, selectedId: '' })
  assert.deepEqual(ungroupedSelected.map((b) => b.selected), [false, false, true])
})

test('toggleProjectFilter: click selects, click again cancels, junk is ignored', () => {
  assert.equal(toggleProjectFilter(null, 'p-nav'), 'p-nav')
  assert.equal(toggleProjectFilter('p-nav', 'p-nav'), null)
  assert.equal(toggleProjectFilter('p-nav', 'p-mat'), 'p-mat')
  assert.equal(toggleProjectFilter('p-nav', ''), '', '未分组 is a real filter')
  assert.equal(toggleProjectFilter('', ''), null)
  assert.equal(toggleProjectFilter('p-nav', null), null)
  assert.equal(toggleProjectFilter('p-nav', undefined), null)
  // A whitespace-only id is not a project: it cancels instead of filtering.
  assert.equal(toggleProjectFilter('p-nav', '   '), null)

  // The store is the guard that drops an unknown id entirely.
  const { projects } = partitionProjects(LIST)
  assert.equal(isKnownProject('p-nav', projects), true)
  assert.equal(isKnownProject('', projects), true)
  assert.equal(isKnownProject('gone', projects), false)
  assert.equal(isKnownProject(null, projects), false)
  assert.equal(isKnownProject('   ', projects), false)
})

test('filterOccurrences keeps every external event, whatever is selected', () => {
  // No filter: everything.
  assert.equal(filterOccurrences(MIXED_WEEK, null).length, 5)

  const nav = filterOccurrences(MIXED_WEEK, 'p-nav').map((o) => o.id)
  assert.deepEqual(nav, ['o-nav', 'o-nav-2', 'ext-1'], 'external events survive the filter')

  const materials = filterOccurrences(MIXED_WEEK, 'p-mat').map((o) => o.id)
  assert.deepEqual(materials, ['o-mat', 'ext-1'])

  const ungrouped = filterOccurrences(MIXED_WEEK, '').map((o) => o.id)
  assert.deepEqual(ungrouped, ['o-loose', 'ext-1'])

  // A project without occurrences still shows the external event.
  assert.deepEqual(filterOccurrences(MIXED_WEEK, 'p-old').map((o) => o.id), ['ext-1'])

  // Junk input never throws.
  assert.deepEqual(filterOccurrences(null, 'p-nav'), [])
  assert.deepEqual(filterOccurrences([null, 1, 'x', external], 'p-nav').map((o) => o.id), ['ext-1'])
  // A local row without projectId counts as 未分组.
  assert.deepEqual(
    filterOccurrences([{ id: 'no-project', source: 'local' }], '').map((o) => o.id),
    ['no-project'],
  )
})

test('filterSkipped follows the same selection and renders the project name', () => {
  const skipped = [
    { ...localProject('o-skip-nav', 'p-nav'), status: 'skipped', skipReason: 'user' },
    { ...localProject('o-skip-loose', ''), status: 'skipped', skipReason: 'user' },
    { ...localProject('o-skip-mat', 'p-mat'), status: 'skipped', skipReason: 'phone_deleted' },
  ]
  const { projects } = partitionProjects(LIST)

  assert.deepEqual(filterSkipped(skipped, null).length, 3)
  assert.deepEqual(filterSkipped(skipped, 'p-nav').map((o) => o.id), ['o-skip-nav'])
  assert.deepEqual(filterSkipped(skipped, '').map((o) => o.id), ['o-skip-loose'])
  assert.deepEqual(filterSkipped(undefined, 'p-nav'), [])

  // The panel label of each row: project name or 未分组.
  const rows = skippedRows(filterSkipped(skipped, 'p-nav'), projects)
  assert.equal(rows.length, 1)
  assert.equal(rows[0].projectLabel, '净值')
  assert.equal(skippedRows([skipped[1]], projects)[0].projectLabel, UNGROUPED_LABEL)
  // A project that no longer exists degrades to 未分组 instead of an empty label.
  assert.equal(skippedRows([{ ...skipped[0], projectId: 'gone' }], projects)[0].projectLabel, UNGROUPED_LABEL)
})

test('projectOptions hides archived rows unless they are the current value', () => {
  const { projects } = partitionProjects(LIST)
  const options = projectOptions(projects, '')
  // Sidebar order is sort_order: 净值(10) then 材料(20).
  assert.deepEqual(options.map((o) => o.value), ['', 'p-nav', 'p-mat', NEW_PROJECT_ID])
  assert.equal(options[0].label, UNGROUPED_LABEL)
  assert.equal(options[options.length - 1].label, '新建项目…')

  // Editing a plan of an archived project keeps that project selectable.
  const editing = projectOptions(projects, 'p-old')
  assert.deepEqual(editing.map((o) => o.value), ['', 'p-old', 'p-nav', 'p-mat', NEW_PROJECT_ID])
  assert.equal(editing[1].archived, true)

  // Junk degrades to 未分组 + the create shortcut.
  assert.deepEqual(projectOptions(null, null).map((o) => o.value), ['', NEW_PROJECT_ID])
})

test('validateProjectDraft rejects empty/junk and accepts duplicate names', () => {
  assert.equal(validateProjectDraft(null).ok, false)
  assert.equal(validateProjectDraft({ name: '' }).error, '项目名不能为空')
  assert.equal(validateProjectDraft({ name: '   ' }).error, '项目名不能为空')
  assert.equal(validateProjectDraft({ name: 123 }).error, '项目名必须是文本')
  assert.equal(validateProjectDraft({ name: '长'.repeat(61) }).ok, false)
  assert.equal(validateProjectDraft({ name: 'x', color: 'blue' }).error, '颜色必须是 #RRGGBB')
  assert.equal(validateProjectDraft({ name: 'x', color: '#12345' }).ok, false)
  assert.equal(validateProjectDraft({ name: 'x', sortOrder: 'abc' }).error, '排序必须是数字')
  assert.equal(validateProjectDraft({ name: 'x', sortOrder: NaN }).ok, false)

  const ok = validateProjectDraft({ name: '  净值  ', color: '#2F6FED', sortOrder: '7', isArchived: 'yes' })
  assert.equal(ok.ok, true)
  assert.deepEqual(ok.request, { name: '净值', color: '#2F6FED', sortOrder: 7, isArchived: false })

  // Duplicate names are ALLOWED this round (id is the identity) — pinned here so
  // a future "unique name" change has to update this test on purpose.
  const first = validateProjectDraft({ name: '净值' })
  const second = validateProjectDraft({ name: '净值' })
  assert.equal(first.ok && second.ok, true, '重复项目名必须允许（用 ID 区分）')

  // An empty colour is allowed and means "no dot colour".
  assert.equal(validateProjectDraft({ name: 'x', color: '' }).request.color, '')
})

test('the create/edit drafts round-trip through the dialog', () => {
  const { projects } = partitionProjects(LIST)
  const created = emptyProjectDraft(projects)
  assert.equal(created.name, '')
  assert.equal(created.sortOrder, 30, 'next free order = max + 10')
  assert.match(created.color, /^#[0-9a-fA-F]{6}$/)

  const draft = projectDraftFrom(NAV)
  assert.deepEqual(draft, { name: '净值', color: '#2f6fed', sortOrder: 10, isArchived: false })
  assert.deepEqual(projectDraftFrom({}), { name: '', color: '', sortOrder: 0, isArchived: false })
  assert.equal(projectLabel('p-nav', projects), '净值')
  assert.equal(projectLabel('', projects), UNGROUPED_LABEL)
  assert.equal(projectLabel('gone', projects), UNGROUPED_LABEL)
})

// ----------------------------------------------------------- AC-P4 store half

function installBackend(initial = LIST) {
  const calls = []
  const state = {
    projects: initial ? [...initial] : initial,
    week: [...MIXED_WEEK],
    skipped: [
      { ...localProject('o-skip-nav', 'p-nav'), status: 'skipped', skipReason: 'user' },
      { ...localProject('o-skip-loose', ''), status: 'skipped', skipReason: 'user' },
    ],
  }
  const app = {
    GetOccurrences: () => {
      calls.push({ method: 'GetOccurrences' })
      return state.week
    },
    GetSkippedOccurrences: () => {
      calls.push({ method: 'GetSkippedOccurrences' })
      return state.skipped
    },
    ListProjects: () => {
      calls.push({ method: 'ListProjects' })
      return state.projects
    },
    CreateProject: (request) => {
      calls.push({ method: 'CreateProject', request })
      const created = { id: 'p-new', seriesCount: 0, isArchived: false, ...request }
      if (Array.isArray(state.projects)) state.projects = [...state.projects, created]
      return created
    },
    UpdateProject: (id, request) => {
      calls.push({ method: 'UpdateProject', id, request })
      state.projects = state.projects.map((p) => (p.id === id ? { ...p, ...request } : p))
      return { id, seriesCount: 0, ...request }
    },
    DeleteProject: (id) => {
      calls.push({ method: 'DeleteProject', id })
      state.projects = state.projects.filter((p) => p.id !== id)
      // The backend only unbinds: the series/occurrences come back ungrouped.
      state.week = state.week.map((o) => (o.projectId === id ? { ...o, projectId: '' } : o))
      state.skipped = state.skipped.map((o) => (o.projectId === id ? { ...o, projectId: '' } : o))
      return null
    },
    GetSyncStatus: () => ({ state: 'idle', lastSyncAt: 0, lastError: '', pendingChanges: 0 }),
    GetCalendars: () => [],
    GetSettings: () => ({}),
  }
  globalThis.go = { main: { App: app } }
  return { calls, state }
}

function freshStore() {
  setActivePinia(createPinia())
  return usePlannerStore()
}

test('the store loads the buckets and filters the week without touching external events', async () => {
  const { calls } = installBackend()
  try {
    const store = freshStore()
    const { startMs, endMs } = weekRangeMs(new Date(2026, 11, 1).getTime())
    await store.loadRange(startMs, endMs)
    await store.loadProjects()

    assert.equal(calls.filter((c) => c.method === 'ListProjects').length, 1)
    assert.equal(store.projects.length, 3, 'archived projects stay known (management dialog)')
    assert.equal(store.ungrouped.seriesCount, 4)

    // No filter: the whole mixed week.
    assert.equal(store.visibleOccurrences.length, 5)
    assert.deepEqual(store.projectBuckets.map((b) => b.id), ['p-nav', 'p-mat', ''])

    store.setProjectFilter('p-nav')
    assert.deepEqual(store.visibleOccurrences.map((o) => o.id), ['o-nav', 'o-nav-2', 'ext-1'])
    assert.ok(
      store.visibleOccurrences.some((o) => o.source !== 'local'),
      '外部只读事件不受项目筛选影响',
    )
    assert.deepEqual(store.visibleSkipped.map((o) => o.id), ['o-skip-nav'])
    assert.equal(store.visibleSkippedCount, 1)
    assert.equal(store.skippedCount, 2, 'the raw list is untouched by the filter')

    // Clicking the same project again cancels.
    store.setProjectFilter('p-nav')
    assert.equal(store.projectFilter, null)
    assert.equal(store.visibleOccurrences.length, 5)

    // 未分组 is a real bucket.
    store.setProjectFilter('')
    assert.deepEqual(store.visibleOccurrences.map((o) => o.id), ['o-loose', 'ext-1'])
    assert.deepEqual(store.visibleSkipped.map((o) => o.id), ['o-skip-loose'])
    store.clearProjectFilter()
    assert.equal(store.projectFilter, null)

    // An unknown id never filters.
    store.setProjectFilter('gone')
    assert.equal(store.projectFilter, null)
  } finally {
    delete globalThis.go
  }
})

test('creating, archiving/restoring and deleting a project hits the right bindings', async () => {
  const { calls, state } = installBackend()
  try {
    const store = freshStore()
    await store.loadProjects()

    const check = validateProjectDraft({ name: '周报', color: '#00897b', sortOrder: 40 })
    assert.equal(check.ok, true)
    const created = await store.createProject(check.request)
    assert.equal(created.id, 'p-new')
    const createCall = calls.find((c) => c.method === 'CreateProject')
    assert.deepEqual(createCall.request, check.request)
    assert.ok(store.projects.some((p) => p.id === 'p-new'), 'the sidebar refreshes after a create')

    // Archive: hidden from the sidebar, still listed for the management dialog.
    await store.updateProject('p-nav', { name: '净值', color: '#2f6fed', sortOrder: 10, isArchived: true })
    const archivedCall = calls.find((c) => c.method === 'UpdateProject')
    assert.equal(archivedCall.id, 'p-nav')
    assert.equal(archivedCall.request.isArchived, true)
    assert.deepEqual(store.projectBuckets.map((b) => b.id), ['p-mat', 'p-new', ''])
    assert.ok(store.projects.find((p) => p.id === 'p-nav').isArchived)

    // The active filter keeps an archived project visible, so the selection is
    // never invisible.
    store.setProjectFilter('p-nav')
    assert.deepEqual(store.projectBuckets.map((b) => b.id), ['p-nav', 'p-mat', 'p-new', ''])

    // Restore.
    await store.updateProject('p-nav', { name: '净值', color: '#2f6fed', sortOrder: 10, isArchived: false })
    assert.equal(store.projects.find((p) => p.id === 'p-nav').isArchived, false)

    // Delete only unbinds: the series come back as 未分组 and the filter resets
    // when the filtered project disappears.
    store.setProjectFilter('p-mat')
    const beforeDelete = calls.length
    await store.deleteProject('p-mat')
    const afterDelete = calls.slice(beforeDelete).map((c) => c.method)
    assert.ok(afterDelete.includes('DeleteProject'))
    assert.ok(afterDelete.includes('GetOccurrences'), '删除项目后必须刷新周视图')
    assert.ok(afterDelete.includes('ListProjects'), '删除项目后必须刷新侧栏计数')
    assert.equal(store.projects.some((p) => p.id === 'p-mat'), false)
    assert.equal(store.projectFilter, null, 'a dangling filter is dropped')
    assert.deepEqual(
      store.visibleOccurrences.filter((o) => o.source === 'local').map((o) => o.id).sort(),
      ['o-loose', 'o-mat', 'o-nav', 'o-nav-2'],
      '删除项目不删除日程：系列变回未分组',
    )
    assert.equal(state.week.length, 5)
  } finally {
    delete globalThis.go
  }
})

test('changing a series attribution refreshes the week and moves the bucket', async () => {
  const { calls, state } = installBackend()
  // The backend rewrites the series; GetOccurrences then reports the new project.
  globalThis.go.main.App.UpdateSeries = (id, request) => {
    calls.push({ method: 'UpdateSeries', id, request })
    state.week = state.week.map((o) => (o.seriesId === id ? { ...o, projectId: request.projectId } : o))
    return { series: { id, ...request }, warnings: [] }
  }
  try {
    const store = freshStore()
    const { startMs, endMs } = weekRangeMs(new Date(2026, 11, 1).getTime())
    await store.loadRange(startMs, endMs)
    await store.loadProjects()

    // o-nav belongs to s-p-nav; move it from 净值 to 材料.
    store.setProjectFilter('p-mat')
    assert.deepEqual(store.visibleOccurrences.map((o) => o.id), ['o-mat', 'ext-1'])

    const request = { title: 'o-nav', projectId: 'p-mat' }
    await store.updateSeries('s-p-nav', request)

    const call = calls.find((c) => c.method === 'UpdateSeries')
    assert.deepEqual(call.request, request, 'the dialog sends the picked project explicitly')
    assert.ok(
      calls.slice(calls.indexOf(call)).some((c) => c.method === 'GetOccurrences'),
      '归属变更后必须刷新周视图',
    )
    // Both occurrences of that series follow it into the bucket.
    assert.deepEqual(
      store.visibleOccurrences.map((o) => o.id),
      ['o-nav', 'o-nav-2', 'o-mat', 'ext-1'],
      'the moved plan appears in the filtered bucket',
    )
  } finally {
    delete globalThis.go
  }
})

test('a missing or malformed ListProjects reply degrades to "only 未分组"', async () => {
  // Old backend: no binding at all.
  installBackend()
  try {
    delete globalThis.go.main.App.ListProjects
    const store = freshStore()
    await store.loadProjects()
    assert.deepEqual(store.projects, [])
    assert.equal(store.ungrouped.seriesCount, 0)
    assert.deepEqual(store.projectBuckets.map((b) => b.id), [''])
    assert.equal(store.projectBuckets[0].name, UNGROUPED_LABEL)
  } finally {
    delete globalThis.go
  }

  // Malformed reply: not an array.
  installBackend('not-a-list')
  try {
    const store = freshStore()
    await store.loadProjects()
    assert.deepEqual(store.projects, [])
    assert.deepEqual(store.projectBuckets.map((b) => b.id), [''])
  } finally {
    delete globalThis.go
  }
})

// --------------------------------------------------------------- AC-P4 wiring

test('the sidebar renders one row per project and passes the filtered week on', () => {
  const app = src('src', 'App.vue')
  // Project rows come from the store getter (buckets), not from a raw list.
  assert.match(app, /v-for="bucket in store\.projectBuckets"/)
  assert.match(app, /:data-project-id="bucket\.id"/)
  assert.match(app, /:style="\{ background: bucket\.color \}"/)
  assert.match(app, /class="count"/)
  assert.match(app, /@click="store\.setProjectFilter\(bucket\.id\)"/)
  // Click again cancels (store rule) + an explicit clear button.
  assert.match(app, /data-testid="project-filter-clear"/)
  assert.match(app, /store\.clearProjectFilter\(\)/)
  // The week grid gets the filtered view; external events are kept by the model.
  // (SeriesDialog still receives the RAW week for its rule-change preflight.)
  assert.match(app, /<WeekCalendar[\s\S]{0,160}:occurrences="store\.visibleOccurrences"/)
  assert.equal((app.match(/:occurrences="store\.occurrences"/g) || []).length, 1)
  // The skipped list follows the same selection.
  assert.match(app, /:items="store\.visibleSkipped"/)
  assert.match(app, /:projects="store\.projects"/)
  // The management dialog is reachable from the sidebar.
  assert.match(app, /data-testid="open-projects"/)
  assert.match(app, /<ProjectDialog v-if="projectsOpen"/)
  // A click on empty space prefills the active project.
  assert.match(app, /if \(store\.projectFilter !== null\) prefill\.projectId = store\.projectFilter/)

  const store = src('src', 'stores', 'planner.js')
  for (const binding of ['ListProjects', 'CreateProject', 'UpdateProject', 'DeleteProject']) {
    assert.match(store, new RegExp(`'${binding}'`), `the store never calls ${binding}`)
  }
  assert.match(store, /projectBuckets\(state\)[\s\S]{0,200}buildProjectBuckets/)
  assert.match(store, /visibleOccurrences\(state\)[\s\S]{0,160}filterByProject/)
})

test('the management dialog creates, archives, restores and confirms the delete', () => {
  const dialog = src('src', 'components', 'ProjectDialog.vue')
  assert.match(dialog, /validateProjectDraft/)
  assert.match(dialog, /store\.createProject/)
  assert.match(dialog, /store\.updateProject/)
  assert.match(dialog, /store\.deleteProject/)
  assert.match(dialog, /data-testid="project-archive"/)
  assert.match(dialog, /data-testid="project-restore"/)
  assert.match(dialog, /data-testid="project-confirm"/)
  // The delete warning must say the plans survive.
  assert.match(dialog, /日程不会被删除，只会变回未分组/)
  // Archived projects stay visible here (management), unlike the sidebar.
  assert.doesNotMatch(dialog, /filter\(\(p\) => !p\.isArchived\)/)
  assert.match(dialog, /data-testid="project-archived-badge"/)
})

test('the series dialog offers 未分组 + projects + a create shortcut', () => {
  const dialog = src('src', 'components', 'SeriesDialog.vue')
  assert.match(dialog, /data-testid="series-project"/)
  assert.match(dialog, /projectOptions\(store\.projects, draft\.projectId\)/)
  assert.match(dialog, /data-testid="series-project-new"/)
  assert.match(dialog, /NEW_PROJECT_ID/)
  assert.match(dialog, /store\.createProject/)
  // The dropdown keeps the current (possibly archived) project selectable.
  assert.match(dialog, /option\.archived \? '（已归档）' : ''/)

  const model = src('src', 'lib', 'seriesModel.js')
  assert.match(model, /projectId: typeof draft\.projectId === 'string' \? draft\.projectId : ''/)
  assert.match(model, /projectId: typeof series\.projectId === 'string' \? series\.projectId : ''/)
  assert.match(model, /projectId: typeof prefill\.projectId === 'string' \? prefill\.projectId : ''/)
})

test('the project UI stays compact: scrollable dialog body, no framework', () => {
  const css = src('src', 'styles.css')
  assert.match(css, /\.dialog-projects \{\s*width: min\(600px, 100%\);/, 'the project dialog must stay compact')
  // The body scrolls, so the footer buttons can never be pushed off screen.
  const body = /\.dialog-body \{([^}]*)\}/.exec(css)
  assert.ok(body, 'missing .dialog-body')
  assert.match(body[1], /overflow-y: auto/)
  assert.match(body[1], /min-height: 0/)
  assert.match(css, /\.project-item\.is-selected/)
  assert.match(css, /\.app-sidebar\.is-collapsed \.project-item/)
  assert.match(css, /\.project-quick/)

  const pkg = JSON.parse(src('package.json'))
  const deps = Object.keys(pkg.dependencies || {})
  for (const heavy of ['element-plus', 'naive-ui', 'ant-design-vue', 'vuetify', 'quasar']) {
    assert.equal(deps.includes(heavy), false, `${heavy} is a heavy UI framework`)
  }
})
