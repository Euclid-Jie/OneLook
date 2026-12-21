// The 对话新建 entry point (chat proposal → 新建计划 prefill).
//
// It only produces a prefill for the 新建计划 dialog; nothing is created without
// the user saving through CreateSeries. These tests pin the pure translation
// and the UI wiring.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import {
  actionSummary,
  aiConfigured,
  clampDuration,
  validateAction,
} from '../src/lib/aiPlanModel.js'
import { emptyDraft, draftToRequest } from '../src/lib/seriesModel.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')
const repo = (...parts) => readFileSync(join(here, '..', '..', ...parts), 'utf8')

test('an empty prefill opens the same draft the dialog always had', () => {
  const draft = emptyDraft()
  assert.equal(draft.title, '')
  assert.equal(draft.notes, '')
  assert.equal(draft.preset, 'none')
  assert.equal(draft.allDay, false)
})

test('emptyDraft applies a prefill rrule instead of dropping it', () => {
  const draft = emptyDraft({
    title: '周会',
    startDate: '2026-12-22',
    defaultTime: '10:00',
    durationMinutes: 45,
    rrule: 'FREQ=WEEKLY;INTERVAL=1;BYDAY=TU',
  })
  assert.equal(draft.preset, 'weekly')
  assert.deepEqual(draft.byDay, ['TU'])
  const request = draftToRequest(draft)
  assert.equal(request.rrule, 'FREQ=WEEKLY;INTERVAL=1;BYDAY=TU')
  assert.equal(request.startDate, '2026-12-22')
  assert.equal(request.defaultTime, '10:00')
})

test('validateAction mirrors the backend buildSeries validation', () => {
  const good = validateAction({
    title: '评审会',
    startDate: '2026-12-22',
    defaultTime: '15:00',
    durationMinutes: 90,
    allDay: false,
    rrule: '',
    notes: '4203',
  })
  assert.equal(good.ok, true)
  assert.equal(good.prefill.title, '评审会')
  assert.equal(good.prefill.notes, '4203')
  assert.deepEqual(
    {
      title: good.prefill.title,
      startDate: good.prefill.startDate,
      defaultTime: good.prefill.defaultTime,
      durationMinutes: good.prefill.durationMinutes,
      allDay: good.prefill.allDay,
      rrule: good.prefill.rrule,
    },
    {
      title: '评审会',
      startDate: '2026-12-22',
      defaultTime: '15:00',
      durationMinutes: 90,
      allDay: false,
      rrule: '',
    },
  )
  assert.match(good.summary, /评审会 · 2026-12-22 15:00 · 90 分钟 · 一次性/)

  // A retained rrule is normalised to upper case.
  const recurring = validateAction({ ...good.prefill, rrule: ' freq=weekly;byday=mo ' })
  assert.equal(recurring.prefill.rrule, 'FREQ=WEEKLY;BYDAY=MO')
  assert.match(recurring.summary, /FREQ=WEEKLY;BYDAY=MO/)

  // All-day carries no clock/duration.
  const allDay = validateAction({ title: '年会', startDate: '2026-12-31', allDay: true })
  assert.equal(allDay.ok, true)
  assert.equal(allDay.prefill.defaultTime, '')
  assert.equal(allDay.prefill.durationMinutes, 0)

  const bad = [
    [null, /没有可保存/],
    [{ startDate: '2026-12-22', defaultTime: '10:00' }, /缺少标题/],
    [{ title: 'x', startDate: '2026/12/22', defaultTime: '10:00' }, /有效日期/],
    [{ title: 'x', startDate: '2026-12-22' }, /开始时间/],
    [{ title: 'x', startDate: '2026-12-22', defaultTime: '25:00' }, /开始时间/],
  ]
  for (const [action, pattern] of bad) {
    const check = validateAction(action)
    assert.equal(check.ok, false, `${JSON.stringify(action)} must be refused`)
    assert.match(check.error, pattern)
  }
})

test('clampDuration and actionSummary keep small details sane', () => {
  assert.equal(clampDuration(0), 60)
  assert.equal(clampDuration('45'), 45)
  assert.equal(clampDuration(99999), 1440)
  assert.equal(clampDuration(-3), 60)

  assert.equal(actionSummary(null), '')
  assert.equal(
    actionSummary({ title: '周会', startDate: '2026-12-22', defaultTime: '10:00', durationMinutes: 30, rrule: '' }),
    '周会 · 2026-12-22 10:00 · 30 分钟 · 一次性',
  )
  assert.equal(
    actionSummary({ title: '年会', startDate: '2026-12-31', allDay: true, rrule: '' }),
    '年会 · 2026-12-31 全天 · 一次性',
  )
})

test('aiConfigured only needs the base URL and model ID', () => {
  assert.equal(aiConfigured(null), false)
  assert.equal(aiConfigured({}), false)
  assert.equal(aiConfigured({ aiBaseUrl: 'https://api.deepseek.com/v1' }), false)
  assert.equal(aiConfigured({ aiModel: 'deepseek-flash' }), false)
  assert.equal(aiConfigured({ aiBaseUrl: ' https://api.deepseek.com/v1 ', aiModel: ' deepseek-flash ' }), true)
})

// --------------------------------------------------------------- UI wiring

test('App.vue wires the 对话新建 panel prefill and no clipboard entry survives', () => {
  const app = src('src', 'App.vue')
  assert.match(app, /data-testid="open-ai-panel"/)
  assert.match(app, /onAiPrefill/)
  assert.match(app, /<AiPlanPanel/)
  // Clipboard entry was removed on request: only 对话新建 remains.
  assert.equal(/new-from-clipboard|newFromClipboard|clipboardText|parseClipboard/.test(app), false)

  const bridge = src('src', 'lib', 'bridge.js')
  assert.equal(/clipboardText/.test(bridge), false)

  const store = src('src', 'stores', 'planner.js')
  assert.match(store, /'AIPlanConversation'/)
  assert.match(store, /async aiPlanConversation\(messages\)[\s\S]{0,160}AIPlanConversation/)
  assert.equal(/ParseClipboard|parseClipboard/.test(store), false)
  // Voice-to-text was removed on request: no transcription binding may survive.
  assert.equal(/transcribe|TranscribeAudio/i.test(store), false)
})

test('the AI panel is text-only: proposes, never saves, hands the prefill to the dialog', () => {
  const panel = src('src', 'components', 'AiPlanPanel.vue')
  assert.match(panel, /data-testid="ai-panel"/)
  assert.match(panel, /data-testid="ai-input"/)
  assert.match(panel, /data-testid="ai-send"/)
  assert.match(panel, /data-testid="ai-action"/)
  assert.match(panel, /data-testid="ai-accept"/)
  assert.match(panel, /store\.aiPlanConversation\(/)
  assert.match(panel, /validateAction\(message\.action\)/)
  assert.match(panel, /emit\('prefill', check\.prefill\)/)
  // The panel must not create a plan itself: saving is the dialog's job.
  assert.equal(/createSeries/.test(panel), false, 'the AI panel must not call createSeries')
  assert.match(panel, /aiConfigured/)
  // No microphone / recording / transcription survives in the panel.
  for (const gone of ['MediaRecorder', 'getUserMedia', 'transcribeAudio', 'ai-mic', 'recording']) {
    assert.equal(panel.includes(gone), false, `the text-only panel still mentions ${gone}`)
  }
  // Enter sends, Shift+Enter newlines, IME composition does not send.
  assert.match(panel, /event\.key === 'Enter' && !event\.shiftKey && !event\.isComposing/)
})

test('the settings dialog owns the AI endpoint fields and keeps the key write-only', () => {
  const dialog = src('src', 'components', 'SettingsDialog.vue')
  assert.match(dialog, /data-testid="ai-base-url"/)
  assert.match(dialog, /data-testid="ai-model"/)
  assert.match(dialog, /data-testid="ai-api-key"/)
  assert.match(dialog, /form\.aiApiKey/)
  assert.match(dialog, /passwordPlaceholder\(form\.aiKeyStored\)/)
  assert.equal(dialog.includes('ai-transcribe-model'), false, 'the transcription model field must be gone')
  assert.equal(/:value="form\.aiApiKey"/.test(dialog), false)

  const settingsModel = src('src', 'lib', 'settingsModel.js')
  assert.match(settingsModel, /aiBaseUrl/)
  assert.match(settingsModel, /aiApiKey/)
  assert.equal(settingsModel.includes('aiTranscribeModel'), false)
  assert.match(settingsModel, /PASSWORD_FIELDS = \['wecomPassword', 'icloudPassword', 'aiApiKey'\]/)

  // The Go side exposes the AI chat binding and vaults the key.
  const aiGo = repo('ai_bindings.go')
  assert.match(aiGo, /func \(a \*App\) AIPlanConversation\(messages \[\]ai\.Message\) \(ai\.Plan, error\)/)
  assert.equal(/ParseClipboard/.test(aiGo), false, 'the clipboard binding must be gone')
  assert.equal(/TranscribeAudio/.test(aiGo), false, 'the transcription binding must be gone')
  const appGo = repo('app.go')
  assert.match(appGo, /secret\.AccountAIApiKey/)
  assert.match(appGo, /settingAIBaseURL/)
  assert.match(appGo, /settingAIModel/)
  assert.equal(/settingAITranscribeModel/.test(appGo), false)
  // Proposing must not write: the binding never inserts series or occurrences.
  assert.equal(/InsertSeriesTx|CreateSeries\(/.test(aiGo), false, 'the AI binding must not save plans')
  assert.equal(/Add\(|WithTx\(/.test(aiGo), false, 'the AI binding must not touch the database')
})

test('the new panel and entry stay compact and reuse the design tokens', () => {
  const css = src('src', 'styles.css')
  assert.match(css, /\.dialog\.ai-panel \{\s*width: min\(560px, 100%\)/)
  assert.match(css, /\.ai-entry svg/)
  assert.match(css, /\.ai-action-line/)
  assert.equal(css.includes('.ai-mic'), false, 'the microphone styles must be gone')
  const pkg = JSON.parse(src('package.json'))
  const deps = Object.keys(pkg.dependencies || [])
  assert.equal(deps.includes('element-plus'), false)
})
