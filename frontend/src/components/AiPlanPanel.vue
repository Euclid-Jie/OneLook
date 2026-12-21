<script setup>
import { computed, nextTick, onMounted, ref } from 'vue'

import {
  AI_PANEL_TITLE,
  actionSummary,
  aiConfigured,
  validateAction,
} from '../lib/aiPlanModel.js'
import { usePlannerStore } from '../stores/planner.js'

// 对话新建日程：文字对话 → /chat/completions，多轮也能用。
//
// The panel is a proposal surface only: a reply that carries an `action` turns
// into a 「填入新建计划」 button, which emits the prefill to App.vue and opens
// SeriesDialog. Saving still happens there through CreateSeries (the same App
// method onelook-cli drives), so the LLM can never create a plan silently.
const emit = defineEmits(['prefill', 'close'])

const store = usePlannerStore()

const messages = ref([]) // { role: 'user' | 'assistant', text, action? }
const draft = ref('')
const busy = ref(false)
const error = ref('')
const scroller = ref(null)
const inputRef = ref(null)

const configured = computed(() => aiConfigured(store.settings))
const hasPlan = computed(() => messages.value.some((m) => m.role === 'assistant' && m.action))

function scrollToBottom() {
  nextTick(() => {
    if (scroller.value) scroller.value.scrollTop = scroller.value.scrollHeight
  })
}

// aiMessages keeps the conversation to the user/assistant turns the endpoint
// understands; the system prompt is added on the Go side.
function aiMessages() {
  return messages.value
    .filter((m) => m.text || m.action)
    .map((m) => ({
      role: m.role,
      content: m.role === 'assistant' ? assistantContent(m) : m.text,
    }))
}

function assistantContent(message) {
  if (message.text) return message.text
  if (message.action) return JSON.stringify({ reply: '', action: message.action })
  return ''
}

async function ask() {
  const text = String(draft.value || '').trim()
  if (!text || busy.value) return
  error.value = ''
  messages.value.push({ role: 'user', text })
  draft.value = ''
  scrollToBottom()
  busy.value = true
  try {
    const reply = await store.aiPlanConversation(aiMessages())
    const plan = reply && typeof reply === 'object' ? reply : { reply: String(reply || '') }
    messages.value.push({
      role: 'assistant',
      text: String(plan.reply || ''),
      action: plan.action || null,
    })
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = false
    scrollToBottom()
    focusInput()
  }
}

function focusInput() {
  nextTick(() => {
    if (inputRef.value && typeof inputRef.value.focus === 'function') inputRef.value.focus()
  })
}

// -------------------------------------------------------------------- accept
function useAction(message) {
  error.value = ''
  const check = validateAction(message.action)
  if (!check.ok) {
    error.value = check.error
    return
  }
  emit('prefill', check.prefill)
}

function actionLine(action) {
  const check = validateAction(action)
  if (!check.ok) return check.error
  return check.summary
}

function actionOk(action) {
  return validateAction(action).ok
}

function clearConversation() {
  if (busy.value) return
  messages.value = []
  error.value = ''
}

function onKeydown(event) {
  // Enter sends, Shift+Enter inserts a newline (IME composition must not send).
  if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) {
    event.preventDefault()
    ask()
  }
}

onMounted(() => {
  focusInput()
})
</script>

<template>
  <div class="dialog-backdrop" @click.self="emit('close')">
    <section class="dialog ai-panel" data-testid="ai-panel">
      <header class="dialog-head">
        <h2>{{ AI_PANEL_TITLE }}</h2>
        <button type="button" class="dialog-close" data-testid="ai-close" @click="emit('close')">×</button>
      </header>

      <div class="dialog-body">
        <p v-if="!configured" class="notice notice-warn" data-testid="ai-unconfigured">
          还没配置 AI 接口：先在「设置 → AI」里填接口地址和模型 ID（API Key 按需）。
        </p>

        <div ref="scroller" class="ai-log" data-testid="ai-log">
          <p v-if="!messages.length" class="dialog-hint">
            打一句，例如「明天下午三点和大岩投资开会，一小时，4203 会议室」；也可以直接粘贴一整段会议通知。
            AI 只会给出日程建议，确认后才会打开「新建计划」，保存仍走正常的创建流程。
          </p>
          <div v-for="(message, index) in messages" :key="index" class="ai-turn" :class="`is-${message.role}`">
            <div class="ai-bubble">
              <span class="ai-role">{{ message.role === 'user' ? '你' : 'AI' }}</span>
              <span class="ai-text">{{ message.text }}</span>
            </div>
            <div v-if="message.action" class="ai-action" data-testid="ai-action">
              <template v-if="actionOk(message.action)">
                <span class="ai-action-line">{{ actionLine(message.action) }}</span>
                <button
                  type="button"
                  class="btn btn-compact"
                  data-testid="ai-accept"
                  :disabled="busy"
                  @click="useAction(message)"
                >
                  填入新建计划
                </button>
              </template>
              <span v-else class="ai-action-line is-bad">{{ actionLine(message.action) }}</span>
            </div>
          </div>
        </div>

        <p v-if="busy" class="ai-status" data-testid="ai-status">正在思考…</p>
        <p v-if="error" class="notice notice-error" data-testid="ai-error">{{ error }}</p>

        <div class="ai-compose">
          <textarea
            ref="inputRef"
            v-model="draft"
            class="ai-input"
            rows="2"
            data-testid="ai-input"
            placeholder="输入想新建的日程，Enter 发送，Shift+Enter 换行"
            @keydown="onKeydown"
          ></textarea>
          <button
            type="button"
            class="btn"
            data-testid="ai-send"
            :disabled="!draft.trim() || busy"
            @click="ask()"
          >
            {{ busy ? '思考中…' : '发送' }}
          </button>
        </div>
      </div>

      <footer class="dialog-foot">
        <button
          type="button"
          class="btn btn-ghost"
          data-testid="ai-clear"
          :disabled="!messages.length || busy"
          @click="clearConversation()"
        >
          清空对话
        </button>
        <span v-if="hasPlan" class="ai-foot-hint">点「填入新建计划」打开编辑框，确认后保存</span>
        <button type="button" class="btn btn-ghost" @click="emit('close')">关闭</button>
      </footer>
    </section>
  </div>
</template>
