<script setup>
import { computed, reactive, ref, watch } from 'vue'

import MeetingBlock from './MeetingBlock.vue'
import { previewSlots } from '../lib/presetPreview.js'
import {
  NEW_PROJECT_ID,
  PROJECT_COLORS,
  projectLabel,
  projectOptions,
  validateProjectDraft,
} from '../lib/projectModel.js'
import {
  END_MODES,
  ORDINALS,
  PRESET_OPTIONS,
  WEEKDAYS,
} from '../lib/rrulePresets.js'
import {
  draftFromSeries,
  draftToRequest,
  emptyDraft,
  preflightWarnings,
  previewLabel,
  saveGate,
  validateDraft,
} from '../lib/seriesModel.js'
import { usePlannerStore } from '../stores/planner.js'

// Series editor: definition, recurrence preset, end condition,
// next-3 preview and the "rule change destroys adjustments" confirmation.
const props = defineProps({
  series: { type: Object, default: null },
  prefill: { type: Object, default: () => ({}) },
  occurrences: { type: Array, default: () => [] },
})

const emit = defineEmits(['saved', 'close'])

const store = usePlannerStore()

const editing = computed(() => Boolean(props.series && props.series.id))
const draft = reactive(props.series ? draftFromSeries(props.series) : emptyDraft(props.prefill))
const error = ref('')
const saving = ref(false)
const confirmWarnings = ref([])
const confirmStage = ref('') // '' | 'preflight' | 'backend'
const accepted = ref(false)

watch(
  () => props.series,
  (series) => {
    Object.assign(draft, series ? draftFromSeries(series) : emptyDraft(props.prefill))
  },
)

const request = computed(() => draftToRequest(draft))
const showsInterval = computed(() => draft.preset !== 'none' && draft.preset !== 'weekdays')
const showsWeekdays = computed(() => draft.preset === 'weekly')
const showsMonthDay = computed(() => draft.preset === 'monthly-date')
const showsOrdinal = computed(() => draft.preset === 'monthly-weekday')

// ------------------------------------------------------------- project picker
// The dropdown is 未分组 + the selectable projects + 「新建项目…」. An archived
// project stays selectable while it is the current value, so editing a plan of
// an archived project never re-groups it by accident.
const projectChoices = computed(() => projectOptions(store.projects, draft.projectId))
const projectSummary = computed(() => projectLabel(draft.projectId, store.projects))
const showNewProject = ref(false)
const newProject = reactive({ name: '', color: PROJECT_COLORS[0] })
const newProjectError = ref('')
const creatingProject = ref(false)

function onProjectChange(event) {
  const value = event && event.target ? event.target.value : ''
  if (value === NEW_PROJECT_ID) {
    showNewProject.value = true
    newProjectError.value = ''
    // Keep the current selection until the new project really exists.
    if (event && event.target) event.target.value = draft.projectId || ''
    return
  }
  draft.projectId = value
}

async function createProjectNow() {
  newProjectError.value = ''
  const check = validateProjectDraft({ name: newProject.name, color: newProject.color, sortOrder: 0 })
  if (!check.ok) {
    newProjectError.value = check.error
    return
  }
  creatingProject.value = true
  try {
    const created = await store.createProject(check.request)
    draft.projectId = created && created.id ? created.id : ''
    newProject.name = ''
    showNewProject.value = false
  } catch (err) {
    newProjectError.value = err.message || String(err)
  } finally {
    creatingProject.value = false
  }
}

const preview = computed(() =>
  previewSlots({
    startDate: draft.startDate,
    preset: draft.preset,
    interval: draft.interval,
    byDay: draft.byDay,
    monthDay: draft.monthDay,
    ordinal: draft.ordinal,
    end: draft.end,
    take: 3,
  }),
)

const original = computed(() => (props.series ? props.series : null))
const preflight = computed(() =>
  preflightWarnings({
    original: original.value,
    request: request.value,
    occurrences: props.occurrences,
    seriesID: props.series?.id,
  }),
)

function toggleWeekday(code) {
  const set = new Set(draft.byDay)
  if (set.has(code)) set.delete(code)
  else set.add(code)
  draft.byDay = WEEKDAYS.map((d) => d.code).filter((c) => set.has(c))
  if (draft.byDay.length === 0) draft.byDay = [code]
}

async function save() {
  error.value = ''
  const check = validateDraft(draft)
  if (!check.ok) {
    error.value = check.error
    return
  }
  const body = check.request

  // Step 1: the rule change would delete window adjustments → ask first.
  const gate = saveGate({ warnings: preflight.value, confirmed: accepted.value })
  if (gate.action === 'confirm') {
    confirmWarnings.value = gate.warnings
    confirmStage.value = 'preflight'
    return
  }

  saving.value = true
  try {
    if (editing.value) {
      const result = await store.updateSeries(props.series.id, body)
      const warnings = (result && result.warnings) || []
      if (warnings.length > 0 && !accepted.value) {
        // Step 2: the backend found more than the client could see.
        confirmWarnings.value = warnings
        confirmStage.value = 'backend'
        return
      }
      emit('saved', result)
    } else {
      const created = await store.createSeries(body)
      emit('saved', created)
    }
    emit('close')
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    saving.value = false
  }
}

function acceptWarnings() {
  accepted.value = true
  confirmWarnings.value = []
  confirmStage.value = ''
  save()
}

function dismissWarnings() {
  confirmWarnings.value = []
  confirmStage.value = ''
  accepted.value = false
}
</script>

<template>
  <div class="dialog-backdrop" @click.self="emit('close')">
    <section class="dialog dialog-series" data-testid="series-dialog">
      <header class="dialog-head">
        <h2>{{ editing ? '编辑整个系列' : '新建计划' }}</h2>
        <button type="button" class="dialog-close" @click="emit('close')">×</button>
      </header>

      <div class="dialog-body">
        <label class="field">
          <span>标题</span>
          <input v-model="draft.title" type="text" maxlength="200" data-testid="series-title" />
        </label>

        <label class="field">
          <span>备注</span>
          <textarea v-model="draft.notes" rows="2"></textarea>
        </label>

        <MeetingBlock :notes="draft.notes" :title="draft.title" />

        <label class="field">
          <span>项目</span>
          <select
            :value="draft.projectId"
            data-testid="series-project"
            @change="onProjectChange"
          >
            <option v-for="option in projectChoices" :key="option.value" :value="option.value">
              {{ option.label }}{{ option.archived ? '（已归档）' : '' }}
            </option>
          </select>
        </label>

        <div v-if="showNewProject" class="project-quick" data-testid="series-project-new">
          <input v-model="newProject.name" type="text" maxlength="60" placeholder="新项目名" />
          <input v-model="newProject.color" type="color" aria-label="项目颜色" />
          <button type="button" class="btn btn-compact" :disabled="creatingProject" @click="createProjectNow()">
            {{ creatingProject ? '创建中…' : '创建项目' }}
          </button>
          <button type="button" class="btn btn-ghost btn-compact" @click="showNewProject = false">取消</button>
          <p v-if="newProjectError" class="notice notice-error">{{ newProjectError }}</p>
        </div>

        <div class="field-row">
          <label class="field">
            <span>开始日期</span>
            <input v-model="draft.startDate" type="date" data-testid="series-start-date" />
          </label>
          <label v-if="!draft.allDay" class="field">
            <span>时间</span>
            <input v-model="draft.defaultTime" type="time" step="300" data-testid="series-time" />
          </label>
          <label v-if="!draft.allDay" class="field">
            <span>时长（分钟）</span>
            <input v-model.number="draft.durationMinutes" type="number" min="1" max="1440" step="5" />
          </label>
          <label class="field-check field-check-tail">
            <input v-model="draft.allDay" type="checkbox" data-testid="series-allday" />
            <span>全天</span>
          </label>
        </div>

        <fieldset class="field-group">
          <legend>重复</legend>
          <div class="preset-grid">
            <label v-for="preset in PRESET_OPTIONS" :key="preset.id" class="preset-option">
              <input v-model="draft.preset" type="radio" :value="preset.id" :data-preset="preset.id" />
              <span>{{ preset.label }}</span>
            </label>
          </div>

          <div v-if="showsInterval" class="field-row">
            <label class="field field-inline">
              <span>每</span>
              <input v-model.number="draft.interval" type="number" min="1" max="52" data-testid="series-interval" />
              <span>{{ draft.preset === 'daily' ? '天' : draft.preset === 'weekly' ? '周' : draft.preset === 'yearly' ? '年' : '月' }}</span>
            </label>
          </div>

          <div v-if="showsWeekdays" class="field-row weekday-row">
            <label v-for="day in WEEKDAYS" :key="day.code" class="weekday-option">
              <input
                type="checkbox"
                :checked="draft.byDay.includes(day.code)"
                :data-weekday="day.code"
                @change="toggleWeekday(day.code)"
              />
              <span>{{ day.label }}</span>
            </label>
          </div>

          <div v-if="showsMonthDay" class="field-row">
            <label class="field field-inline">
              <span>每月</span>
              <input v-model.number="draft.monthDay" type="number" min="1" max="31" data-testid="series-monthday" />
              <span>日</span>
            </label>
          </div>

          <div v-if="showsOrdinal" class="field-row">
            <label class="field field-inline">
              <span>每月</span>
              <select v-model.number="draft.ordinal" data-testid="series-ordinal">
                <option v-for="ordinal in ORDINALS" :key="ordinal.value" :value="ordinal.value">
                  {{ ordinal.label }}
                </option>
              </select>
              <select v-model="draft.byDay[0]" data-testid="series-ordinal-weekday">
                <option v-for="day in WEEKDAYS" :key="day.code" :value="day.code">{{ day.label }}</option>
              </select>
            </label>
          </div>
        </fieldset>

        <fieldset class="field-group">
          <legend>结束条件</legend>
          <div class="field-row">
            <label v-for="mode in END_MODES" :key="mode.id" class="preset-option">
              <input v-model="draft.end.mode" type="radio" :value="mode.id" :data-end-mode="mode.id" />
              <span>{{ mode.label }}</span>
            </label>
            <label v-if="draft.end.mode === 'until'" class="field">
              <span>结束日期</span>
              <input v-model="draft.end.until" type="date" data-testid="series-until" />
            </label>
            <label v-if="draft.end.mode === 'count'" class="field">
              <span>次数</span>
              <input v-model.number="draft.end.count" type="number" min="1" max="365" data-testid="series-count" />
            </label>
          </div>
        </fieldset>

        <div class="field-group">
          <p class="dialog-hint">项目：<code data-testid="series-project-label">{{ projectSummary }}</code></p>
          <p class="dialog-hint">RRULE：<code data-testid="series-rrule">{{ request.rrule || '（一次性，无 RRULE）' }}</code></p>
          <p class="dialog-hint">接下来 3 次：</p>
          <ul class="preview-list" data-testid="series-preview">
            <li v-for="slot in preview" :key="slot.date">{{ previewLabel(slot.date, draft.allDay, draft.defaultTime) }}</li>
            <li v-if="preview.length === 0" class="muted">（该规则没有落在未来的时间）</li>
          </ul>
        </div>

        <div v-if="confirmWarnings.length" class="confirm-box" data-testid="series-confirm">
          <p><strong>{{ confirmStage === 'backend' ? '已保存，但需要你确认：' : '规则变更会删除已有调整：' }}</strong></p>
          <ul>
            <li v-for="warning in confirmWarnings" :key="warning">{{ warning }}</li>
          </ul>
          <div class="dialog-foot">
            <button type="button" class="btn btn-danger" data-testid="series-confirm-yes" @click="acceptWarnings">
              确认
            </button>
            <button type="button" class="btn btn-ghost" data-testid="series-confirm-no" @click="dismissWarnings">
              取消
            </button>
          </div>
        </div>

        <p v-if="error" class="notice notice-error">{{ error }}</p>
      </div>

      <footer class="dialog-foot">
        <button type="button" class="btn" :disabled="saving" data-testid="series-save" @click="save">
          {{ saving ? '保存中…' : '保存' }}
        </button>
        <button type="button" class="btn btn-ghost" @click="emit('close')">取消</button>
        <button
          v-if="editing"
          type="button"
          class="btn btn-danger-outline"
          data-testid="series-delete"
          @click="emit('delete', props.series.id)"
        >
          删除整个系列
        </button>
      </footer>
    </section>
  </div>
</template>
