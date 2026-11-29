import { defineStore } from 'pinia'

import { invoke } from '../lib/bridge.js'
import {
  filterOccurrences as filterByProject,
  filterSkipped as filterSkippedByProject,
  isKnownProject,
  partitionProjects,
  projectBuckets as buildProjectBuckets,
  toggleProjectFilter,
} from '../lib/projectModel.js'
import { sidebarCalendars as buildSidebarCalendars } from '../lib/sidebarModel.js'
import { weekRangeMs } from '../lib/weekView.js'

// syncWarnings normalises the backend warnings of a SyncStatus: an older backend
// without the field (or a null) means "no warnings", never a crash, and blank
// entries are dropped so the list only holds visible lines.
function syncWarnings(status) {
  const list = status && status.warnings
  if (!Array.isArray(list)) return []
  return list.filter((w) => typeof w === 'string' && w.trim() !== '')
}

// usePlannerStore owns the data of the main window: the visible range, the
// occurrences of that range, the calendar list, the sync status and the
// settings. Dialogs keep their own draft state and call the actions below.
export const usePlannerStore = defineStore('planner', {
  state: () => ({
    weekAnchor: Date.now(),
    range: weekRangeMs(Date.now()),
    occurrences: [],
    // skipped is the "已跳过" list of the visible week (GetSkippedOccurrences).
    // It is separate from occurrences: the week grid keeps hiding skipped rows.
    skipped: [],
    calendars: [],
    // projects holds every project, archived included (the management dialog
    // needs them); ungrouped is the synthetic 未分组 bucket from ListProjects.
    projects: [],
    ungrouped: { id: '', name: '未分组', color: '', sortOrder: 0, isArchived: false, seriesCount: 0, ungrouped: true },
    // projectFilter: null = no filter, '' = 未分组, otherwise a project id.
    // It is display-only: GetOccurrences keeps its signature and payload.
    projectFilter: null,
    settings: null,
    syncStatus: { state: 'idle', lastSyncAt: 0, lastError: '', pendingChanges: 0 },
    warnings: [],
    loading: false,
    error: '',
  }),
  getters: {
    localOccurrences(state) {
      return state.occurrences.filter((o) => o.source === 'local')
    },
    externalOccurrences(state) {
      return state.occurrences.filter((o) => o.source !== 'local')
    },
    // sidebarCalendars mirrors the backend read filter: 本地计划 + is_read, no
    // write calendar. The settings dialog keeps using `calendars` (everything).
    sidebarCalendars(state) {
      return buildSidebarCalendars(state.calendars)
    },
    // projectBuckets are the sidebar project rows (archived hidden unless they
    // are the active filter) plus the always-present 未分组 row.
    projectBuckets(state) {
      return buildProjectBuckets({
        projects: state.projects,
        ungrouped: state.ungrouped,
        selectedId: state.projectFilter,
      })
    },
    // occurrences is the RAW backend reply; the week grid renders this
    // project-filtered view instead. External events are never filtered.
    visibleOccurrences(state) {
      return filterByProject(state.occurrences, state.projectFilter)
    },
    // visibleSkipped follows the same selection (已跳过 list).
    visibleSkipped(state) {
      return filterSkippedByProject(state.skipped, state.projectFilter)
    },
    skippedCount(state) {
      return state.skipped.length
    },
    visibleSkippedCount() {
      return this.visibleSkipped.length
    },
    ungroupedCount(state) {
      return state.ungrouped ? state.ungrouped.seriesCount : 0
    },
  },
  actions: {
    // loadRange fetches one visible week (FullCalendar datesSet).
    async loadRange(startMs, endMs) {
      if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs) return
      this.range = { startMs, endMs }
      this.weekAnchor = startMs
      await Promise.all([this.loadWeek(), this.loadSkipped()])
    },
    async loadWeek() {
      this.loading = true
      this.error = ''
      try {
        const { startMs, endMs } = this.range || weekRangeMs(this.weekAnchor)
        this.occurrences = await invoke('GetOccurrences', startMs, endMs)
      } catch (err) {
        this.error = err.message || String(err)
        this.occurrences = []
      } finally {
        this.loading = false
      }
    },
    // loadSkipped fills the "已跳过" list of the current range. It is best
    // effort: a backend without the binding (or a bad range) must not break the
    // week view, it only empties the list.
    async loadSkipped() {
      const { startMs, endMs } = this.range || weekRangeMs(this.weekAnchor)
      if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs <= startMs) {
        this.skipped = []
        return
      }
      try {
        const list = await invoke('GetSkippedOccurrences', startMs, endMs)
        this.skipped = Array.isArray(list) ? list : []
      } catch {
        this.skipped = []
      }
    },
    async loadCalendars() {
      try {
        this.calendars = await invoke('GetCalendars')
      } catch {
        this.calendars = []
      }
    },
    // loadProjects fills the sidebar groups. It is additive and best effort: a
    // build without the binding (or a malformed reply) degrades to "only 未分组"
    // instead of breaking the week view.
    async loadProjects() {
      try {
        const reply = await invoke('ListProjects')
        const { projects, ungrouped } = partitionProjects(reply)
        this.projects = projects
        this.ungrouped = ungrouped
        // A filter pointing at a project that disappeared (deleted elsewhere)
        // is dropped, never left dangling.
        if (this.projectFilter !== null && this.projectFilter !== '') {
          const stillThere = projects.some((p) => p.id === this.projectFilter)
          if (!stillThere) this.projectFilter = null
        }
      } catch {
        this.projects = []
      }
    },
    // setProjectFilter is the sidebar click: same id again → cancel, and an
    // unknown/blank id is ignored instead of filtering the week down to nothing.
    setProjectFilter(id) {
      if (!isKnownProject(id, this.projects)) {
        this.projectFilter = null
        return
      }
      this.projectFilter = toggleProjectFilter(this.projectFilter, id)
    },
    clearProjectFilter() {
      this.projectFilter = null
    },
    async discoverCalendars(source) {
      this.error = ''
      try {
        this.calendars = await invoke('LoadCalendars', source)
        return this.calendars
      } catch (err) {
        this.error = err.message || String(err)
        throw err
      }
    },
    async loadSyncStatus() {
      try {
        const status = await invoke('GetSyncStatus')
        this.syncStatus = status
        this.warnings = syncWarnings(status)
      } catch {
        /* keep the last known status */
      }
    },
    async triggerSync() {
      this.error = ''
      try {
        await invoke('TriggerSync')
      } catch (err) {
        this.error = err.message || String(err)
      } finally {
        await Promise.all([this.loadSyncStatus(), this.loadWeek(), this.loadSkipped()])
      }
    },
    // Pushed by the backend (app.go events, PLAN 2 event bus).
    // A degraded calendar arrives as `warnings`: it is shown as a note and it is
    // NOT an error (lastError stays empty, so the week view keeps working).
    applySyncStatus(status) {
      if (!status) return
      this.syncStatus = status
      this.warnings = syncWarnings(status)
      if (status.lastError) this.error = status.lastError
    },
    async onOccurrencesChanged() {
      await Promise.all([this.loadWeek(), this.loadSkipped()])
    },
    async refreshAll() {
      await Promise.all([
        this.loadWeek(),
        this.loadSkipped(),
        this.loadCalendars(),
        this.loadProjects(),
        this.loadSyncStatus(),
        this.loadSettings(),
      ])
    },
    // loadSidebar reloads only what the sidebar and the week grid show. Saving
    // the settings calls it so a fresh tick appears immediately, without
    // waiting for the next sync round.
    async loadSidebar() {
      await Promise.all([this.loadCalendars(), this.loadProjects(), this.loadWeek(), this.loadSkipped()])
    },

    // ------------------------------------------------------------ project CRUD
    async createProject(request) {
      const created = await this.runEdit('CreateProject', [request])
      return created
    },
    async updateProject(id, request) {
      return this.runEdit('UpdateProject', [id, request])
    },
    async deleteProject(id) {
      return this.runEdit('DeleteProject', [id])
    },

    // ------------------------------------------------------------ series CRUD
    async getSeries(id) {
      return invoke('GetSeries', id)
    },
    async createSeries(request) {
      return this.runEdit('CreateSeries', [request])
    },
    async updateSeries(id, request) {
      return this.runEdit('UpdateSeries', [id, request])
    },
    async deleteSeries(id) {
      return this.runEdit('DeleteSeries', [id])
    },

    // ------------------------------------------------------- occurrence edits
    async overrideOccurrence(id, payload) {
      return this.runEdit('OverrideOccurrence', [id, payload])
    },
    async resetOccurrence(id) {
      return this.runEdit('ResetOccurrence', [id])
    },
    async skipOccurrence(id) {
      return this.runEdit('SkipOccurrence', [id])
    },
    async restoreOccurrence(id) {
      return this.runEdit('RestoreOccurrence', [id])
    },
    // restoreSkipped is the "恢复本次" button of the "已跳过" list: same binding,
    // and runEdit refreshes the week view + the list right away.
    async restoreSkipped(id) {
      return this.runEdit('RestoreOccurrence', [id])
    },

    // ------------------------------------------------------ SP rule migration
    // importSPRules imports the three fixed rules (PLAN 10). A repeated click is
    // idempotent: the backend answers created=0 / skipped=3 and the UI shows it,
    // it is not an error. The week view is refreshed so the materialized slots
    // appear without waiting for a sync round.
    async importSPRules() {
      this.error = ''
      try {
        const result = await invoke('ImportSPRules')
        await Promise.all([this.loadWeek(), this.loadSkipped(), this.loadSyncStatus()])
        return result
      } catch (err) {
        this.error = err.message || String(err)
        throw err
      }
    },

    // ------------------------------------------------------------ settings
    async loadSettings() {
      try {
        this.settings = await invoke('GetSettings')
        return this.settings
      } catch (err) {
        this.error = err.message || String(err)
        return null
      }
    },
    async saveSettings(payload) {
      this.error = ''
      await invoke('SaveSettings', payload)
      await this.loadSettings()
    },
    async testConnection(source) {
      return invoke('TestConnection', source)
    },

    // runEdit wraps a write binding with error handling and a week refresh.
    async runEdit(method, args, { silent = false } = {}) {
      if (!silent) this.error = ''
      try {
        const result = await invoke(method, ...args)
        await Promise.all([
          this.loadWeek(),
          this.loadSkipped(),
          this.loadProjects(),
          this.loadSyncStatus(),
        ])
        return result
      } catch (err) {
        this.error = err.message || String(err)
        throw err
      }
    },
  },
})
