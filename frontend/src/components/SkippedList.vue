<script setup>
import { computed } from 'vue'

import { SKIPPED_EMPTY_TEXT, SKIPPED_PANEL_TITLE, skippedRows } from '../lib/skippedModel.js'

// "已跳过" panel (PLAN 4.4).
//
// The week grid hides skipped occurrences, so this floating list is the only
// place where "恢复本次" is reachable. Rows are rendered from
// GetSkippedOccurrences (store.skipped), never from the week view.
const props = defineProps({
  items: { type: Array, default: () => [] },
  projects: { type: Array, default: () => [] },
  busyId: { type: String, default: '' },
})

const emit = defineEmits(['restore', 'close'])

const rows = computed(() => skippedRows(props.items, props.projects))

function restore(row) {
  if (props.busyId) return
  emit('restore', row.id)
}
</script>

<template>
  <div class="skipped-backdrop" data-testid="skipped-backdrop" @click="emit('close')"></div>
  <section class="skipped-panel" data-testid="skipped-panel">
    <header class="skipped-head">
      <h2>{{ SKIPPED_PANEL_TITLE }}</h2>
      <span class="skipped-count">{{ rows.length }}</span>
      <button type="button" class="dialog-close" data-testid="skipped-close" @click="emit('close')">×</button>
    </header>

    <ul v-if="rows.length" class="skipped-list">
      <li v-for="row in rows" :key="row.id" class="skipped-item" :data-skip-reason="row.reasonCode">
        <div class="skipped-main">
          <span class="skipped-title">{{ row.title }}</span>
          <span class="skipped-slot">{{ row.slotLabel }}</span>
        </div>
        <div class="skipped-meta">
          <span class="skipped-project" data-testid="skipped-project">{{ row.projectLabel }}</span>
          <span class="skipped-reason">{{ row.reasonLine }}</span>
          <button
            type="button"
            class="btn btn-ghost btn-compact"
            data-testid="skipped-restore"
            :disabled="busyId === row.id"
            @click="restore(row)"
          >
            {{ busyId === row.id ? '恢复中…' : row.restoreLabel }}
          </button>
        </div>
      </li>
    </ul>
    <p v-else class="skipped-empty" data-testid="skipped-empty">{{ SKIPPED_EMPTY_TEXT }}</p>
  </section>
</template>
