import { defineStore } from 'pinia'

import { invoke } from '../lib/bridge.js'
import { calendarColorMap } from '../lib/calendarColors.js'
import {
  archivePatch,
  partitionProjects,
  projectShelves as buildProjectShelves,
  seriesByProject as buildSeriesByProject,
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
    // series is every task definition (ListSeries): a project row expands into
    // it, recurring ones carry the 循环 tag.
    series: [],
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
    // calendarColors is { calendarId: swatch } for the week grid, so every
    // external event wears the colour of the calendar it came from.
    calendarColors(state) {
      return calendarColorMap(state.calendars)
    },
    // calendarCounts is the legend count of the sidebar: how many events of the
    // visible week come from each calendar (local plans included).
    calendarCounts(state) {
      const counts = { local: 0 }
      for (const occ of state.occurrences) {
        if (!occ) continue
        if (occ.source === 'local') {
          counts.local += 1
          continue
        }
        if (!occ.calendarId) continue
        counts[occ.calendarId] = (counts[occ.calendarId] || 0) + 1
      }
      return counts
    },
    // projectShelves are the sidebar rows: the open shelf (未分组 last) and the
    // archived shelf. They are navigation, never a filter.
    projectShelves(state) {
      return buildProjectShelves({ projects: state.projects, ungrouped: state.ungrouped })
    },
    // seriesByProject groups the task list by project ("" = 未分组), sorted by
    // title, with the recurring flag the sidebar renders.
    seriesByProject(state) {
      return buildSeriesByProject(state.series)
    },
    skippedCount(state) {
      return state.skipped.length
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
    // loadProjects fills the sidebar shelves. It is additive and best effort: a
    // build without the binding (or a malformed reply) degrades to "only 未分组"
    // instead of breaking the week view.
    async loadProjects() {
      try {
        const reply = await invoke('ListProjects')
        const { projects, ungrouped } = partitionProjects(reply)
        this.projects = projects
        this.ungrouped = ungrouped
      } catch {
        this.projects = []
      }
    },
    // loadSeries fills the expandable task lists of the shelf. Best effort: an
    // older backend without the binding simply shows no tasks.
    async loadSeries() {
      try {
        const list = await invoke('ListSeries')
        this.series = Array.isArray(list) ? list : []
      } catch {
        this.series = []
      }
    },
    // setCalendarColor writes the user's colour override and refreshes every
    // swatch (sidebar + week grid) from the returned calendar list.
    async setCalendarColor(id, color) {
      this.error = ''
      try {
        this.calendars = await invoke('SetCalendarColor', id, color)
      } catch (err) {
        this.error = err.message || String(err)
        throw err
      }
    },
    // joinMeeting hands a validated wemeet:// (or invite) URL to the OS.
    async joinMeeting(url) {
      return invoke('OpenMeetingURL', url)
    },
    // aiPlanConversation sends one user/assistant turn to the configured
    // OpenAI-compatible endpoint and returns { reply, action }. Proposing never
    // writes: the save still goes through createSeries.
    async aiPlanConversation(messages) {
      return invoke('AIPlanConversation', messages)
    },
    // setProjectArchived is the one-click "归档"/"恢复" of a shelf row. The
    // week is refreshed too, because a plan keeps showing whether its project
    // is filed open or archived.
    async setProjectArchived(project, isArchived) {
      if (!project || !project.id) return null
      return this.runEdit('UpdateProject', [project.id, archivePatch(project, isArchived)])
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
    // addICSSubscription registers one read-only .ics feed. The returned list is
    // the whole registry, so the settings page and the sidebar refresh together.
    async addICSSubscription(request) {
      this.error = ''
      try {
        this.calendars = await invoke('AddICSSubscription', request)
        return this.calendars
      } catch (err) {
        this.error = err.message || String(err)
        throw err
      }
    },
    // deleteCalendar unsubscribes an ICS feed and drops its cached events.
    async deleteCalendar(id) {
      this.error = ''
      try {
        this.calendars = await invoke('DeleteCalendar', id)
        await Promise.all([this.loadWeek(), this.loadSkipped(), this.loadCalendars()])
        return this.calendars
      } catch (err) {
        this.error = err.message || String(err)
        throw err
      }
    },
    async testICSFeed(url) {
      return invoke('TestICSFeed', url)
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
      // The backend emits its own status events, but the click should light the
      // LED immediately instead of waiting for the first event to arrive.
      this.syncStatus = { ...this.syncStatus, state: 'syncing' }
      try {
        await invoke('TriggerSync')
      } catch (err) {
        this.error = err.message || String(err)
      } finally {
        await Promise.all([this.loadSyncStatus(), this.loadWeek(), this.loadSkipped()])
      }
    },
    // Pushed by the backend.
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
        this.loadSeries(),
        this.loadSyncStatus(),
        this.loadSettings(),
      ])
    },
    // loadSidebar reloads only what the sidebar and the week grid show. Saving
    // the settings calls it so a fresh tick appears immediately, without
    // waiting for the next sync round.
    async loadSidebar() {
      await Promise.all([
        this.loadCalendars(),
        this.loadProjects(),
        this.loadSeries(),
        this.loadWeek(),
        this.loadSkipped(),
      ])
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
          this.loadSeries(),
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
