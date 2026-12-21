// Tencent Meeting detection in imported iCloud/WeCom descriptions.
//
// The detail dialog only shows the meeting number and the password, and the
// "加入会议" button hands a wemeet:// URL to the desktop client. The parser is
// pure, so every shape below is pinned without a browser.

import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join } from 'node:path'

import {
  EMPTY_MEETING,
  WEMEET_PREFIX,
  digitsOnly,
  formatMeetingCode,
  isTencentMeeting,
  parseTencentMeeting,
  stripMeetingDetails,
} from '../src/lib/meetingModel.js'

const here = dirname(fileURLToPath(import.meta.url))
const src = (...parts) => readFileSync(join(here, '..', ...parts), 'utf8')
const repo = (...parts) => readFileSync(join(here, '..', '..', ...parts), 'utf8')

test('the official iCloud copy line reduces to number and password', () => {
  const meeting = parseTencentMeeting(
    '#腾讯会议：299-294-644\n点击链接直接加入会议：https://meeting.tencent.com/dm/AbCdEf123',
  )
  assert.equal(meeting.found, true)
  assert.equal(meeting.code, '299294644')
  assert.equal(meeting.codeLabel, '299-294-644')
  assert.equal(meeting.password, '')
  assert.equal(meeting.joinURL, `${WEMEET_PREFIX}299294644`)

  const withPassword = parseTencentMeeting('腾讯会议号：739 761 8085\n密码：1234')
  assert.equal(withPassword.code, '7397618085')
  assert.equal(withPassword.codeLabel, '739-761-8085')
  assert.equal(withPassword.password, '1234')
  assert.equal(withPassword.joinURL, `${WEMEET_PREFIX}7397618085`)
})

test('labels in every shape are understood', () => {
  const cases = [
    '腾讯会议: 123456789',
    '腾讯会议号：123456789',
    '腾讯会议 Meeting ID：123 456 789',
    '#腾讯会议：123-456-789',
  ]
  for (const text of cases) {
    const meeting = parseTencentMeeting(text)
    assert.equal(meeting.found, true, `not detected: ${text}`)
    assert.equal(meeting.code, '123456789', `wrong code: ${text}`)
  }

  // A grouped number without a label still works inside a Tencent description.
  assert.equal(parseTencentMeeting('腾讯会议，请拨 123-456-789').code, '123456789')
  // A bare number is only trusted next to a password (phone numbers exist).
  assert.equal(parseTencentMeeting('腾讯会议 13800138000').code, '')
  assert.equal(parseTencentMeeting('腾讯会议 13800138000 密码 8888').code, '13800138000')
})

test('a Tencent invite link alone is joinable, a phone number is not', () => {
  const link = parseTencentMeeting('via Tencent Meeting https://meeting.tencent.com/dm/XyZ_123?from=mail')
  assert.equal(link.found, true)
  assert.equal(link.code, '')
  assert.equal(link.joinURL, 'https://meeting.tencent.com/dm/XyZ_123')

  assert.deepEqual(parseTencentMeeting(''), EMPTY_MEETING)
  assert.deepEqual(parseTencentMeeting(null, undefined, 42), EMPTY_MEETING)
  // Other platforms must not be dressed up as Tencent Meeting.
  assert.deepEqual(parseTencentMeeting('Zoom 会议号：123 456 7890 密码：1234'), EMPTY_MEETING)
  assert.deepEqual(parseTencentMeeting('飞书会议 https://vc.feishu.cn/j/123456789'), EMPTY_MEETING)
  // 腾讯会议 without any joinable value stays empty.
  assert.deepEqual(parseTencentMeeting('腾讯会议，地点见群公告'), EMPTY_MEETING)
})

test('the meeting number formatting and digit extraction never invent a code', () => {
  assert.equal(digitsOnly('299-294-644'), '299294644')
  assert.equal(digitsOnly(null), '')
  assert.equal(formatMeetingCode('299294644'), '299-294-644')
  assert.equal(formatMeetingCode('7397618085'), '739-761-8085')
  assert.equal(formatMeetingCode('12'), '')
  assert.equal(formatMeetingCode('1234567890123'), '')
  assert.equal(formatMeetingCode(''), '')

  // A password equal to the meeting number is not repeated as a password.
  const same = parseTencentMeeting('腾讯会议号：123456789 密码：123456789')
  assert.equal(same.code, '123456789')
  assert.equal(same.password, '')
})

test('the raw description loses the meeting lines but keeps the agenda', () => {
  const description =
    '请提前 5 分钟准备。\n#腾讯会议：299-294-644\n入会密码：1234\n点击链接直接加入会议：https://meeting.tencent.com/dm/AbC\n议程：季度预算'
  assert.equal(stripMeetingDetails(description), '请提前 5 分钟准备。\n议程：季度预算')
  // Meeting-only copy leaves nothing at all.
  assert.equal(stripMeetingDetails('#腾讯会议：299-294-644\n密码：1234'), '')
  assert.equal(stripMeetingDetails(null), '')
  assert.equal(stripMeetingDetails('普通备注保留'), '普通备注保留')
})

test('isTencentMeeting answers for a whole occurrence, not just a string', () => {
  assert.equal(isTencentMeeting({ title: '周会', notes: '#腾讯会议：299-294-644' }), true)
  // The location can carry the invite on iCloud exports.
  assert.equal(
    isTencentMeeting({ title: '周会', location: 'https://meeting.tencent.com/dm/AbC123' }),
    true,
  )
  assert.equal(isTencentMeeting({ title: '更新净值', notes: '无' }), false)
  assert.equal(isTencentMeeting(null), false)
  assert.equal(isTencentMeeting(undefined, 42), false)

  // The week-view icon and the dialog read the same parse: a slip never shows
  // the camera for an event whose dialog would have no meeting block.
  const calendar = src('src', 'lib', 'calendarModel.js')
  assert.match(calendar, /isTencentMeeting\(occurrence\)/)
  assert.match(calendar, /class="ol-chip-meeting"/)
  const css = src('src', 'styles.css')
  assert.match(css, /\.ol-chip-meeting svg \{[^}]*width: 9px/)
  // The camera wears Tencent blue (lighter in the dark theme), not the ink grey.
  assert.match(css, /--ol-meeting: #2e7cf6/)
  assert.match(css, /\.ol-chip-meeting \{[^}]*color: var\(--ol-meeting\)/)
})

test('the meeting block wires the parse, the copy and the join binding', () => {
  const block = src('src', 'components', 'MeetingBlock.vue')
  assert.match(block, /parseTencentMeeting/)
  assert.match(block, /data-testid="meeting-block"/)
  assert.match(block, /data-testid="meeting-join"/)
  assert.match(block, /meeting\.codeLabel/)
  assert.match(block, /meeting\.password/)
  assert.match(block, /store\.joinMeeting\(meeting\.value\.joinURL\)/)
  assert.match(block, /navigator\.clipboard/)

  // Shared by the read-only detail dialog AND the local plan dialogs: a plan
  // created from a pasted invitation carries the meeting in its notes.
  const detail = src('src', 'components', 'DetailDialog.vue')
  assert.match(detail, /<MeetingBlock/)
  assert.match(detail, /parseTencentMeeting/)
  assert.match(detail, /bodyNotes/)
  assert.match(detail, /stripMeetingDetails/)
  for (const local of ['SeriesDialog.vue', 'OccurrenceDialog.vue']) {
    const dialog = src('src', 'components', local)
    assert.match(dialog, /import MeetingBlock from '\.\/MeetingBlock\.vue'/, `${local} must import MeetingBlock`)
    assert.match(dialog, /<MeetingBlock/, `${local} must render the meeting block`)
    assert.match(dialog, /:notes="(draft|occurrence)\.notes"/, `${local} must pass the notes`)
  }
  // A local plan has no separate location column: the title/notes carry it.
  const series = src('src', 'components', 'SeriesDialog.vue')
  assert.match(series, /:notes="draft\.notes" :title="draft\.title"/)

  const store = src('src', 'stores', 'planner.js')
  assert.match(store, /async joinMeeting\(url\)[\s\S]{0,120}OpenMeetingURL/)
  assert.match(store, /invoke\('SetCalendarColor'/)
  assert.match(store, /invoke\('ListSeries'/)

  // The Go side rebuilds the URL before the shell sees it.
  const app = repo('meeting.go')
  assert.match(app, /func \(a \*App\) OpenMeetingURL\(raw string\) error/)
  assert.match(app, /weMeetJoinPrefix/)
  assert.match(app, /buildJoinURL\(raw\)/)
  assert.match(app, /meetingCodeDigits/)
})
