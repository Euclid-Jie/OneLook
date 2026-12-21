<script setup>
import { computed, reactive, ref, watch } from 'vue'

import {
  SYNC_INTERVAL_RANGE,
  READ_WINDOW_RANGE,
  THEMES,
  WINDOW_DAYS_RANGE,
  passwordPlaceholder,
  testResultLine,
  toForm,
  toPayload,
  toggleRead,
  writeCandidates,
} from '../lib/settingsModel.js'
import {
  emptySubscription,
  pickerCalendars,
  subscriptionsOf,
  subscriptionLabel,
  subscriptionState,
  validateSubscription,
} from '../lib/icsModel.js'
import { usePlannerStore } from '../stores/planner.js'

const emit = defineEmits(['close', 'saved'])

const store = usePlannerStore()
const form = reactive(toForm(store.settings))
const error = ref('')
const notice = ref('')
const busy = ref('')
const testResult = ref(null)
const testSource = ref('icloud')

watch(
  () => store.settings,
  (settings) => {
    Object.assign(form, toForm(settings))
  },
)

const calendars = computed(() => store.calendars || [])
// The registry holds both worlds: the CalDAV calendars the "日历" fieldset lists
// and the subscribed feeds, which get their own list (one feed, one row).
const cloudCalendars = computed(() => pickerCalendars(calendars.value))
const subscriptions = computed(() => subscriptionsOf(calendars.value))
const writeOptions = computed(() => writeCandidates(calendars.value))
const payload = computed(() => toPayload(form))

async function reload() {
  await Promise.all([store.loadCalendars(), store.loadSettings()])
}

async function loadCalendars(source) {
  error.value = ''
  notice.value = ''
  busy.value = source
  try {
    await store.discoverCalendars(source)
    notice.value = `已加载 ${store.calendars.length} 个日历`
    const settings = await store.loadSettings()
    Object.assign(form, toForm(settings))
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = ''
  }
}

async function runTest(source) {
  error.value = ''
  testResult.value = null
  busy.value = `test-${source}`
  try {
    testResult.value = await store.testConnection(source)
    testSource.value = source
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = ''
  }
}

function toggle(calendarID) {
  form.readCalendarIds = toggleRead(form.readCalendarIds, calendarID)
}

// setCalendarColor is the manual colour of one calendar: the server value is
// often missing (WeCom never sends one, iCloud's needs the Apple namespace), so
// the picker always wins until it is cleared with the 自动 button.
const colorBusy = ref('')

async function setCalendarColor(calendar, color) {
  if (!calendar || !calendar.id) return
  error.value = ''
  colorBusy.value = calendar.id
  try {
    await store.setCalendarColor(calendar.id, color)
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    colorBusy.value = ''
  }
}

async function save() {
  error.value = ''
  notice.value = ''
  busy.value = 'save'
  try {
    // An empty password field means "keep the stored one": toPayload omits it.
    await store.saveSettings(payload.value)
    notice.value = '设置已保存'
    emit('saved')
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = ''
  }
}

// ------------------------------------------------------------------ 订阅 ICS

const sub = reactive(emptySubscription())
const subscriptionTest = ref(null) // { label, result }

// addSubscription registers the feed, ticks it as a read calendar and refreshes
// the week: a subscription that only appears after the next round would look
// broken.
async function addSubscription() {
  error.value = ''
  notice.value = ''
  subscriptionTest.value = null
  const check = validateSubscription(sub)
  if (!check.ok) {
    error.value = check.error
    return
  }
  busy.value = 'ics-add'
  try {
    await store.addICSSubscription(check.request)
    Object.assign(sub, emptySubscription())
    const settings = await store.loadSettings()
    Object.assign(form, toForm(settings))
    notice.value = '已添加订阅，正在同步'
    // The feed is cached by a sync round; trigger one so the week view fills in
    // without waiting for the timer, then reload the registry so the row badge
    // shows the result of that round.
    await store.triggerSync()
    await store.loadCalendars()
    notice.value = '订阅已添加'
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = ''
  }
}

async function testSubscription(url) {
  error.value = ''
  subscriptionTest.value = null
  const target = trim(url)
  if (!target) {
    error.value = '请填写订阅地址'
    return
  }
  busy.value = 'ics-test'
  try {
    const result = await store.testICSFeed(target)
    subscriptionTest.value = { label: target, result }
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = ''
  }
}

async function removeSubscription(calendar) {
  if (!calendar || !calendar.id) return
  error.value = ''
  notice.value = ''
  busy.value = `ics-del-${calendar.id}`
  try {
    await store.deleteCalendar(calendar.id)
    const settings = await store.loadSettings()
    Object.assign(form, toForm(settings))
    notice.value = '订阅已删除'
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = ''
  }
}

function trim(value) {
  return String(value ?? '').trim()
}

defineExpose({ reload })
void reload
</script>

<template>
  <div class="dialog-backdrop" @click.self="emit('close')">
    <section class="dialog dialog-settings" data-testid="settings-dialog">
      <header class="dialog-head">
        <h2>设置</h2>
        <button type="button" class="dialog-close" @click="emit('close')">×</button>
      </header>

      <div class="dialog-body">
        <fieldset class="field-group">
          <legend>企业微信（只读日历）</legend>
          <label class="field">
            <span>CalDAV 地址</span>
            <input v-model="form.wecomUrl" type="url" placeholder="https://caldav.wecom.example/" />
          </label>
          <div class="field-row">
            <label class="field">
              <span>用户名</span>
              <input v-model="form.wecomUsername" type="text" autocomplete="username" />
            </label>
            <label class="field">
              <span>密码</span>
              <input
                v-model="form.wecomPassword"
                type="password"
                autocomplete="new-password"
                :placeholder="passwordPlaceholder(form.wecomPasswordStored)"
                data-testid="wecom-password"
              />
            </label>
          </div>
          <p class="dialog-hint">密码只写入 Windows 凭据（DPAPI），不会回显，也不进数据库与日志。</p>
          <button type="button" class="btn btn-ghost" :disabled="busy !== ''" @click="runTest('wecom')">测试连接</button>
        </fieldset>

        <fieldset class="field-group">
          <legend>iCloud（写日历 / 只读日历）</legend>
          <label class="field">
            <span>CalDAV 地址</span>
            <input v-model="form.icloudUrl" type="url" placeholder="https://caldav.icloud.com/" />
          </label>
          <div class="field-row">
            <label class="field">
              <span>用户名</span>
              <input v-model="form.icloudUsername" type="text" autocomplete="username" />
            </label>
            <label class="field">
              <span>App 专用密码</span>
              <input
                v-model="form.icloudPassword"
                type="password"
                autocomplete="new-password"
                :placeholder="passwordPlaceholder(form.icloudPasswordStored)"
                data-testid="icloud-password"
              />
            </label>
          </div>
          <button type="button" class="btn btn-ghost" :disabled="busy !== ''" @click="runTest('icloud')">测试连接</button>
        </fieldset>

        <fieldset class="field-group">
          <legend>日历</legend>
          <div class="field-row">
            <button type="button" class="btn btn-ghost" :disabled="busy !== ''" @click="loadCalendars('wecom')">
              加载企业微信日历
            </button>
            <button type="button" class="btn btn-ghost" :disabled="busy !== ''" @click="loadCalendars('icloud')">
              加载 iCloud 日历
            </button>
          </div>

          <ul v-if="cloudCalendars.length" class="calendar-picker" data-testid="calendar-picker">
            <li v-for="cal in cloudCalendars" :key="cal.id">
              <label class="field-check">
                <input
                  type="checkbox"
                  :checked="form.readCalendarIds.includes(cal.id)"
                  :data-calendar-read="cal.id"
                  @change="toggle(cal.id)"
                />
                <span class="swatch" :style="{ background: cal.color || '#8a94a6' }"></span>
                <span class="calendar-picker-name">{{ cal.displayName || cal.url }}</span>
                <span class="badge">{{ cal.source }}</span>
              </label>
              <input
                type="color"
                :value="cal.colorOverride || cal.color || '#8a94a6'"
                :disabled="colorBusy === cal.id"
                :title="`自定义「${cal.displayName || cal.url}」的颜色`"
                :aria-label="`${cal.displayName || cal.url} 颜色`"
                :data-calendar-color="cal.id"
                @change="setCalendarColor(cal, $event.target.value)"
              />
              <button
                v-if="cal.colorOverride"
                type="button"
                class="btn btn-ghost btn-compact"
                :data-calendar-color-reset="cal.id"
                title="清除自定义颜色，跟随服务器"
                @click="setCalendarColor(cal, '')"
              >
                自动
              </button>
            </li>
          </ul>
          <p v-if="cloudCalendars.length" class="dialog-hint">
            服务器没有给出颜色时可以在这里手动指定，手动颜色优先于服务器色；点「自动」回到服务器颜色。
          </p>
          <p v-else class="dialog-hint">还没有 CalDAV 日历 — 先填凭据，再点“加载日历”；只想订一个公开的 .ics 链接，用下面那节。</p>

          <label class="field">
            <span>写日历（Sp Sync，最多一个）</span>
            <select v-model="form.writeCalendarId" data-testid="write-calendar">
              <option value="">（不写入 iCloud）</option>
              <option v-for="cal in writeOptions" :key="cal.id" :value="cal.id">
                {{ cal.displayName || cal.url }}
              </option>
            </select>
          </label>
        </fieldset>

        <fieldset class="field-group">
          <legend>订阅 ICS（只读）</legend>
          <div class="field-row">
            <label class="field field-wide">
              <span>订阅地址</span>
              <input
                v-model="sub.url"
                type="url"
                placeholder="https://example.com/calendar.ics"
                data-testid="ics-url"
              />
            </label>
            <label class="field">
              <span>名称</span>
              <input v-model="sub.name" type="text" placeholder="留空用域名" data-testid="ics-name" />
            </label>
            <label class="field field-inline">
              <span>颜色</span>
              <input v-model="sub.color" type="color" data-testid="ics-color" />
            </label>
          </div>
          <div class="field-row">
            <button
              type="button"
              class="btn btn-ghost"
              :disabled="busy !== ''"
              data-testid="ics-add"
              @click="addSubscription"
            >
              添加订阅
            </button>
            <button
              type="button"
              class="btn btn-ghost"
              :disabled="busy !== ''"
              data-testid="ics-test"
              @click="testSubscription(sub.url)"
            >
              测试订阅
            </button>
          </div>
          <p class="dialog-hint">
            订阅只读：OneLook 只 GET 这个地址，从不写回，也不参与 iCloud 移动端的推送。
            订阅地址本身往往就是凭据（链接里的 token），它会保存在本地数据库与导出文件里，请只使用只读的订阅链接。
          </p>

          <ul v-if="subscriptions.length" class="calendar-picker" data-testid="subscription-picker">
            <li v-for="cal in subscriptions" :key="cal.id" :data-subscription-row="cal.id">
              <label class="field-check">
                <input
                  type="checkbox"
                  :checked="form.readCalendarIds.includes(cal.id)"
                  :data-subscription-read="cal.id"
                  @change="toggle(cal.id)"
                />
                <span class="swatch" :style="{ background: cal.color || '#8a94a6' }"></span>
                <span class="calendar-picker-name" :title="cal.url">{{ subscriptionLabel(cal) }}</span>
                <span
                  class="badge"
                  :class="{ 'badge-error': subscriptionState(cal).error }"
                  :title="subscriptionState(cal).detail"
                  :data-subscription-state="cal.id"
                >
                  {{ subscriptionState(cal).text }}
                </span>
              </label>
              <input
                type="color"
                :value="cal.colorOverride || cal.color || '#8a94a6'"
                :disabled="colorBusy === cal.id"
                :title="`自定义「${subscriptionLabel(cal)}」的颜色`"
                :aria-label="`${subscriptionLabel(cal)} 颜色`"
                :data-subscription-color="cal.id"
                @change="setCalendarColor(cal, $event.target.value)"
              />
              <button
                v-if="cal.colorOverride"
                type="button"
                class="btn btn-ghost btn-compact"
                :data-subscription-color-reset="cal.id"
                title="使用调色板默认色"
                @click="setCalendarColor(cal, '')"
              >
                自动
              </button>
              <button
                type="button"
                class="btn btn-ghost btn-compact"
                :disabled="busy !== ''"
                :data-subscription-test="cal.id"
                @click="testSubscription(cal.url)"
              >
                测试
              </button>
              <button
                type="button"
                class="btn btn-ghost btn-compact"
                :disabled="busy !== ''"
                :data-subscription-delete="cal.id"
                @click="removeSubscription(cal)"
              >
                删除
              </button>
            </li>
          </ul>
          <p v-else class="dialog-hint">还没有订阅。粘贴一个 .ics 链接再点“添加订阅”。</p>
          <p class="dialog-hint">
            取消勾选会停止刷新这个订阅，缓存也随之隐藏；删除会连同缓存一起清除（订阅没有远端可写，不会影响别人）。
          </p>
        </fieldset>

        <fieldset class="field-group">
          <legend>同步</legend>
          <div class="field-row">
            <label class="field field-inline">
              <span>同步间隔</span>
              <input
                v-model.number="form.syncIntervalMinutes"
                type="number"
                :min="SYNC_INTERVAL_RANGE.min"
                :max="SYNC_INTERVAL_RANGE.max"
              />
              <span>分钟</span>
            </label>
            <label class="field field-inline">
              <span>读取窗口</span>
              <input
                v-model.number="form.readWindowWeeks"
                type="number"
                :min="READ_WINDOW_RANGE.min"
                :max="READ_WINDOW_RANGE.max"
              />
              <span>周</span>
            </label>
            <label class="field field-inline">
              <span>物化窗口</span>
              <input
                v-model.number="form.windowDays"
                type="number"
                :min="WINDOW_DAYS_RANGE.min"
                :max="WINDOW_DAYS_RANGE.max"
                data-testid="window-days"
              />
              <span>天</span>
            </label>
          </div>
          <div class="field-row">
            <label class="field-check">
              <input v-model="form.launchAtStartup" type="checkbox" />
              <span>开机启动</span>
            </label>
            <label class="field">
              <span>主题</span>
              <select v-model="form.theme">
                <option v-for="theme in THEMES" :key="theme.id" :value="theme.id">{{ theme.label }}</option>
              </select>
            </label>
          </div>
        </fieldset>

        <fieldset class="field-group" data-testid="ai-settings">
          <legend>AI 对话新建（OpenAI 兼容接口）</legend>
          <label class="field">
            <span>接口地址</span>
            <input
              v-model="form.aiBaseUrl"
              type="url"
              placeholder="https://api.deepseek.com/v1"
              data-testid="ai-base-url"
            />
          </label>
          <div class="field-row">
            <label class="field">
              <span>对话模型 ID</span>
              <input v-model="form.aiModel" type="text" placeholder="deepseek-flash" data-testid="ai-model" />
            </label>
          </div>
          <label class="field">
            <span>API Key</span>
            <input
              v-model="form.aiApiKey"
              type="password"
              autocomplete="new-password"
              :placeholder="passwordPlaceholder(form.aiKeyStored)"
              data-testid="ai-api-key"
            />
          </label>
          <p class="dialog-hint">
            走 OpenAI 兼容的 <code>/chat/completions</code>（在接口地址后自动补上）。
            API Key 只写进 Windows 凭据（DPAPI），不回显、不进数据库与日志；接口地址限 https，明文 http 只允许回环。
            AI 只会给出日程建议，打开「新建计划」确认后才保存。
          </p>
        </fieldset>

        <p v-if="testResult" class="notice" data-testid="test-result">
          {{ testSource === 'wecom' ? '企业微信' : 'iCloud' }}：{{ testResultLine(testResult) }}
        </p>
        <p v-if="subscriptionTest" class="notice" data-testid="ics-test-result" :title="subscriptionTest.label">
          订阅{{ subscriptionTest.result.ok ? '可用' : '不可用' }}：{{ subscriptionTest.result.message }}
        </p>
        <p v-if="notice" class="notice">{{ notice }}</p>
        <p v-if="error" class="notice notice-error">{{ error }}</p>
      </div>

      <footer class="dialog-foot">
        <button type="button" class="btn" :disabled="busy !== ''" data-testid="settings-save" @click="save">保存</button>
        <button type="button" class="btn btn-ghost" @click="emit('close')">关闭</button>
      </footer>
    </section>
  </div>
</template>
