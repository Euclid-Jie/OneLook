<script setup>
import { computed, reactive, watch } from 'vue'

import MeetingBlock from './MeetingBlock.vue'
import { formatTime, toDateKey } from '../lib/weekView.js'

// "编辑本次": move / resize / all-day one occurrence.
const props = defineProps({
  occurrence: { type: Object, required: true },
})

const emit = defineEmits(['save', 'reset', 'skip', 'restore', 'close'])

const form = reactive({ allDay: false, date: '', time: '09:00', durationMinutes: 30 })

watch(
  () => props.occurrence,
  (occ) => {
    if (!occ) return
    form.allDay = Boolean(occ.allDay)
    form.date = toDateKey(occ.startMs)
    form.time = formatTime(occ.startMs)
    form.durationMinutes = Math.max(1, Math.round((occ.endMs - occ.startMs) / 60000)) || 30
  },
  { immediate: true },
)

const skipped = computed(() => props.occurrence.status === 'skipped')
const overridden = computed(() => props.occurrence.status === 'overridden')

const payload = computed(() => {
  if (form.allDay) {
    const start = new Date(`${form.date}T00:00:00`)
    return { startMs: start.getTime(), endMs: start.getTime() + 24 * 60 * 60 * 1000, allDay: true }
  }
  const start = new Date(`${form.date}T${form.time}:00`)
  const duration = Math.max(1, Number(form.durationMinutes) || 30)
  return { startMs: start.getTime(), endMs: start.getTime() + duration * 60 * 1000, allDay: false }
})

const valid = computed(() => Boolean(form.date) && (form.allDay || /^\d{2}:\d{2}$/.test(form.time)))

function save() {
  if (!valid.value) return
  emit('save', payload.value)
}
</script>

<template>
  <div class="dialog-backdrop" @click.self="emit('close')">
    <section class="dialog dialog-small" data-testid="occurrence-dialog">
      <header class="dialog-head">
        <h2>编辑本次</h2>
        <button type="button" class="dialog-close" @click="emit('close')">×</button>
      </header>

      <p class="dialog-hint">
        {{ occurrence.title }} · 只改这一次（系列默认时间不受影响）
        <span v-if="overridden" class="badge">已移动</span>
        <span v-if="skipped" class="badge">已跳过</span>
      </p>

      <div class="field-row">
        <label class="field-check">
          <input v-model="form.allDay" type="checkbox" />
          <span>全天</span>
        </label>
      </div>

      <div class="field-row">
        <label class="field">
          <span>日期</span>
          <input v-model="form.date" type="date" data-testid="occurrence-date" />
        </label>
        <label v-if="!form.allDay" class="field">
          <span>开始时间</span>
          <input v-model="form.time" type="time" step="300" data-testid="occurrence-time" />
        </label>
        <label v-if="!form.allDay" class="field">
          <span>时长（分钟）</span>
          <input v-model.number="form.durationMinutes" type="number" min="1" max="1440" step="5" />
        </label>
      </div>

      <p v-if="occurrence.defaultStartMs" class="dialog-hint">
        系列默认：{{ toDateKey(occurrence.defaultStartMs) }} {{ occurrence.allDay ? '全天' : formatTime(occurrence.defaultStartMs) }}
      </p>

      <MeetingBlock
        :notes="occurrence.notes"
        :location="occurrence.location"
        :title="occurrence.title"
      />

      <footer class="dialog-foot">
        <button type="button" class="btn" :disabled="!valid" @click="save">保存</button>
        <button type="button" class="btn btn-ghost" :disabled="!overridden" @click="emit('reset')">恢复默认</button>
        <button v-if="!skipped" type="button" class="btn btn-ghost" @click="emit('skip')">跳过本次</button>
        <button v-else type="button" class="btn btn-ghost" @click="emit('restore')">恢复本次</button>
        <button type="button" class="btn btn-ghost" @click="emit('close')">取消</button>
      </footer>
    </section>
  </div>
</template>
