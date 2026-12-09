<script setup>
import { computed, ref } from 'vue'

import { parseTencentMeeting, stripMeetingDetails } from '../lib/meetingModel.js'
import { formatTime, toDateKey } from '../lib/weekView.js'
import { usePlannerStore } from '../stores/planner.js'

// Read-only detail of an external (WeCom / iCloud) event.
const props = defineProps({
  occurrence: { type: Object, required: true },
})

const emit = defineEmits(['close'])

const store = usePlannerStore()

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

const copied = ref('')
const joinBusy = ref(false)
const joinError = ref('')

function legacyCopy(value) {
  const field = document.createElement('textarea')
  field.value = value
  field.setAttribute('readonly', '')
  field.style.position = 'fixed'
  field.style.opacity = '0'
  document.body.appendChild(field)
  field.select()
  document.execCommand('copy')
  document.body.removeChild(field)
}

async function copyValue(value, key) {
  if (!value) return
  try {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
      await navigator.clipboard.writeText(value)
    } else {
      legacyCopy(value)
    }
  } catch {
    legacyCopy(value)
  }
  copied.value = key
  setTimeout(() => {
    if (copied.value === key) copied.value = ''
  }, 1500)
}

async function join() {
  joinError.value = ''
  if (!meeting.value.joinURL) return
  joinBusy.value = true
  try {
    await store.joinMeeting(meeting.value.joinURL)
  } catch (err) {
    joinError.value = err.message || String(err)
  } finally {
    joinBusy.value = false
  }
}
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

      <section v-if="meeting.found" class="meeting" data-testid="meeting-block">
        <header class="meeting-head">
          <span class="meeting-brand">腾讯会议</span>
          <span class="meeting-hint">{{ meeting.code ? '本机客户端一键入会' : '浏览器打开邀请链接' }}</span>
        </header>
        <dl class="meeting-fields">
          <template v-if="meeting.code">
            <dt>会议号</dt>
            <dd>
              <code class="meeting-value">{{ meeting.codeLabel }}</code>
              <button type="button" class="meeting-copy" @click="copyValue(meeting.code, 'code')">
                {{ copied === 'code' ? '已复制' : '复制' }}
              </button>
            </dd>
          </template>
          <template v-if="meeting.password">
            <dt>密码</dt>
            <dd>
              <code class="meeting-value">{{ meeting.password }}</code>
              <button type="button" class="meeting-copy" @click="copyValue(meeting.password, 'password')">
                {{ copied === 'password' ? '已复制' : '复制' }}
              </button>
            </dd>
          </template>
        </dl>
        <div class="meeting-foot">
          <button
            type="button"
            class="btn btn-compact"
            data-testid="meeting-join"
            :disabled="joinBusy"
            @click="join()"
          >
            {{ joinBusy ? '启动中…' : '加入会议' }}
          </button>
        </div>
        <p v-if="joinError" class="notice notice-error" data-testid="meeting-error">{{ joinError }}</p>
      </section>

      <p class="dialog-hint">外部日历只读：在手机或对应客户端里修改，OneLook 只负责显示。</p>
      <footer class="dialog-foot">
        <button type="button" class="btn btn-ghost" @click="emit('close')">关闭</button>
      </footer>
    </section>
  </div>
</template>
