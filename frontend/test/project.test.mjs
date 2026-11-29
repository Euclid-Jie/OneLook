// AC-P4 / AC-P5: 「项目」 as an ARCHIVE, not a filter.
//
// A project files series away (a cabinet), it never narrows the week. These
// tests pin that on purpose:
//   - the model has no filter function and no selection state at all;
//   - archived projects fold into their own shelf group and keep their count;
//   - the week grid always receives the full occurrence list;
//   - one click on a shelf row archives / restores through UpdateProject.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import { createPinia, setActivePinia } from 'pinia'

import * as projectModel from '../src/lib/projectModel.js'
import {
  NEW_PROJECT_ID,
  UNGROUPED_LABEL,
  archivePatch,
  emptyProjectDraft,
  normaliseProject,
  partitionProjects,
  projectDraftFrom,
  projectLabel,
  projectOptions,
  projectShelves,
  seriesByProject,
  validateProjectDraft,
} from '../src/lib/projectModel.js'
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

const SERIES = [
  { id: 's-nav', title: '更新净值', projectId: 'p-nav', rrule: 'FREQ=WEEKLY;BYDAY=TU', isActive: true },
  { id: 's-nav-once', title: '年度总结', projectId: 'p-nav', rrule: '', isActive: true },
  { id: 's-loose', title: '周报', projectId: '', rrule: 'FREQ=WEEKLY;BYDAY=WE', isActive: true },
]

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

// ------------------------------------------------------------------ model

test('the model exposes no project filter at all', () => {
  // The archive decision is pinned here: if a future change re-introduces a
  // filter, this test must be edited on purpose.
  for (const name of ['filterOccurrences', 'filterSkipped', 'toggleProjectFilter', 'projectBuckets']) {
    assert.equal(name in projectModel, false, `${name} must not exist: 项目是归档，不是筛选`)
  }
})

test('partitionProjects is defensive: null, wrong dtypes, duplicates, missing bucket', () => {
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

  const broken = messy.projects.find((p) => p.id === 'p-broken')
  assert.equal(broken.name, '未命名项目')
  assert.equal(broken.color, '') // 'red' is not #RRGGBB → dropped, not rendered raw
  assert.equal(broken.sortOrder, 0)
  assert.equal(broken.seriesCount, 0)
  assert.equal(broken.isArchived, false) // only a real boolean true archives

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

test('projectShelves keeps an open shelf and an archive, 未分组 lives in the open one', () => {
  const { projects, ungrouped } = partitionProjects(LIST)
  const shelves = projectShelves({ projects, ungrouped })

  assert.deepEqual(shelves.open.map((b) => b.id), ['p-nav', 'p-mat', ''])
  assert.deepEqual(shelves.open.map((b) => b.seriesCount), [3, 1, 4])
  assert.equal(shelves.open.some((b) => b.isArchived), false)
  assert.equal(shelves.open[2].ungrouped, true)
  assert.equal(shelves.open[2].name, UNGROUPED_LABEL)

  // The archived project is folded away, not hidden: it keeps its count.
  assert.deepEqual(shelves.archived.map((b) => b.id), ['p-old'])
  assert.equal(shelves.archived[0].isArchived, true)
  assert.equal(shelves.archived[0].seriesCount, 2)

  // No selection field anywhere: rows are navigation, not a filter state.
  assert.equal(shelves.open.some((b) => 'selected' in b), false)
  assert.equal(shelves.archived.some((b) => 'selected' in b), false)

  // An empty project list still has 未分组.
  const empty = projectShelves({})
  assert.deepEqual(empty.open.map((b) => b.id), [''])
  assert.deepEqual(empty.archived, [])
})

test('seriesByProject is the task list behind an expanded project row', () => {
  const grouped = seriesByProject([
    { id: 's-beta', title: 'beta', projectId: 'p1', isActive: true },
    { id: 's-alpha', title: 'alpha', projectId: 'p1', rrule: 'FREQ=DAILY', isActive: true },
    { id: 's-loose', title: 'loose', projectId: '', rrule: 'FREQ=WEEKLY' },
    { id: 's-null', title: 'no project', projectId: null },
    { id: 's-off', title: 'stopped', projectId: 'p1', rrule: '', isActive: false },
    null,
    'junk',
    { id: '', title: 'no id' },
    { id: 's-broken', title: 42, projectId: 'p1' },
  ])
  assert.deepEqual(grouped.p1.filter((t) => t.title !== '（无标题）').map((t) => t.title), ['alpha', 'beta', 'stopped'])
  assert.ok(grouped.p1.some((t) => t.title === '（无标题）'), 'a numeric title degrades to a label')
  assert.equal(grouped.p1.find((t) => t.id === 's-alpha').recurring, true)
  assert.equal(grouped.p1.find((t) => t.id === 's-beta').recurring, false)
  assert.equal(grouped.p1.find((t) => t.id === 's-off').isActive, false)
  assert.deepEqual(grouped[''].map((t) => t.id), ['s-loose', 's-null'])
  assert.deepEqual(seriesByProject(null), {})
  assert.deepEqual(seriesByProject('nope'), {})
})

test('archivePatch sends every field, so a half-normalised row cannot blank a project', () => {
  const { projects } = partitionProjects(LIST)
  const nav = projects.find((p) => p.id === 'p-nav')
  assert.deepEqual(archivePatch(nav, true), {
    name: '净值',
    color: '#2f6fed',
    sortOrder: 10,
    isArchived: true,
  })
  assert.equal(archivePatch(nav, false).isArchived, false)
  // A colourless project keeps an empty colour, not #000000.
  const plain = normaliseProject({ id: 'p-x', name: '无颜色', sortOrder: 30 })
  assert.equal(archivePatch(plain, true).color, '')

})

test('projectOptions hides archived rows unless they are the current value', () => {
  const { projects } = partitionProjects(LIST)
  const options = projectOptions(projects, '')
  // Shelf order is sort_order: 净值(10) then 材料(20).
  assert.deepEqual(options.map((o) => o.value), ['', 'p-nav', 'p-mat', NEW_PROJECT_ID])
  assert.equal(options[0].label, UNGROUPED_LABEL)
  assert.equal(options[options.length - 1].label, '新建项目…')

  // Editing a plan of an archived project keeps that project selectable.
  const editing = projectOptions(projects, 'p-old')
  assert.deepEqual(editing.map((o) => o.value), ['', 'p-old', 'p-nav', 'p-mat', NEW_PROJECT_ID])
  assert.equal(editing[1].archived, true)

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

  // Duplicate names are ALLOWED (id is the identity) — pinned here so a future
  // "unique name" change has to update this test on purpose.
  assert.equal(validateProjectDraft({ name: '净值' }).ok, true)
  assert.equal(validateProjectDraft({ name: '净值' }).ok, true)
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

// ----------------------------------------------------------- store half

function installBackend(initial = LIST) {
  const calls = []
  const state = {
    projects: initial ? [...initial] : initial,
    series: [...SERIES],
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
    ListSeries: () => {
      calls.push({ method: 'ListSeries' })
      return state.series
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

test('the week grid always gets the full week, whatever the shelf looks like', async () => {
  const { calls } = installBackend()
  try {
    const store = freshStore()
    const { startMs, endMs } = weekRangeMs(new Date(2026, 11, 1).getTime())
    await store.loadRange(startMs, endMs)
    await store.loadProjects()

    assert.equal(calls.filter((c) => c.method === 'ListProjects').length, 1)
    assert.equal(store.projects.length, 3, 'archived projects stay known (management dialog)')
    assert.equal(store.ungrouped.seriesCount, 4)

    // There is no filter state on the store either.
    assert.equal('projectFilter' in store, false)
    assert.equal('setProjectFilter' in store, false)
    assert.equal('visibleOccurrences' in store, false)

    // The raw week is the week: local plans of every project + the external one.
    assert.equal(store.occurrences.length, 5)
    assert.equal(store.skipped.length, 2)
    assert.deepEqual(store.projectShelves.open.map((b) => b.id), ['p-nav', 'p-mat', ''])
    assert.deepEqual(store.projectShelves.archived.map((b) => b.id), ['p-old'])
  } finally {
    delete globalThis.go
  }
})

test('archiving a shelf row sends the full project and refreshes the week', async () => {
  const { calls } = installBackend()
  try {
    const store = freshStore()
    await store.loadProjects()
    const row = store.projectShelves.open.find((b) => b.id === 'p-nav')

    const before = calls.length
    await store.setProjectArchived(row, true)
    const call = calls.find((c) => c.method === 'UpdateProject')
    assert.deepEqual(call.request, {
      name: '净值',
      color: '#2f6fed',
      sortOrder: 10,
      isArchived: true,
    })
    // The shelves move the project to the archive, the week does not change.
    assert.deepEqual(store.projectShelves.open.map((b) => b.id), ['p-mat', ''])
    assert.deepEqual(store.projectShelves.archived.map((b) => b.id), ['p-old', 'p-nav'])
    assert.equal(store.occurrences.length, 5)
    const fresh = calls.slice(before).map((c) => c.method)
    assert.ok(fresh.includes('GetOccurrences'), '归档后仍要刷新周视图')
    assert.ok(fresh.includes('ListProjects'), '归档后要刷新侧栏')

    // Restore puts it back on the open shelf.
    const archivedRow = store.projectShelves.archived.find((b) => b.id === 'p-nav')
    await store.setProjectArchived(archivedRow, false)
    assert.deepEqual(store.projectShelves.open.map((b) => b.id), ['p-nav', 'p-mat', ''])

    // A nameless row is ignored instead of sending a half request.
    await store.setProjectArchived(null, true)
    await store.setProjectArchived({ id: '' }, true)
  } finally {
    delete globalThis.go
  }
})

test('deleting a project only unbinds it: the plans come back ungrouped', async () => {
  const { calls, state } = installBackend()
  try {
    const store = freshStore()
    await store.loadProjects()

    const beforeDelete = calls.length
    await store.deleteProject('p-mat')
    const afterDelete = calls.slice(beforeDelete).map((c) => c.method)
    assert.ok(afterDelete.includes('DeleteProject'))
    assert.ok(afterDelete.includes('GetOccurrences'), '删除项目后必须刷新周视图')
    assert.ok(afterDelete.includes('ListProjects'), '删除项目后必须刷新侧栏计数')
    assert.equal(store.projects.some((p) => p.id === 'p-mat'), false)
    assert.deepEqual(
      store.occurrences.filter((o) => o.source === 'local').map((o) => o.id).sort(),
      ['o-loose', 'o-mat', 'o-nav', 'o-nav-2'],
      '删除项目不删除日程：系列变回未分组',
    )
    assert.equal(state.week.length, 5)
  } finally {
    delete globalThis.go
  }
})

test('creating a project refreshes the shelf and keeps the week untouched', async () => {
  const { calls } = installBackend()
  try {
    const store = freshStore()
    await store.loadProjects()

    const check = validateProjectDraft({ name: '周报', color: '#00897b', sortOrder: 40 })
    assert.equal(check.ok, true)
    const created = await store.createProject(check.request)
    assert.equal(created.id, 'p-new')
    const createCall = calls.find((c) => c.method === 'CreateProject')
    assert.deepEqual(createCall.request, check.request)
    assert.ok(store.projects.some((p) => p.id === 'p-new'))
    assert.ok(store.projectShelves.open.some((b) => b.id === 'p-new'))
    assert.equal(store.occurrences.length, 5)
  } finally {
    delete globalThis.go
  }
})

test('changing a series attribution refreshes the week and moves the bucket', async () => {
  const { calls, state } = installBackend()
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

    const request = { title: 'o-nav', projectId: 'p-mat' }
    await store.updateSeries('s-p-nav', request)

    const call = calls.find((c) => c.method === 'UpdateSeries')
    assert.deepEqual(call.request, request, 'the dialog sends the picked project explicitly')
    assert.ok(
      calls.slice(calls.indexOf(call)).some((c) => c.method === 'GetOccurrences'),
      '归属变更后必须刷新周视图',
    )
    // Both occurrences of that series follow it into the new project.
    assert.deepEqual(
      store.occurrences.filter((o) => o.projectId === 'p-mat').map((o) => o.id),
      ['o-nav', 'o-nav-2', 'o-mat'],
    )
  } finally {
    delete globalThis.go
  }
})

test('a missing or malformed ListProjects reply degrades to "only 未分组"', async () => {
  installBackend()
  try {
    delete globalThis.go.main.App.ListProjects
    const store = freshStore()
    await store.loadProjects()
    assert.deepEqual(store.projects, [])
    assert.equal(store.ungrouped.seriesCount, 0)
    assert.deepEqual(store.projectShelves.open.map((b) => b.id), [''])
    assert.deepEqual(store.projectShelves.archived, [])
    assert.equal(store.projectShelves.open[0].name, UNGROUPED_LABEL)
  } finally {
    delete globalThis.go
  }

  installBackend('not-a-list')
  try {
    const store = freshStore()
    await store.loadProjects()
    assert.deepEqual(store.projects, [])
    assert.deepEqual(store.projectShelves.open.map((b) => b.id), [''])
  } finally {
    delete globalThis.go
  }
})

// --------------------------------------------------------------- wiring

test('the sidebar renders the shelf and the archive, and never filters the week', () => {
  const app = src('src', 'App.vue')
  // Rows come from the store shelves, split open / archived.
  assert.match(app, /v-for="row in shelves\.open"/)
  assert.match(app, /v-for="row in shelves\.archived"/)
  assert.match(app, /store\.projectShelves/)
  // The one-click archive action is wired to the store, not to a filter.
  assert.match(app, /setArchived\(row, true\)/)
  assert.match(app, /setArchived\(row, false\)/)
  assert.match(app, /store\.setProjectArchived\(row, isArchived\)/)
  assert.match(app, /data-testid="archived-toggle"/)
  // A project row expands into its tasks; loops carry the 循环 tag.
  assert.match(app, /isProjectExpanded\(row\.id\)/)
  assert.match(app, /projectTasks\(row\.id\)/)
  assert.match(app, /seriesByProject/)
  assert.match(app, /editSeries\(task\.id\)/)
  assert.match(app, /↻ 循环/)
  assert.match(app, /series-empty/)
  // ...and the filter wiring is gone for good.
  assert.doesNotMatch(app, /setProjectFilter/)
  assert.doesNotMatch(app, /clearProjectFilter/)
  assert.doesNotMatch(app, /project-filter-clear/)
  assert.doesNotMatch(app, /store\.projectFilter/)
  // The grid gets the raw week (archived plans included), never a filtered view.
  assert.match(app, /<WeekCalendar[\s\S]{0,200}:occurrences="store\.occurrences"/)
  assert.match(app, /:calendar-colors="store\.calendarColors"/)
  // The skipped list is not filtered either.
  assert.match(app, /:items="store\.skipped"/)
  // A click on empty space does not pre-fill a project any more.
  assert.doesNotMatch(app, /prefill\.projectId = store\.projectFilter/)

  const store = src('src', 'stores', 'planner.js')
  for (const binding of ['ListProjects', 'CreateProject', 'UpdateProject', 'DeleteProject']) {
    assert.match(store, new RegExp(`'${binding}'`), `the store never calls ${binding}`)
  }
  assert.match(store, /projectShelves\(state\)[\s\S]{0,160}buildProjectShelves/)
  assert.match(store, /'ListSeries'/)
  assert.match(store, /async loadSeries\(\)/)
  assert.match(store, /seriesByProject\(state\)[\s\S]{0,120}buildSeriesByProject/)
  assert.doesNotMatch(store, /filterByProject/)
})

test('the store loads the task list and groups it by project', async () => {
  const { calls } = installBackend()
  try {
    const store = freshStore()
    await store.loadSeries()

    assert.ok(calls.some((c) => c.method === 'ListSeries'), 'the store never called ListSeries')
    assert.equal(store.series.length, 3)
    const tasks = store.seriesByProject['p-nav']
    assert.equal(tasks.length, 2)
    assert.equal(tasks.find((t) => t.id === 's-nav').recurring, true)
    assert.equal(tasks.find((t) => t.id === 's-nav-once').recurring, false)
    assert.equal(store.seriesByProject[''][0].id, 's-loose')
    assert.equal(store.seriesByProject[''][0].recurring, true)
  } finally {
    delete globalThis.go
  }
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
  // The copy explains that archiving is filing, not filtering.
  assert.match(dialog, /归档是收纳，不是筛选/)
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
  assert.match(css, /\.dialog-projects \{\s*width: min\(600px, 100\%\)/, 'the project dialog must stay compact')
  const body = /\.dialog-body \{([^}]*)\}/.exec(css)
  assert.ok(body, 'missing .dialog-body')
  assert.match(body[1], /overflow-y: auto/)
  assert.match(body[1], /min-height: 0/)
  assert.match(css, /\.project-action/)
  assert.match(css, /\.archived-toggle/)
  assert.match(css, /\.project-quick/)

  const pkg = JSON.parse(src('package.json'))
  const deps = Object.keys(pkg.dependencies || {})
  for (const heavy of ['element-plus', 'naive-ui', 'ant-design-vue', 'vuetify', 'quasar']) {
    assert.equal(deps.includes(heavy), false, `${heavy} is a heavy UI framework`)
  }
})
