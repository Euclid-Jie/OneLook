<script setup>
import { computed } from 'vue'

import { formatTime, toDateKey } from '../lib/weekView.js'

// Read-only detail of an external (WeCom / iCloud) event (PLAN 8.1).
const props = defineProps({
  occurrence: { type: Object, required: true },
})

const emit = defineEmits(['close'])

const when = computed(() => {
  const occ = props.occurrence
  const day = toDateKey(occ.startMs)
  if (occ.allDay) return `${day}（全天）`
  return `${day} ${formatTime(occ.startMs)} – ${formatTime(occ.endMs)}`
})

const sourceLabel = computed(() => {
  const source = props.occurrence.source
  if (source === 'wecom') return '企业微信'
  if (source === 'icloud') return 'iCloud'
  return source || '外部'
})
</script>

<template>
  <div class="dialog-backdrop" @click.self="emit('close')">
    <section class="dialog dialog-small" data-testid="detail-dialog">
      <header class="dialog-head">
        <h2>{{ occurrence.title }}</h2>
        <button type="button" class="dialog-close" @click="emit('close')">×</button>
      </header>
      <dl class="detail-list">
        <dt>来源</dt>
        <dd>{{ sourceLabel }}<span class="badge">只读</span></dd>
        <dt>时间</dt>
        <dd>{{ when }}</dd>
        <dt v-if="occurrence.location">地址</dt>
        <dd v-if="occurrence.location">{{ occurrence.location }}</dd>
        <dt v-if="occurrence.notes">描述</dt>
        <dd v-if="occurrence.notes">{{ occurrence.notes }}</dd>
      </dl>
      <p class="dialog-hint">外部日历只读：在手机或对应客户端里修改，OneLook 只负责显示。</p>
      <footer class="dialog-foot">
        <button type="button" class="btn btn-ghost" @click="emit('close')">关闭</button>
      </footer>
    </section>
  </div>
</template>
