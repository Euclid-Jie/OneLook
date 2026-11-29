<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'

import DetailDialog from './components/DetailDialog.vue'
import OccurrenceDialog from './components/OccurrenceDialog.vue'
import OccurrenceMenu from './components/OccurrenceMenu.vue'
import ProjectDialog from './components/ProjectDialog.vue'
import SeriesDialog from './components/SeriesDialog.vue'
import SettingsDialog from './components/SettingsDialog.vue'
import SkippedList from './components/SkippedList.vue'
import WeekCalendar from './components/WeekCalendar.vue'
import { isConnected, on } from './lib/bridge.js'
import { sidebarCalendarBadge, sidebarCalendarLabel } from './lib/sidebarModel.js'
import { skippedButtonLabel, skippedButtonTitle } from './lib/skippedModel.js'
import { toDateKey } from './lib/weekView.js'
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

// --------------------------------------------------------------- layout state
// The sidebar remembers its folded state; 160px open / 40px folded.
const sidebarCollapsed = ref(readSidebarCollapsed())

const rangeLabel = computed(() => {
  const { startMs, endMs } = store.range || {}
  if (!startMs || !endMs) return ''
  const last = new Date(endMs - 1)
  return `${toDateKey(startMs).slice(5).replace('-', '/')} — ${last.getMonth() + 1}/${last.getDate()}`
})

const stateLabel = computed(() => {
  if (store.syncStatus.state === 'syncing') return '同步中'
  if (store.syncStatus.state === 'error') return '同步失败'
  return '空闲'
})

const localCount = computed(() => store.localOccurrences.length)
const externalCount = computed(() => store.externalOccurrences.length)

// -------------------------------------------------------------- project state
// The sidebar project filter is display-only; the week grid renders the
// filtered view while external read-only events always stay (方案 A).
const selectedProject = computed(
  () => store.projectBuckets.find((bucket) => bucket.selected) || null,
)
const selectedProjectName = computed(() => (selectedProject.value ? selectedProject.value.name : ''))

function projectRowTitle(bucket) {
  const count = `${bucket.seriesCount} 个系列`
  if (bucket.selected) return `${bucket.name} · ${count} · 点击取消筛选`
  return `${bucket.name} · ${count} · 点击只看这个项目`
}

// ------------------------------------------------------------------ skipped UI
const skippedCount = computed(() => store.visibleSkippedCount)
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
  menu.value = { occurrence, x, y }
}

function onCreateAt(draft) {
  // A new plan inherits the active project filter, otherwise it would be created
  // into a bucket the user is not looking at.
  const prefill = { ...draft }
  if (store.projectFilter !== null) prefill.projectId = store.projectFilter
  seriesDialog.value = { series: null, prefill }
}

// Five-item menu dispatch (PLAN 8.1).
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
  // Backend pushes (PLAN 2): tray/scheduler rounds report here.
  unsubscribers.push(on('sync:status', (status) => store.applySyncStatus(status)))
  unsubscribers.push(on('sync:error', (status) => store.applySyncStatus(status)))
  unsubscribers.push(on('occurrence:changed', () => store.onOccurrencesChanged()))
  // Tray menu "设置" (PLAN 8.4).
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
      <div class="app-title">
        <strong>OneLook</strong>
        <span class="app-range">{{ rangeLabel }}</span>
      </div>
      <nav class="app-nav">
        <button type="button" class="btn btn-ghost btn-compact" @click="calendarRef?.prev()">上一周</button>
        <button type="button" class="btn btn-ghost btn-compact" @click="calendarRef?.today()">今天</button>
        <button type="button" class="btn btn-ghost btn-compact" @click="calendarRef?.next()">下一周</button>
      </nav>
      <div class="app-status" :data-state="store.syncStatus.state">
        <span class="dot"></span>
        <span class="status-text">{{ stateLabel }}</span>
        <span v-if="store.syncStatus.pendingChanges" class="pending">待推送 {{ store.syncStatus.pendingChanges }}</span>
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
          <h3 v-if="!sidebarCollapsed">日历</h3>
        </div>

        <ul class="calendar-list">
          <li
            v-for="cal in store.sidebarCalendars"
            :key="cal.id"
            class="calendar-item"
            :title="sidebarCalendarLabel(cal)"
            :data-calendar-id="cal.id"
          >
            <span class="swatch" :style="{ background: cal.color || (cal.local ? '#2f6fed' : '#8a94a6') }"></span>
            <template v-if="!sidebarCollapsed">
              <span class="calendar-name">{{ sidebarCalendarLabel(cal) }}</span>
              <span v-if="cal.local" class="count">{{ localCount }}</span>
              <span v-else class="badge">{{ sidebarCalendarBadge(cal) }}</span>
            </template>
          </li>
        </ul>

        <div class="project-section" data-testid="project-section">
          <div class="project-head">
            <h3 v-if="!sidebarCollapsed">项目</h3>
            <button
              type="button"
              class="btn btn-ghost btn-compact"
              data-testid="open-projects"
              title="项目管理：新建 / 改名 / 颜色 / 排序 / 归档 / 删除"
              @click="projectsOpen = true"
            >
              {{ sidebarCollapsed ? '⋯' : '管理' }}
            </button>
          </div>

          <ul class="project-list" data-testid="project-list">
            <li
              v-for="bucket in store.projectBuckets"
              :key="bucket.id || 'ungrouped'"
              class="project-item"
              :class="{ 'is-selected': bucket.selected, 'is-archived': bucket.isArchived }"
              :data-project-id="bucket.id"
              :data-selected="bucket.selected ? 'true' : 'false'"
              :title="projectRowTitle(bucket)"
              @click="store.setProjectFilter(bucket.id)"
            >
              <span class="swatch" :style="{ background: bucket.color }"></span>
              <template v-if="!sidebarCollapsed">
                <span class="project-name">{{ bucket.name }}</span>
                <span v-if="bucket.isArchived" class="badge">已归档</span>
                <span class="count">{{ bucket.seriesCount }}</span>
              </template>
            </li>
          </ul>

          <button
            v-if="!sidebarCollapsed && store.projectFilter !== null"
            type="button"
            class="btn btn-ghost btn-compact project-clear"
            data-testid="project-filter-clear"
            title="取消项目筛选"
            @click="store.clearProjectFilter()"
          >
            取消筛选：{{ selectedProjectName }}
          </button>
        </div>

        <p v-if="!sidebarCollapsed && !store.calendars.length" class="calendar-empty">
          未登记日历 — 在设置里填写凭据后点“加载日历”
        </p>
        <p v-else-if="!sidebarCollapsed" class="sidebar-note">
          外部事件 {{ externalCount }} 条（只读，不可拖拽）· 已跳过 {{ skippedCount }} 条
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
          :occurrences="store.visibleOccurrences"
          :initial-date="store.weekAnchor"
          @range-change="onRangeChange"
          @open-menu="onOpenMenu"
          @open-detail="detail = $event"
          @create-at="onCreateAt"
          @override="onDrop"
          @reset="onReset"
        />
      </main>
    </div>

    <SkippedList
      v-if="skippedOpen"
      :items="store.visibleSkipped"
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

    <SettingsDialog
      v-if="settingsOpen"
      @close="settingsOpen = false"
      @saved="onSettingsSaved"
    />
  </div>
</template>
