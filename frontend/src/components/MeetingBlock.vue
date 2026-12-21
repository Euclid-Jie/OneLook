<script setup>
import { computed, ref } from 'vue'

import { parseTencentMeeting } from '../lib/meetingModel.js'
import { usePlannerStore } from '../stores/planner.js'

// 腾讯会议卡片：外部只读事件的详情弹窗、本地计划的「编辑整个系列 / 编辑本次」共用。
//
// 本地计划从剪贴板或对话新建后，会议号/密码/邀请链接都躺在备注里；
// 解析与一键入会走和外部事件完全相同的 parseTencentMeeting + OpenMeetingURL。
const props = defineProps({
  notes: { type: String, default: '' },
  title: { type: String, default: '' },
  location: { type: String, default: '' },
})

const store = usePlannerStore()

const meeting = computed(() => parseTencentMeeting(props.notes, props.location, props.title))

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
</template>
