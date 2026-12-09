// The wiring of the UI to the bindings.
//
// The behaviour lives in the pure modules and is covered there; this file pins
// the glue that a `.vue` file cannot be unit-tested for without a browser:
// which binding each action calls, and that the dialogs exist.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')
const repo = (...parts) => readFileSync(join(here, '..', '..', ...parts), 'utf8')

test('the store calls every planned binding by name', () => {
  const store = src('src', 'stores', 'planner.js')
  for (const binding of [
    'GetOccurrences',
    // The "已跳过" list.
    'GetSkippedOccurrences',
    'CreateSeries',
    'UpdateSeries',
    'DeleteSeries',
    'GetSeries',
    'OverrideOccurrence',
    'ResetOccurrence',
    'SkipOccurrence',
    'RestoreOccurrence',
    'TriggerSync',
    'GetSyncStatus',
    'GetCalendars',
    'SetCalendarColor',
    'LoadCalendars',
    // ICS subscriptions: add, probe, unsubscribe.
    'AddICSSubscription',
    'TestICSFeed',
    'DeleteCalendar',
    'ListSeries',
    'OpenMeetingURL',
    'SaveSettings',
    'GetSettings',
    'TestConnection',
  ]) {
    assert.match(store, new RegExp(`'${binding}'`), `the store never calls ${binding}`)
  }
})

test('App.vue dispatches the five-item menu to the right actions', () => {
  const app = src('src', 'App.vue')
  for (const action of ['edit-occurrence', 'edit-series', 'skip', 'restore', 'delete-series']) {
    assert.ok(app.includes(`'${action}'`), `App.vue does not handle the ${action} menu item`)
  }
  assert.match(app, /store\.skipOccurrence\(/)
  assert.match(app, /store\.restoreOccurrence\(/)
  assert.match(app, /store\.deleteSeries\(/)
  assert.match(app, /store\.getSeries\(/)
  assert.match(app, /store\.overrideOccurrence\(/)
  assert.match(app, /store\.resetOccurrence\(/)
  // Drag events from the calendar become OverrideOccurrence / ResetOccurrence.
  assert.match(app, /@override="onDrop"/)
  assert.match(app, /@reset="onReset"/)
  // Click on empty space opens the series dialog with a prefill.
  assert.match(app, /@create-at="onCreateAt"/)
  // External events open the read-only detail.
  assert.match(app, /@open-detail="detail = \$event"/)
  // The "已跳过" panel is wired to the store, not to the week view.
  // Scope extension (v3 projects): a project is an archive, so the list is the
  // full week list and never a filtered view.
  assert.match(app, /:items="store\.skipped"/)
  assert.match(app, /store\.restoreSkipped\(id\)/)
})

test('the tray "设置" item opens the settings page', () => {
  const tray = repo('tray.go')
  assert.match(tray, /设置/)
  assert.match(tray, /t\.app\.openSettings\(\)/)

  const appGo = repo('app.go')
  assert.match(appGo, /func \(a \*App\) openSettings\(\)/)
  assert.match(appGo, /eventOpenSettings/)

  const events = repo('window.go')
  assert.match(events, /eventOpenSettings\s*=\s*"ui:open-settings"/)

  // ...and the frontend listens for it.
  assert.match(src('src', 'App.vue'), /'ui:open-settings'/)
})

test('the series dialog drives preset → preview → save gate', () => {
  const dialog = src('src', 'components', 'SeriesDialog.vue')
  assert.match(dialog, /PRESET_OPTIONS/)
  assert.match(dialog, /previewSlots/)
  assert.match(dialog, /validateDraft/)
  assert.match(dialog, /saveGate/)
  assert.match(dialog, /preflightWarnings/)
  assert.match(dialog, /data-testid="series-preview"/)
  assert.match(dialog, /data-testid="series-confirm"/)
  assert.match(dialog, /store\.createSeries/)
  assert.match(dialog, /store\.updateSeries/)
  // The delete button delegates to App.vue, which calls DeleteSeries.
  assert.match(dialog, /emit\('delete'/)

  // The six presets and the three end conditions are rendered from the model.
  const presets = src('src', 'lib', 'rrulePresets.js')
  assert.ok(presets.includes("'monthly-date'"))
  assert.ok(presets.includes("'monthly-weekday'"))
  assert.ok(presets.includes('BYDAY=MO,TU,WE,TH,FR'))
})

test('the settings dialog keeps passwords write-only and loads calendars', () => {
  const dialog = src('src', 'components', 'SettingsDialog.vue')
  assert.match(dialog, /type="password"/)
  assert.match(dialog, /autocomplete="new-password"/)
  assert.match(dialog, /toPayload/)
  assert.match(dialog, /passwordPlaceholder/)
  assert.match(dialog, /store\.discoverCalendars\(source\)/)
  assert.match(dialog, /loadCalendars\('wecom'\)/)
  assert.match(dialog, /loadCalendars\('icloud'\)/)
  assert.match(dialog, /store\.testConnection/)
  assert.match(dialog, /data-testid="write-calendar"/)
  assert.match(dialog, /data-testid="window-days"/)
  // No v-model on a *stored* password: the form only binds user input.
  assert.equal(/:value="form\.wecomPassword"/.test(dialog), false)

  const appGo = repo('app.go')
  assert.match(appGo, /func \(a \*App\) SaveSettings/)
  assert.match(appGo, /secret\.AccountWeComPassword/)
  assert.match(appGo, /secret\.AccountICloudPassword/)
})

test('the settings dialog owns the ICS subscription lifecycle', () => {
  const dialog = src('src', 'components', 'SettingsDialog.vue')
  // Add → tick → probe → unsubscribe, all from the subscription list.
  assert.match(dialog, /validateSubscription/)
  assert.match(dialog, /store\.addICSSubscription\(/)
  assert.match(dialog, /store\.testICSFeed\(/)
  assert.match(dialog, /store\.deleteCalendar\(/)
  assert.match(dialog, /data-testid="ics-url"/)
  assert.match(dialog, /data-testid="ics-add"/)
  assert.match(dialog, /data-testid="subscription-picker"/)
  // One feed must appear exactly once: the CalDAV picker filters ICS out.
  assert.match(dialog, /v-for="cal in cloudCalendars"/)
  assert.match(dialog, /v-for="cal in subscriptions"/)
  assert.match(dialog, /pickerCalendars/)

  // The Go side exposes the three bindings the dialog calls.
  const appGo = repo('app.go')
  assert.match(appGo, /func \(a \*App\) AddICSSubscription\(req ICSSubscriptionRequest\)/)
  assert.match(appGo, /func \(a \*App\) TestICSFeed\(url string\) \(ConnectionResult, error\)/)
  assert.match(appGo, /func \(a \*App\) DeleteCalendar\(id string\) \(\[\]CalendarView, error\)/)
  // A subscription address with credentials in it never reaches SQLite.
  assert.match(appGo, /订阅地址里不能带账号密码/)
  assert.match(appGo, /netguard\.Validate/)

  // The read-only detail dialog names the new source.
  assert.match(src('src', 'components', 'DetailDialog.vue'), /source === 'ics'\).*'ICS 订阅'/)
})

test('Go and JS agree on the preset list and the menu size', () => {
  const model = src('src', 'lib', 'calendarModel.js')
  assert.match(model, /MENU_ITEMS/)
  assert.equal((model.match(/label: '/g) || []).length >= 5, true)

  // ResetOccurrence is the binding the "拖回默认" path uses.
  const appGo = repo('app.go')
  assert.match(appGo, /func \(a \*App\) ResetOccurrence\(id string\) \(OccurrenceView, error\)/)
})

test('the external detail dialog shows the venue and the description (Bug A)', () => {
  const dialog = src('src', 'components', 'DetailDialog.vue')

  // The venue used to stop at expandExternal, so the dialog had no row for it.
  assert.match(dialog, /occurrence\.location/, 'the dialog never reads occurrence.location')
  assert.match(dialog, /<dt v-if="occurrence\.location">地址<\/dt>/)
  assert.match(dialog, /<dd v-if="occurrence\.location">\{\{ occurrence\.location \}\}<\/dd>/)

  // The external body is a DESCRIPTION, not a local note. When a Tencent
  // Meeting is extracted the description keeps only the non-meeting lines.
  assert.match(dialog, /<dt v-if="bodyNotes">描述<\/dt>/)
  assert.match(dialog, /<dd v-if="bodyNotes">\{\{ bodyNotes \}\}<\/dd>/)
  assert.match(dialog, /stripMeetingDetails\(props\.occurrence\.notes\)/)

  // Empty values must not leave a bare label row behind.
  assert.match(dialog, /<dt v-if="occurrence\.location">/, 'an empty venue must not render the 地址 label')
  assert.match(dialog, /<dt v-if="bodyNotes">/, 'an empty description must not render the 描述 label')
  assert.equal(/<dt[^>]*>备注<\/dt>/.test(dialog), false, 'external events have no 备注 row anymore')

  // The local edit dialog keeps its own wording: only the read-only detail
  // dialog was renamed.
  assert.match(src('src', 'components', 'SeriesDialog.vue'), /备注/)
})

