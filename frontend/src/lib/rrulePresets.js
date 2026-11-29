// Recurrence presets of PLAN 8.2 → RFC 5545 RRULE.
//
// The mapping is the contract the backend stores (internal/recurrence feeds it
// to rrule-go), so it is pure and table-driven-tested:
//
//	daily           FREQ=DAILY;INTERVAL=n
//	weekly          FREQ=WEEKLY;INTERVAL=n;BYDAY=MO,TU
//	monthly-date    FREQ=MONTHLY;INTERVAL=n;BYMONTHDAY=15
//	monthly-weekday FREQ=MONTHLY;INTERVAL=n;BYDAY=1WE
//	yearly          FREQ=YEARLY;INTERVAL=n
//	weekdays        FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR
//
// End conditions append UNTIL=<YYYYMMDD>T235959Z or COUNT=<n>.

export const WEEKDAYS = [
  { code: 'MO', label: '周一' },
  { code: 'TU', label: '周二' },
  { code: 'WE', label: '周三' },
  { code: 'TH', label: '周四' },
  { code: 'FR', label: '周五' },
  { code: 'SA', label: '周六' },
  { code: 'SU', label: '周日' },
]

export const WEEKDAY_CODES = WEEKDAYS.map((d) => d.code)

// The six presets of PLAN 8.2 (order matters for the UI).
export const PRESETS = [
  { id: 'daily', label: '每天' },
  { id: 'weekly', label: '每周' },
  { id: 'monthly-date', label: '每月某日' },
  { id: 'monthly-weekday', label: '每月第几个周几' },
  { id: 'yearly', label: '每年' },
  { id: 'weekdays', label: '工作日（周一至周五）' },
]

// A one-off plan stores an empty RRULE (PLAN 4.7); it is not one of the six.
export const ONE_OFF = { id: 'none', label: '不重复（一次性）' }

export const PRESET_OPTIONS = [ONE_OFF, ...PRESETS]

export const END_MODES = [
  { id: 'never', label: '永不结束' },
  { id: 'until', label: '到某天' },
  { id: 'count', label: '次数' },
]

export const ORDINALS = [
  { value: 1, label: '第 1 个' },
  { value: 2, label: '第 2 个' },
  { value: 3, label: '第 3 个' },
  { value: 4, label: '第 4 个' },
  { value: -1, label: '最后一个' },
]

const DEFAULT_END = { mode: 'never' }

// weekdayCode maps a Date or YYYY-MM-DD string to an RFC weekday code.
export function weekdayCode(value) {
  const date = value instanceof Date ? value : parseDate(value)
  if (!date) return 'MO'
  return WEEKDAY_CODES[(date.getDay() + 6) % 7] // Monday = 0
}

// sortWeekdays keeps BYDAY in MO..SU order so the RRULE is stable.
export function sortWeekdays(codes) {
  const set = new Set(codes || [])
  return WEEKDAY_CODES.filter((code) => set.has(code))
}

// buildRRule is the single place that formats a rule.
export function buildRRule(options = {}) {
  const preset = options.preset ?? 'none'
  if (preset === ONE_OFF.id) return ''
  const interval = positiveInt(options.interval, 1)
  const end = options.end || DEFAULT_END

  let parts
  switch (preset) {
    case 'daily':
      parts = ['FREQ=DAILY', `INTERVAL=${interval}`]
      break
    case 'weekly': {
      const days = sortWeekdays(options.byDay)
      const byDay = days.length ? days : [weekdayCode(options.startDate)]
      parts = ['FREQ=WEEKLY', `INTERVAL=${interval}`, `BYDAY=${byDay.join(',')}`]
      break
    }
    case 'monthly-date': {
      const monthDay = clampInt(options.monthDay ?? weekdayOfMonthDay(options.startDate), 1, 31)
      parts = ['FREQ=MONTHLY', `INTERVAL=${interval}`, `BYMONTHDAY=${monthDay}`]
      break
    }
    case 'monthly-weekday': {
      const ordinal = validOrdinal(options.ordinal)
      const code = sortWeekdays(options.byDay)[0] || weekdayCode(options.startDate)
      parts = ['FREQ=MONTHLY', `INTERVAL=${interval}`, `BYDAY=${ordinal}${code}`]
      break
    }
    case 'yearly':
      parts = ['FREQ=YEARLY', `INTERVAL=${interval}`]
      break
    case 'weekdays':
      parts = ['FREQ=WEEKLY', 'BYDAY=MO,TU,WE,TH,FR']
      break
    default:
      return ''
  }

  if (end.mode === 'until' && end.until) {
    const until = untilStamp(end.until)
    if (until) parts.push(`UNTIL=${until}`)
  }
  if (end.mode === 'count') {
    parts.push(`COUNT=${positiveInt(end.count, 1)}`)
  }
  return parts.join(';')
}

// parseRRule is the inverse used when the dialog opens an existing series.
export function parseRRule(rrule) {
  const out = {
    preset: ONE_OFF.id,
    interval: 1,
    byDay: [],
    monthDay: 1,
    ordinal: 1,
    end: { mode: 'never', until: '', count: 12 },
  }
  const text = String(rrule || '').trim()
  if (!text) return out

  const parts = new Map()
  for (const chunk of text.split(';')) {
    const [key, value] = chunk.split('=')
    if (!key || value === undefined) continue
    parts.set(key.toUpperCase(), value)
  }
  out.interval = positiveInt(parts.get('INTERVAL'), 1)
  const freq = (parts.get('FREQ') || '').toUpperCase()
  const byDay = (parts.get('BYDAY') || '').toUpperCase()
  const byMonthDay = parts.get('BYMONTHDAY')

  if (freq === 'DAILY') out.preset = 'daily'
  else if (freq === 'YEARLY') out.preset = 'yearly'
  else if (freq === 'WEEKLY') {
    const days = sortWeekdays(byDay.split(',').filter(Boolean))
    out.byDay = days
    out.preset = byDay === 'MO,TU,WE,TH,FR' ? 'weekdays' : 'weekly'
  } else if (freq === 'MONTHLY') {
    if (byMonthDay) {
      out.preset = 'monthly-date'
      out.monthDay = clampInt(byMonthDay.split(',')[0], 1, 31)
    } else {
      out.preset = 'monthly-weekday'
      const match = /^(-?\d)?([A-Z]{2})$/.exec(byDay)
      if (match) {
        out.ordinal = match[1] ? parseInt(match[1], 10) : 1
        out.byDay = [match[2]]
      }
    }
  }

  if (parts.has('UNTIL')) {
    out.end = { mode: 'until', until: fromUntilStamp(parts.get('UNTIL')), count: 12 }
  } else if (parts.has('COUNT')) {
    out.end = { mode: 'count', until: '', count: positiveInt(parts.get('COUNT'), 12) }
  }
  return out
}

// humanRule renders one line for the series list.
export function humanRule(rrule) {
  const rule = parseRRule(rrule)
  if (rule.preset === ONE_OFF.id) return ONE_OFF.label
  const preset = PRESETS.find((p) => p.id === rule.preset)
  const label = preset ? preset.label : rule.preset
  const every = rule.preset === 'weekdays' ? '' : rule.interval > 1 ? ` · 每 ${rule.interval} 次` : ''
  let tail = ''
  if (rule.end.mode === 'until') tail = ` · 到 ${rule.end.until}`
  if (rule.end.mode === 'count') tail = ` · 共 ${rule.end.count} 次`
  return `${label}${every}${tail}`
}

// --------------------------------------------------------------- derivation

// untilStamp turns YYYY-MM-DD into the UTC stamp ICS expects.
export function untilStamp(dateText) {
  const date = parseDate(dateText)
  if (!date) return ''
  return `${date.getFullYear()}${pad(date.getMonth() + 1)}${pad(date.getDate())}T235959Z`
}

export function fromUntilStamp(value) {
  const match = /^(\d{4})(\d{2})(\d{2})/.exec(String(value || ''))
  if (!match) return ''
  return `${match[1]}-${match[2]}-${match[3]}`
}

export function weekdayOfMonthDay(dateText) {
  const date = parseDate(dateText)
  return date ? date.getDate() : 1
}

export function parseDate(value) {
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : value
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(String(value || ''))
  if (!match) return null
  return new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]))
}

function pad(value) {
  return value < 10 ? `0${value}` : `${value}`
}

function positiveInt(value, fallback) {
  const n = Number.parseInt(value, 10)
  return Number.isFinite(n) && n > 0 ? n : fallback
}

function clampInt(value, min, max) {
  const n = Number.parseInt(value, 10)
  if (!Number.isFinite(n)) return min
  return Math.min(max, Math.max(min, n))
}

function validOrdinal(value) {
  const n = Number.parseInt(value, 10)
  if (n === -1) return -1
  return Number.isFinite(n) && n >= 1 && n <= 4 ? n : 1
}
