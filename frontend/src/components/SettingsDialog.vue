<script setup>
import { computed, reactive, ref, watch } from 'vue'

import {
  SYNC_INTERVAL_RANGE,
  READ_WINDOW_RANGE,
  SP_IMPORT_ACTION_LABEL,
  SP_IMPORT_CONFIRM_TEXT,
  SP_IMPORT_RULES,
  THEMES,
  WINDOW_DAYS_RANGE,
  passwordPlaceholder,
  spImportSummary,
  testResultLine,
  toForm,
  toPayload,
  toggleRead,
  writeCandidates,
} from '../lib/settingsModel.js'
import { usePlannerStore } from '../stores/planner.js'

const emit = defineEmits(['close', 'saved'])

const store = usePlannerStore()
const form = reactive(toForm(store.settings))
const error = ref('')
const notice = ref('')
const busy = ref('')
const testResult = ref(null)
const testSource = ref('icloud')

// SP import: the button only opens the second confirmation; ImportSPRules runs
// after "确认导入". spResult keeps the last created/skipped answer on screen.
const spConfirm = ref(false)
const spResult = ref(null)
const spBusy = computed(() => busy.value === 'sp-import')

watch(
  () => store.settings,
  (settings) => {
    Object.assign(form, toForm(settings))
  },
)

const calendars = computed(() => store.calendars || [])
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

// runImport is only reachable from the confirmation box (二次确认).
async function runImport() {
  error.value = ''
  spResult.value = null
  busy.value = 'sp-import'
  try {
    const result = await store.importSPRules()
    spResult.value = result
    spConfirm.value = false
  } catch (err) {
    error.value = err.message || String(err)
  } finally {
    busy.value = ''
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

          <ul v-if="calendars.length" class="calendar-picker" data-testid="calendar-picker">
            <li v-for="cal in calendars" :key="cal.id">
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
          <p v-if="calendars.length" class="dialog-hint">
            服务器没有给出颜色时可以在这里手动指定，手动颜色优先于服务器色；点「自动」回到服务器颜色。
          </p>
          <p v-else class="dialog-hint">还没有登记的日历 — 先填凭据，再点“加载日历”。</p>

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

        <fieldset class="field-group">
          <legend>SP 迁移（固定 3 条规则）</legend>
          <p class="dialog-hint">{{ SP_IMPORT_CONFIRM_TEXT }}</p>
          <div v-if="!spConfirm" class="field-row">
            <button
              type="button"
              class="btn btn-ghost btn-compact"
              data-testid="sp-import"
              :disabled="busy !== ''"
              @click="spConfirm = true"
            >
              {{ SP_IMPORT_ACTION_LABEL }}
            </button>
          </div>
          <div v-else class="confirm-box" data-testid="sp-import-confirm">
            <p><strong>确认导入？</strong></p>
            <p>{{ SP_IMPORT_CONFIRM_TEXT }}</p>
            <ul>
              <li v-for="rule in SP_IMPORT_RULES" :key="rule.title">{{ rule.title }} — {{ rule.cadence }}</li>
            </ul>
            <div class="field-row">
              <button
                type="button"
                class="btn btn-compact"
                data-testid="sp-import-ok"
                :disabled="spBusy"
                @click="runImport()"
              >
                {{ spBusy ? '导入中…' : '确认导入' }}
              </button>
              <button
                type="button"
                class="btn btn-ghost btn-compact"
                data-testid="sp-import-cancel"
                :disabled="spBusy"
                @click="spConfirm = false"
              >
                取消
              </button>
            </div>
          </div>
          <p v-if="spResult" class="notice" data-testid="sp-import-result">{{ spImportSummary(spResult) }}</p>
        </fieldset>

        <p v-if="testResult" class="notice" data-testid="test-result">
          {{ testSource === 'wecom' ? '企业微信' : 'iCloud' }}：{{ testResultLine(testResult) }}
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
