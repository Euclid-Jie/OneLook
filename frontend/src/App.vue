<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import AiPlanPanel from './components/AiPlanPanel.vue'
import DetailDialog from './components/DetailDialog.vue'
import OccurrenceDialog from './components/OccurrenceDialog.vue'
import OccurrenceMenu from './components/OccurrenceMenu.vue'
import ProjectDialog from './components/ProjectDialog.vue'
import SeriesDialog from './components/SeriesDialog.vue'
import SettingsDialog from './components/SettingsDialog.vue'
import SkippedList from './components/SkippedList.vue'
import WeekCalendar from './components/WeekCalendar.vue'
import { isConnected, on } from './lib/bridge.js'
import {
  LOCAL_CALENDAR_ID,
  calendarSwatch,
  sidebarCalendarBadge,
  sidebarCalendarLabel,
} from './lib/sidebarModel.js'
import { skippedButtonLabel, skippedButtonTitle } from './lib/skippedModel.js'
import { formatRangeLabel, formatSyncTime } from './lib/weekView.js'
import { usePlannerStore } from './stores/planner.js'

const SIDEBAR_STORAGE_KEY = 'onelook.sidebar.collapsed'

const store = usePlannerStore()
const unsubscribers = []

const calendarRef = ref(null)
const connected = computed(() => isConnected())

// ---------------------------------------------------------------- dialog state
const menu = ref(null) // { occurrence, x, y }
const detail = ref(null) // external occurrence
const occurrenceDialog = ref(null) // local occurrence
const seriesDialog = ref(null) // { series, prefill }
const settingsOpen = ref(false)
const projectsOpen = ref(false)
const skippedOpen = ref(false)
const skippedBusyId = ref('')
const aiPanelOpen = ref(false)

// --------------------------------------------------------------- layout state
// The sidebar remembers its folded state; 188px open / 44px folded.
const sidebarCollapsed = ref(readSidebarCollapsed())
const archivedOpen = ref(false)

const rangeLabel = computed(() => {
  const { startMs, endMs } = store.range || {}
  return formatRangeLabel(startMs, endMs)
})

// The header says what the LED means, and when the last round finished: "空闲"
// alone told the user nothing.
const stateLabel = computed(() => {
  if (store.syncStatus.state === 'syncing') return '同步中'
  if (store.syncStatus.state === 'error') return '同步失败'
  const at = formatSyncTime(store.syncStatus.lastSyncAt)
  return at ? `已同步 ${at}` : '尚未同步'
})

const externalCount = computed(() => store.externalOccurrences.length)

// -------------------------------------------------------------- project shelf
// A project is an archive folder, not a filter: clicking a row opens the
// manager, the hover action files it away (or brings it back). The week grid
// never narrows.
const shelves = computed(() => store.projectShelves)

// A project row expands into the tasks filed under it; it is a folder you open,
// never a filter over the week. The expanded set is UI state only.
const expandedProjects = ref([])

function projectKey(id) {
  return typeof id === 'string' ? id : ''
}

function isProjectExpanded(id) {
  return expandedProjects.value.includes(projectKey(id))
}

function toggleProject(id) {
  const key = projectKey(id)
  expandedProjects.value = expandedProjects.value.includes(key)
    ? expandedProjects.value.filter((item) => item !== key)
    : [...expandedProjects.value, key]
}

// A folded sidebar has no room for the task list: a click opens the manager.
function activateProject(id) {
  if (sidebarCollapsed.value) {
    projectsOpen.value = true
    return
  }
  toggleProject(id)
}

function projectTasks(id) {
  return store.seriesByProject[projectKey(id)] || []
}

function taskTitle(task) {
  const kind = task.recurring ? '循环' : '一次性'
  return `${task.title} · ${kind}${task.isActive ? '' : ' · 已停用'}`
}

async function editSeries(id) {
  if (!id) return
  try {
    seriesDialog.value = { series: await store.getSeries(id), prefill: {} }
  } catch {
    /* the store already surfaced the error */
  }
}

function calendarCount(calendar) {
  if (!calendar) return 0
  const id = calendar.local ? LOCAL_CALENDAR_ID : calendar.id
  return store.calendarCounts[id] || 0
}

function calendarRowTitle(calendar) {
  const label = sidebarCalendarLabel(calendar)
  const badge = sidebarCalendarBadge(calendar)
  return `${label} · ${badge} · 本周 ${calendarCount(calendar)} 条`
}

function projectRowTitle(row) {
  const action = isProjectExpanded(row.id) ? '点击收起任务' : '点击展开任务'
  return `${row.name} · ${row.seriesCount} 个系列 · ${action}`
}

async function setArchived(row, isArchived) {
  if (!row || !row.id) return
  try {
    await store.setProjectArchived(row, isArchived)
  } catch {
    /* the store already surfaced the error */
  }
}

// ------------------------------------------------------------------ skipped UI
const skippedCount = computed(() => store.skippedCount)
const skippedLabel = computed(() => skippedButtonLabel(skippedCount.value))
const skippedTitle = computed(() => skippedButtonTitle(skippedCount.value))

// -------------------------------------------------------------------- actions
function onRangeChange(range) {
  store.loadRange(range.startMs, range.endMs)
}

function onDrop({ id, payload }) {
  store.overrideOccurrence(id, payload).catch(() => {})
}

function onReset({ id }) {
  store.resetOccurrence(id).catch(() => {})
}

function onOpenMenu({ occurrence, x, y }) {
  // The payload was captured when the slip was rendered: prefer the live row so
  // a skip or a drag since then shows up in the menu state.
  const fresh = (store.occurrences || []).find((row) => row && row.id === occurrence?.id)
  menu.value = { occurrence: fresh || occurrence, x, y }
}

// Left click on a local plan opens the series editor directly (no menu).
function onOpenSeries(occurrence) {
  editSeries(occurrence?.seriesId)
}

function onCreateAt(draft) {
  // A new plan starts 未分组 unless the user files it: a project is an archive
  // folder, not a lens on the week.
  seriesDialog.value = { series: null, prefill: { ...draft } }
}

// Five-item menu dispatch.
async function onMenuAction(action) {
  const occurrence = menu.value?.occurrence
  menu.value = null
  if (!occurrence) return
  try {
    switch (action) {
      case 'edit-occurrence':
        occurrenceDialog.value = occurrence
        break
      case 'edit-series':
        seriesDialog.value = { series: await store.getSeries(occurrence.seriesId), prefill: {} }
        break
      case 'skip':
        await store.skipOccurrence(occurrence.id)
        break
      case 'restore':
        await store.restoreOccurrence(occurrence.id)
        break
      case 'delete-series':
        await store.deleteSeries(occurrence.seriesId)
        break
      default:
        break
    }
  } catch {
    /* the store already surfaced the error */
  }
}

async function onOccurrenceSaved(payload) {
  const occurrence = occurrenceDialog.value
  occurrenceDialog.value = null
  if (!occurrence) return
  try {
    await store.overrideOccurrence(occurrence.id, payload)
  } catch {
    /* the store already surfaced the error */
  }
}

async function onOccurrenceSkip() {
  const occurrence = occurrenceDialog.value
  occurrenceDialog.value = null
  if (occurrence) await store.skipOccurrence(occurrence.id).catch(() => {})
}

async function onOccurrenceRestore() {
  const occurrence = occurrenceDialog.value
  occurrenceDialog.value = null
  if (occurrence) await store.restoreOccurrence(occurrence.id).catch(() => {})
}

async function onOccurrenceReset() {
  const occurrence = occurrenceDialog.value
  occurrenceDialog.value = null
  if (occurrence) await store.resetOccurrence(occurrence.id).catch(() => {})
}

async function onDeleteSeries(id) {
  try {
    await store.deleteSeries(id)
    seriesDialog.value = null
  } catch {
    /* store surfaced the error */
  }
}

// ------------------------------------------------------------ skipped actions
async function toggleSkipped() {
  if (skippedOpen.value) {
    skippedOpen.value = false
    return
  }
  if (!skippedCount.value) return
  // Read the list again on open: a sync round may have skipped something since
  // the week was rendered.
  await store.loadSkipped()
  skippedOpen.value = skippedCount.value > 0
}

// Restoring refreshes the week grid and the list through the store; no sync
// round is needed for the row to come back.
async function onRestoreSkipped(id) {
  if (!id) return
  skippedBusyId.value = id
  try {
    await store.restoreSkipped(id)
  } catch {
    /* the store already surfaced the error */
  } finally {
    skippedBusyId.value = ''
  }
}

// ------------------------------------------------------------------- settings
function openSettings() {
  settingsOpen.value = true
  store.loadSettings()
  store.loadCalendars()
}

// Saving the settings must show the new tick immediately: reload the calendar
// list AND the visible week (GetCalendars + GetOccurrences + the skipped list).
async function onSettingsSaved() {
  await store.loadSidebar()
}

// 对话新建面板里的建议卡片在这里落地成预填的新建计划对话框（保存仍走弹窗）。
function onAiPrefill(prefill) {
  aiPanelOpen.value = false
  seriesDialog.value = { series: null, prefill: { ...prefill } }
}

// ---------------------------------------------------------------------- theme
// The `theme` setting (system | light | dark) drives one data attribute; the
// stylesheet only holds CSS variables, so no theme library is needed.
function applyTheme(theme) {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  if (theme === 'light' || theme === 'dark') root.dataset.theme = theme
  else delete root.dataset.theme
}

watch(() => store.settings && store.settings.theme, (theme) => applyTheme(theme), { immediate: true })

// --------------------------------------------------------------- sidebar fold
function readSidebarCollapsed() {
  try {
    return globalThis.localStorage?.getItem(SIDEBAR_STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

function toggleSidebar() {
  sidebarCollapsed.value = !sidebarCollapsed.value
  try {
    globalThis.localStorage?.setItem(SIDEBAR_STORAGE_KEY, sidebarCollapsed.value ? '1' : '0')
  } catch {
    /* a private-mode storage failure must not break the layout */
  }
}

onMounted(() => {
  store.refreshAll()
  if (!connected.value) return
  // Backend pushes: tray/scheduler rounds report here.
  unsubscribers.push(on('sync:status', (status) => store.applySyncStatus(status)))
  unsubscribers.push(on('sync:error', (status) => store.applySyncStatus(status)))
  unsubscribers.push(on('occurrence:changed', () => store.onOccurrencesChanged()))
  // Tray menu "设置".
  unsubscribers.push(on('ui:open-settings', () => openSettings()))
})

onBeforeUnmount(() => {
  while (unsubscribers.length) {
    const off = unsubscribers.pop()
    if (typeof off === 'function') off()
  }
})
</script>

<template>
  <div class="app-shell">
    <header class="app-toolbar">
      <span class="app-mark">OneLook</span>
      <span class="app-range">{{ rangeLabel }}</span>

      <nav class="app-nav" aria-label="切换周">
        <button type="button" class="nav-key" @click="calendarRef?.prev()">上一周</button>
        <button type="button" class="nav-key" @click="calendarRef?.today()">今天</button>
        <button type="button" class="nav-key" @click="calendarRef?.next()">下一周</button>
      </nav>

      <div class="app-status" :data-state="store.syncStatus.state">
        <span class="dot" aria-hidden="true"></span>
        <span class="status-text">{{ stateLabel }}</span>
        <span v-if="store.syncStatus.pendingChanges" class="pending">
          待推送 {{ store.syncStatus.pendingChanges }}
        </span>
        <button
          type="button"
          class="btn btn-ghost btn-compact"
          :disabled="!connected || store.syncStatus.state === 'syncing'"
          @click="store.triggerSync()"
        >
          立即同步
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-compact ai-entry"
          data-testid="open-ai-panel"
          title="对话新建日程"
          :disabled="!connected"
          @click="aiPanelOpen = true"
        >
          <svg viewBox="0 0 16 16" aria-hidden="true" focusable="false">
            <path
              d="M2 3.2h12v7.2H7.2L3.8 13v-2.6H2z"
              fill="none"
              stroke="currentColor"
              stroke-width="1.3"
              stroke-linejoin="round"
            />
          </svg>
          对话新建
        </button>
        <button
          type="button"
          class="btn btn-ghost btn-compact"
          data-testid="open-skipped"
          :disabled="!skippedCount"
          :data-count="skippedCount"
          :title="skippedTitle"
          @click="toggleSkipped()"
        >
          {{ skippedLabel }}
        </button>
        <button type="button" class="btn btn-ghost btn-compact" data-testid="open-settings" @click="openSettings()">
          设置
        </button>
      </div>
    </header>

    <div class="app-body">
      <aside
        class="app-sidebar"
        :class="{ 'is-collapsed': sidebarCollapsed }"
        :data-collapsed="sidebarCollapsed ? 'true' : 'false'"
        data-testid="sidebar"
      >
        <div class="sidebar-head">
          <h3 v-if="!sidebarCollapsed">日历</h3>
          <button
            type="button"
            class="sidebar-toggle"
            data-testid="sidebar-toggle"
            :title="sidebarCollapsed ? '展开侧栏' : '折叠侧栏'"
            :aria-expanded="sidebarCollapsed ? 'false' : 'true'"
            @click="toggleSidebar()"
          >
            {{ sidebarCollapsed ? '»' : '«' }}
          </button>
        </div>

        <ul class="calendar-list">
          <li
            v-for="cal in store.sidebarCalendars"
            :key="cal.id"
            class="calendar-item"
            :class="{ 'is-local': cal.local }"
            :title="calendarRowTitle(cal)"
            :data-calendar-id="cal.id"
          >
            <span
              class="swatch"
              :style="cal.local ? { background: calendarSwatch(cal) } : { borderColor: calendarSwatch(cal) }"
            ></span>
            <template v-if="!sidebarCollapsed">
              <span class="calendar-name">{{ sidebarCalendarLabel(cal) }}</span>
              <span class="count">{{ calendarCount(cal) }}</span>
            </template>
          </li>
        </ul>

        <div class="project-section" data-testid="project-section">
          <div class="project-head">
            <h3 v-if="!sidebarCollapsed">项目归档</h3>
            <button
              type="button"
              class="project-manage"
              data-testid="open-projects"
              title="项目管理：新建 / 改名 / 颜色 / 排序 / 归档 / 删除"
              @click="projectsOpen = true"
            >
              {{ sidebarCollapsed ? '⋯' : '管理' }}
            </button>
          </div>

          <ul class="project-list" data-testid="project-list">
            <li
              v-for="row in shelves.open"
              :key="row.id || 'ungrouped'"
              class="project-group"
              :class="{ 'is-expanded': isProjectExpanded(row.id) }"
            >
              <div class="project-item" :class="{ 'is-ungrouped': row.ungrouped }" :data-project-id="row.id">
                <button
                  type="button"
                  class="project-open"
                  :title="projectRowTitle(row)"
                  :aria-expanded="isProjectExpanded(row.id) ? 'true' : 'false'"
                  @click="activateProject(row.id)"
                >
                  <span class="project-caret" aria-hidden="true">›</span>
                  <span class="swatch" :style="{ background: row.color }"></span>
                  <template v-if="!sidebarCollapsed">
                    <span class="project-name">{{ row.name }}</span>
                    <span class="count">{{ row.seriesCount }}</span>
                  </template>
                </button>
                <button
                  v-if="row.id && !sidebarCollapsed"
                  type="button"
                  class="project-action"
                  :title="`归档「${row.name}」`"
                  :aria-label="`归档「${row.name}」`"
                  @click.stop="setArchived(row, true)"
                >
                  归档
                </button>
              </div>

              <ul v-if="!sidebarCollapsed && isProjectExpanded(row.id)" class="series-list">
                <li
                  v-for="task in projectTasks(row.id)"
                  :key="task.id"
                  class="series-item"
                  :class="{ 'is-off': !task.isActive }"
                >
                  <button type="button" class="series-open" :title="taskTitle(task)" @click.stop="editSeries(task.id)">
                    <span class="series-title">{{ task.title }}</span>
                    <span v-if="task.recurring" class="series-tag">↻ 循环</span>
                    <span v-else-if="!task.isActive" class="series-tag is-off">停用</span>
                  </button>
                </li>
                <li v-if="!projectTasks(row.id).length" class="series-empty">这个项目还没有任务</li>
              </ul>
            </li>
          </ul>

          <template v-if="shelves.archived.length">
            <button
              type="button"
              class="archived-toggle"
              :aria-expanded="archivedOpen ? 'true' : 'false'"
              data-testid="archived-toggle"
              @click="archivedOpen = !archivedOpen"
            >
              <span class="caret" aria-hidden="true">›</span>
              <span v-if="!sidebarCollapsed">已归档 {{ shelves.archived.length }}</span>
            </button>
            <ul v-if="archivedOpen" class="project-list archived-list">
              <li
                v-for="row in shelves.archived"
                :key="row.id"
                class="project-group"
                :class="{ 'is-expanded': isProjectExpanded(row.id) }"
              >
                <div class="project-item is-archived" :data-project-id="row.id">
                  <button
                    type="button"
                    class="project-open"
                    :title="projectRowTitle(row)"
                    :aria-expanded="isProjectExpanded(row.id) ? 'true' : 'false'"
                    @click="activateProject(row.id)"
                  >
                    <span class="project-caret" aria-hidden="true">›</span>
                    <span class="swatch" :style="{ background: row.color }"></span>
                    <template v-if="!sidebarCollapsed">
                      <span class="project-name">{{ row.name }}</span>
                      <span class="count">{{ row.seriesCount }}</span>
                    </template>
                  </button>
                  <button
                    v-if="!sidebarCollapsed"
                    type="button"
                    class="project-action"
                    :title="`恢复「${row.name}」`"
                    :aria-label="`恢复「${row.name}」`"
                    @click.stop="setArchived(row, false)"
                  >
                    恢复
                  </button>
                </div>

                <ul v-if="!sidebarCollapsed && isProjectExpanded(row.id)" class="series-list">
                  <li
                    v-for="task in projectTasks(row.id)"
                    :key="task.id"
                    class="series-item"
                    :class="{ 'is-off': !task.isActive }"
                  >
                    <button type="button" class="series-open" :title="taskTitle(task)" @click.stop="editSeries(task.id)">
                      <span class="series-title">{{ task.title }}</span>
                      <span v-if="task.recurring" class="series-tag">↻ 循环</span>
                      <span v-else-if="!task.isActive" class="series-tag is-off">停用</span>
                    </button>
                  </li>
                  <li v-if="!projectTasks(row.id).length" class="series-empty">这个项目还没有任务</li>
                </ul>
              </li>
            </ul>
          </template>
        </div>

        <p v-if="!sidebarCollapsed && !store.calendars.length" class="calendar-empty">
          未登记日历 — 在设置里填写凭据后点“加载日历”
        </p>
        <p v-else-if="!sidebarCollapsed" class="sidebar-note">
          外部日历只读 {{ externalCount }} 条 · 已跳过 {{ skippedCount }} 条
        </p>
      </aside>

      <main class="app-main">
        <p v-if="store.error" class="notice notice-error">{{ store.error }}</p>
        <p v-if="!connected" class="notice">
          未连接 Wails 后端：前端骨架可独立构建。运行 <code>wails dev</code> 查看真实数据。
        </p>
        <ul v-if="store.warnings.length" class="notice notice-warn">
          <li v-for="w in store.warnings" :key="w">{{ w }}</li>
        </ul>
        <WeekCalendar
          ref="calendarRef"
          :occurrences="store.occurrences"
          :calendar-colors="store.calendarColors"
          :initial-date="store.weekAnchor"
          @range-change="onRangeChange"
          @open-menu="onOpenMenu"
          @open-series="onOpenSeries"
          @open-detail="detail = $event"
          @create-at="onCreateAt"
          @override="onDrop"
          @reset="onReset"
        />
      </main>
    </div>

    <SkippedList
      v-if="skippedOpen"
      :items="store.skipped"
      :projects="store.projects"
      :busy-id="skippedBusyId"
      @restore="onRestoreSkipped"
      @close="skippedOpen = false"
    />

    <OccurrenceMenu
      v-if="menu"
      :occurrence="menu.occurrence"
      :x="menu.x"
      :y="menu.y"
      @action="onMenuAction"
      @close="menu = null"
    />

    <DetailDialog v-if="detail" :occurrence="detail" @close="detail = null" />

    <OccurrenceDialog
      v-if="occurrenceDialog"
      :occurrence="occurrenceDialog"
      @save="onOccurrenceSaved"
      @reset="onOccurrenceReset"
      @skip="onOccurrenceSkip"
      @restore="onOccurrenceRestore"
      @close="occurrenceDialog = null"
    />

    <SeriesDialog
      v-if="seriesDialog"
      :series="seriesDialog.series"
      :prefill="seriesDialog.prefill"
      :occurrences="store.occurrences"
      @saved="seriesDialog = null"
      @close="seriesDialog = null"
      @delete="onDeleteSeries"
    />

    <ProjectDialog v-if="projectsOpen" @close="projectsOpen = false" />

    <AiPlanPanel v-if="aiPanelOpen" @prefill="onAiPrefill" @close="aiPanelOpen = false" />

    <SettingsDialog
      v-if="settingsOpen"
      @close="settingsOpen = false"
      @saved="onSettingsSaved"
    />
  </div>
</template>
