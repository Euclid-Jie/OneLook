// Calendar swatches.
//
// A calendar colour comes from the CalDAV server (iCloud publishes #RRGGBBAA
// under the Apple namespace, WeCom publishes nothing). The backend normalises it
// to #rrggbb, but a calendar may still arrive without one — an old cache row, a
// provider that never answers the property. The UI must stay readable and
// colourful anyway, so an unusable colour falls back to a stable palette entry
// derived from the calendar id: the same calendar keeps the same swatch between
// runs, and two calendars rarely collide.

// Six hues that stay apart on both the light and the dark paper. They are
// muted on purpose: a real server colour (iCloud's vivid ones) should win the
// eye, the fallback only fills the gap.
export const FALLBACK_SWATCHES = ['#2f6fed', '#1f8a5b', '#b4690e', '#b23a48', '#6b4fbb', '#0f7c8c']

const HEX = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/

// isHexColor: the only colour strings the model accepts.
export function isHexColor(value) {
  return typeof value === 'string' && HEX.test(value.trim())
}

// normalizeHex widens #RGB to #rrggbb and lowercases #RRGGBB.
export function normalizeHex(value) {
  if (!isHexColor(value)) return ''
  const raw = value.trim().toLowerCase()
  if (raw.length === 4) {
    return `#${raw[1]}${raw[1]}${raw[2]}${raw[2]}${raw[3]}${raw[3]}`
  }
  return raw
}

// hashColorIndex is FNV-1a: stable across runs, so a calendar never changes
// colour just because another calendar was registered.
function hashColorIndex(id) {
  const text = String(id === null || id === undefined ? '' : id)
  let hash = 0x811c9dc5
  for (let i = 0; i < text.length; i += 1) {
    hash ^= text.charCodeAt(i)
    hash = Math.imul(hash, 0x01000193) >>> 0
  }
  return hash % FALLBACK_SWATCHES.length
}

// swatchForCalendar resolves the colour painted for one calendar.
export function swatchForCalendar(id, color) {
  const normalized = normalizeHex(color)
  if (normalized) return normalized
  return FALLBACK_SWATCHES[hashColorIndex(id)]
}

// calendarColorMap turns GetCalendars into { calendarId: swatch } for the week
// grid. Unknown or malformed rows are skipped; a null reply is an empty map.
export function calendarColorMap(calendars) {
  const out = {}
  for (const calendar of Array.isArray(calendars) ? calendars : []) {
    if (!calendar || typeof calendar !== 'object' || !calendar.id) continue
    out[calendar.id] = swatchForCalendar(calendar.id, calendar.color)
  }
  return out
}

// hexToRgba paints the soft wash behind an external event. An invalid colour
// degrades to an empty string, so the caller can fall back to a CSS class.
export function hexToRgba(hex, alpha = 0.14) {
  const normalized = normalizeHex(hex)
  if (!normalized) return ''
  const r = parseInt(normalized.slice(1, 3), 16)
  const g = parseInt(normalized.slice(3, 5), 16)
  const b = parseInt(normalized.slice(5, 7), 16)
  const a = Math.min(1, Math.max(0, Number(alpha)))
  return `rgba(${r}, ${g}, ${b}, ${a})`
}
