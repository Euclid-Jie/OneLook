// AC-11 (part 2): the six recurrence presets → RRULE, the next-3 preview and
// the "rule change destroys adjustments" confirmation gate (PLAN 4.5 / 8.2).

import { test } from 'node:test'
import assert from 'node:assert/strict'

import { PRESETS, buildRRule, humanRule, parseRRule, weekdayCode } from '../src/lib/rrulePresets.js'
import { matchesOrdinal, matchesRule, previewSlots } from '../src/lib/presetPreview.js'
import {
  affectedAdjustments,
  draftFromSeries,
  draftToRequest,
  emptyDraft,
  preflightWarnings,
  ruleChanged,
  saveGate,
  validateDraft,
} from '../src/lib/seriesModel.js'

// Table-driven mapping: one row per PLAN 8.2 preset.
const PRESET_CASES = [
  {
    preset: 'daily',
    label: '每天',
    options: { interval: 3 },
    want: 'FREQ=DAILY;INTERVAL=3',
  },
  {
    preset: 'weekly',
    label: '每周',
    options: { interval: 2, byDay: ['WE', 'MO'] },
    want: 'FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE',
  },
  {
    preset: 'monthly-date',
    label: '每月某日',
    options: { interval: 1, monthDay: 15 },
    want: 'FREQ=MONTHLY;INTERVAL=1;BYMONTHDAY=15',
  },
  {
    preset: 'monthly-weekday',
    label: '每月第几个周几',
    options: { interval: 1, ordinal: 1, byDay: ['WE'] },
    want: 'FREQ=MONTHLY;INTERVAL=1;BYDAY=1WE',
  },
  {
    preset: 'yearly',
    label: '每年',
    options: { interval: 1 },
    want: 'FREQ=YEARLY;INTERVAL=1',
  },
  {
    preset: 'weekdays',
    label: '工作日',
    options: {},
    want: 'FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR',
  },
]

test('the dialog offers exactly the six PLAN presets', () => {
  assert.equal(PRESETS.length, 6)
  assert.deepEqual(
    PRESETS.map((p) => p.id),
    ['daily', 'weekly', 'monthly-date', 'monthly-weekday', 'yearly', 'weekdays'],
  )
})

for (const testCase of PRESET_CASES) {
  test(`preset ${testCase.preset} → ${testCase.want}`, () => {
    const rrule = buildRRule({ preset: testCase.preset, startDate: '2026-03-04', ...testCase.options })
    assert.equal(rrule, testCase.want)

    // The stored rule parses back into the same preset.
    const parsed = parseRRule(rrule)
    assert.equal(parsed.preset, testCase.preset)
    if (testCase.options.interval) assert.equal(parsed.interval, testCase.options.interval)
  })
}

test('a one-off plan stores no RRULE', () => {
  assert.equal(buildRRule({ preset: 'none' }), '')
  assert.equal(parseRRule('').preset, 'none')
  assert.equal(parseRRule('   ').preset, 'none')
})

test('end conditions append UNTIL or COUNT', () => {
  assert.equal(
    buildRRule({ preset: 'daily', interval: 1, end: { mode: 'until', until: '2026-12-31' } }),
    'FREQ=DAILY;INTERVAL=1;UNTIL=20261231T235959Z',
  )
  assert.equal(
    buildRRule({ preset: 'weekly', interval: 1, byDay: ['MO'], end: { mode: 'count', count: 10 } }),
    'FREQ=WEEKLY;INTERVAL=1;BYDAY=MO;COUNT=10',
  )
  assert.equal(buildRRule({ preset: 'daily', interval: 1, end: { mode: 'never' } }), 'FREQ=DAILY;INTERVAL=1')

  const until = parseRRule('FREQ=DAILY;UNTIL=20261231T235959Z')
  assert.deepEqual(until.end, { mode: 'until', until: '2026-12-31', count: 12 })
  const count = parseRRule('FREQ=DAILY;COUNT=7')
  assert.deepEqual(count.end, { mode: 'count', until: '', count: 7 })
})

test('ordinals map to 1WE..4WE and -1WE', () => {
  for (const ordinal of [1, 2, 3, 4, -1]) {
    assert.equal(
      buildRRule({ preset: 'monthly-weekday', interval: 1, ordinal, byDay: ['FR'] }),
      `FREQ=MONTHLY;INTERVAL=1;BYDAY=${ordinal}FR`,
    )
  }
  const parsed = parseRRule('FREQ=MONTHLY;INTERVAL=2;BYDAY=-1FR')
  assert.equal(parsed.ordinal, -1)
  assert.deepEqual(parsed.byDay, ['FR'])
  assert.equal(parsed.interval, 2)
})

test('humanRule summarises a stored rule', () => {
  assert.equal(humanRule('FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR'), '工作日（周一至周五）')
  assert.equal(humanRule(''), '不重复（一次性）')
  assert.match(humanRule('FREQ=DAILY;INTERVAL=2'), /每天/)
  assert.match(humanRule('FREQ=DAILY;COUNT=5'), /共 5 次/)
})

test('weekdayCode is Monday-first', () => {
  assert.equal(weekdayCode(new Date(2026, 2, 2)), 'MO') // 2026-03-02 Monday
  assert.equal(weekdayCode('2026-03-08'), 'SU')
})

test('previewSlots returns the next three occurrences', () => {
  const from = new Date(2026, 2, 2) // Monday
  const weekdays = previewSlots({ startDate: '2026-03-02', preset: 'weekdays', from })
  assert.deepEqual(
    weekdays.map((slot) => slot.date),
    ['2026-03-02', '2026-03-03', '2026-03-04'],
  )

  const daily = previewSlots({ startDate: '2026-03-02', preset: 'daily', interval: 2, from })
  assert.deepEqual(
    daily.map((slot) => slot.date),
    ['2026-03-02', '2026-03-04', '2026-03-06'],
  )

  // A start date in the past skips the elapsed slots but keeps counting.
  const later = previewSlots({ startDate: '2026-03-02', preset: 'daily', from: new Date(2026, 2, 5) })
  assert.deepEqual(
    later.map((slot) => slot.date),
    ['2026-03-05', '2026-03-06', '2026-03-07'],
  )

  // COUNT caps the preview.
  const counted = previewSlots({
    startDate: '2026-03-02',
    preset: 'daily',
    end: { mode: 'count', count: 2 },
    from: new Date(2026, 2, 1),
  })
  assert.equal(counted.length, 2)

  // UNTIL caps it too.
  const until = previewSlots({
    startDate: '2026-03-02',
    preset: 'daily',
    end: { mode: 'until', until: '2026-03-03' },
    from: new Date(2026, 2, 1),
  })
  assert.equal(until.length, 2)
})

test('monthly presets preview the right days', () => {
  // 2026-03-04 is the first Wednesday of March 2026.
  const firstWednesday = previewSlots({
    startDate: '2026-03-04',
    preset: 'monthly-weekday',
    ordinal: 1,
    byDay: ['WE'],
    from: new Date(2026, 2, 1),
  })
  assert.deepEqual(
    firstWednesday.map((slot) => slot.date),
    ['2026-03-04', '2026-04-01', '2026-05-06'],
  )

  const fifteenth = previewSlots({
    startDate: '2026-03-15',
    preset: 'monthly-date',
    monthDay: 15,
    from: new Date(2026, 2, 1),
  })
  assert.deepEqual(
    fifteenth.map((slot) => slot.date),
    ['2026-03-15', '2026-04-15', '2026-05-15'],
  )
})

test('matchesOrdinal handles 1st..4th and last', () => {
  assert.equal(matchesOrdinal(new Date(2026, 2, 4), 1), true)
  assert.equal(matchesOrdinal(new Date(2026, 2, 11), 2), true)
  assert.equal(matchesOrdinal(new Date(2026, 2, 25), 4), true)
  assert.equal(matchesOrdinal(new Date(2026, 2, 25), -1), true) // last Wednesday of March
  assert.equal(matchesOrdinal(new Date(2026, 2, 18), -1), false)
})

test('matchesRule rejects days before the start date', () => {
  const rule = { preset: 'daily', interval: 1 }
  assert.equal(matchesRule(new Date(2026, 2, 1), new Date(2026, 2, 2), rule), false)
  assert.equal(matchesRule(new Date(2026, 2, 2), new Date(2026, 2, 2), rule), true)
})

test('draft → request mirrors the Go SeriesRequest', () => {
  const draft = emptyDraft({ startDate: '2026-03-04', defaultTime: '10:30', durationMinutes: 45 })
  draft.title = '  更新净值  '
  draft.notes = '拉数据'
  draft.preset = 'weekly'
  draft.interval = 2
  draft.byDay = ['MO', 'WE']

  const request = draftToRequest(draft)
  assert.deepEqual(request, {
    title: '更新净值',
    notes: '拉数据',
    category: '',
    // 未分组 is the explicit "" value (absent/null means "keep" on update).
    projectId: '',
    rrule: 'FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE',
    startDate: '2026-03-04',
    defaultTime: '10:30',
    durationMinutes: 45,
    allDay: false,
    timezone: 'Asia/Shanghai',
  })

  // An all-day series carries no time and no duration.
  const allDay = draftToRequest({ ...draft, allDay: true })
  assert.equal(allDay.rrule, 'FREQ=WEEKLY;INTERVAL=2;BYDAY=MO,WE')
  assert.equal(allDay.defaultTime, '')
  assert.equal(allDay.durationMinutes, 0)
})

test('draftFromSeries loads a stored series back into the form', () => {
  const draft = draftFromSeries({
    id: 's1',
    title: '更新净值',
    notes: '',
    category: '',
    rrule: 'FREQ=MONTHLY;INTERVAL=1;BYDAY=1WE;COUNT=6',
    startDate: '2026-03-04',
    defaultTime: '09:00',
    durationMinutes: 30,
    allDay: false,
    timezone: 'Asia/Shanghai',
  })
  assert.equal(draft.preset, 'monthly-weekday')
  assert.equal(draft.ordinal, 1)
  assert.deepEqual(draft.byDay, ['WE'])
  assert.deepEqual(draft.end, { mode: 'count', until: '', count: 6 })
  assert.equal(draftToRequest(draft).rrule, 'FREQ=MONTHLY;INTERVAL=1;BYDAY=1WE;COUNT=6')
})

test('validateDraft mirrors the backend validation', () => {
  const good = emptyDraft({ startDate: '2026-03-04' })
  good.title = '更新净值'
  assert.equal(validateDraft(good).ok, true)

  assert.equal(validateDraft({ ...good, title: '  ' }).ok, false)
  assert.equal(validateDraft({ ...good, startDate: '2026/03/04' }).ok, false)
  assert.equal(validateDraft({ ...good, defaultTime: '25:00' }).ok, false)
  assert.equal(validateDraft({ ...good, durationMinutes: 0 }).ok, false)
  assert.equal(validateDraft({ ...good, end: { mode: 'until', until: '' } }).ok, false)
  assert.equal(validateDraft({ ...good, end: { mode: 'count', count: 0 } }).ok, false)
})

test('ruleChanged only fires on the fields that destroy window rows', () => {
  const original = {
    rrule: 'FREQ=DAILY;INTERVAL=1',
    startDate: '2026-03-04',
    allDay: false,
    defaultTime: '09:00',
    durationMinutes: 30,
  }
  const base = { ...original, title: 'new title', notes: 'notes changed' }
  assert.equal(ruleChanged(original, base), false, 'a title/notes edit must not warn')

  assert.equal(ruleChanged(original, { ...base, rrule: 'FREQ=DAILY;INTERVAL=2' }), true)
  assert.equal(ruleChanged(original, { ...base, startDate: '2026-03-05' }), true)
  assert.equal(ruleChanged(original, { ...base, allDay: true }), true)
  assert.equal(ruleChanged(original, { ...base, defaultTime: '10:00' }), true)
  assert.equal(ruleChanged(original, { ...base, durationMinutes: 60 }), true)
})

test('saveGate demands a confirmation when warnings exist', () => {
  const warnings = ['修改循环规则会删除这些日期的单独调整/跳过记录（共 2 条）— 已移动：2026-03-04']

  // Without warnings the save goes straight through.
  assert.deepEqual(saveGate({ warnings: [] }), { action: 'save', confirmed: false, warnings: [] })

  // With warnings and no confirmation, the save is blocked.
  const blocked = saveGate({ warnings })
  assert.equal(blocked.action, 'confirm')
  assert.deepEqual(blocked.warnings, warnings)

  // After the user confirms, the same call is allowed.
  const allowed = saveGate({ warnings, confirmed: true })
  assert.equal(allowed.action, 'save')
  assert.equal(allowed.confirmed, true)

  // Blank warnings do not nag the user.
  assert.equal(saveGate({ warnings: ['', '  '] }).action, 'save')
})

test('preflightWarnings predicts the backend RuleChangeWarnings', () => {
  const series = {
    id: 's1',
    rrule: 'FREQ=DAILY;INTERVAL=1',
    startDate: '2026-03-04',
    allDay: false,
    defaultTime: '09:00',
    durationMinutes: 30,
  }
  const occurrences = [
    { id: 'o1', seriesId: 's1', slotDate: '2026-03-04', status: 'overridden' },
    { id: 'o2', seriesId: 's1', slotDate: '2026-03-05', status: 'skipped' },
    { id: 'o3', seriesId: 's1', slotDate: '2026-03-06', status: 'active' },
    { id: 'o4', seriesId: 's2', slotDate: '2026-03-04', status: 'overridden' },
  ]
  const request = { ...series, rrule: 'FREQ=DAILY;INTERVAL=2' }

  assert.deepEqual(affectedAdjustments(occurrences, 's1'), [
    { slotDate: '2026-03-04', status: 'overridden' },
    { slotDate: '2026-03-05', status: 'skipped' },
  ])

  const warnings = preflightWarnings({ original: series, request, occurrences, seriesID: 's1' })
  assert.equal(warnings.length, 1)
  assert.match(warnings[0], /共 2 条/)
  assert.match(warnings[0], /已移动：2026-03-04/)
  assert.match(warnings[0], /已跳过：2026-03-05/)

  // No rule change → no warning even though adjustments exist.
  assert.deepEqual(
    preflightWarnings({ original: series, request: { ...request, rrule: series.rrule }, occurrences, seriesID: 's1' }),
    [],
  )
  // Rule change but nothing to destroy → no warning.
  assert.deepEqual(
    preflightWarnings({ original: series, request, occurrences: [], seriesID: 's1' }),
    [],
  )
})
