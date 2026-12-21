<script setup>
import { computed } from 'vue'

import MeetingBlock from './MeetingBlock.vue'
import { parseTencentMeeting, stripMeetingDetails } from '../lib/meetingModel.js'
import { formatTime, toDateKey } from '../lib/weekView.js'

// Read-only detail of an external (WeCom / iCloud) event.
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
  if (source === 'ics') return 'ICS 订阅'
  return source || '外部'
})

// A description like "#腾讯会议：299-294-644" is reduced to the meeting number
// and the password: everything else in the sentence is noise in this dialog.
const meeting = computed(() =>
  parseTencentMeeting(props.occurrence.notes, props.occurrence.location, props.occurrence.title),
)

// Once the meeting is extracted, the raw description only keeps what is left
// (agenda, preparation notes); meeting lines would be a second copy.
const bodyNotes = computed(() =>
  meeting.value.found ? stripMeetingDetails(props.occurrence.notes) : props.occurrence.notes,
)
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
        <dt v-if="bodyNotes">描述</dt>
        <dd v-if="bodyNotes">{{ bodyNotes }}</dd>
      </dl>

      <MeetingBlock
        :notes="occurrence.notes"
        :location="occurrence.location"
        :title="occurrence.title"
      />

      <p class="dialog-hint">外部日历只读：在手机或对应客户端里修改，OneLook 只负责显示。</p>
      <footer class="dialog-foot">
        <button type="button" class="btn btn-ghost" @click="emit('close')">关闭</button>
      </footer>
    </section>
  </div>
</template>
