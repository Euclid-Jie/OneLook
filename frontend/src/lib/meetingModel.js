// Tencent Meeting detection for imported calendar events.
//
// iCloud descriptions usually look like one of these:
//
//   #腾讯会议：299-294-644
//   腾讯会议号：739 761 8085  密码：1234
//   点击链接入会：https://meeting.tencent.com/dm/AbCdEf123
//
// The dialog shows only the meeting number and the password, and offers one
// button that hands a validated wemeet:// URL to the desktop client. Parsing
// stays pure so the shapes above are pinned by tests.

export const WEMEET_PREFIX = 'wemeet://page/inmeeting?meeting_code='

const TENCENT_MARKER = /腾讯会议|wemeet|meeting\.tencent\.com|voov\s*meeting/i
const INVITE_LINK = /https?:\/\/meeting\.tencent\.com\/(?:dm|j)\/[A-Za-z0-9_-]+/i
// A labelled number wins over a bare one: "会议号：…", "会议 ID：…", "#腾讯会议：…".
const LABELLED_CODE =
  /(?:腾讯会议号|会议号|会议\s*(?:ID|id)|Meeting\s*ID)\s*[:：]?\s*((?:\d[\s-]?){9,11})/i
// "腾讯会议：123456789" needs the colon: without it, a phone number after the
// product name would be read as a meeting code.
const TITLE_CODE = /腾讯会议\s*[:：]\s*((?:\d[\s-]?){9,11})/i
const HEADER_CODE = /#\s*腾讯会议\s*[:：]\s*((?:\d[\s-]?){9,11})/i
// A grouped number (123-456-789) is unmistakable; a bare 9-11 digit number is
// only trusted when a password is present, so a phone number in the description
// is never mistaken for a meeting.
const GROUPED_CODE = /(?<!\d)(\d{3}[- ]\d{3}[- ]\d{3,4})(?!\d)/
const BARE_CODE = /(?<!\d)(\d{9,11})(?!\d)/
const PASSWORD = /(?:入会密码|会议密码|密码|Password)\s*[:：]?\s*([0-9A-Za-z]{1,12})/i

export const EMPTY_MEETING = Object.freeze({
  found: false,
  code: '',
  codeLabel: '',
  password: '',
  link: '',
  joinURL: '',
})

// digitsOnly strips the grouping (space / dash) from a meeting number.
export function digitsOnly(value) {
  return String(value === null || value === undefined ? '' : value).replace(/\D+/g, '')
}

// formatMeetingCode groups the digits the way Tencent Meeting displays them:
// 123-456-789 / 739-761-8085.
export function formatMeetingCode(value) {
  const digits = digitsOnly(value)
  if (digits.length < 6 || digits.length > 12) return ''
  const groups = []
  let index = 0
  while (index < digits.length) {
    const size = groups.length === 2 ? digits.length - index : 3
    groups.push(digits.slice(index, index + size))
    index += size
  }
  return groups.join('-')
}

// stripMeetingDetails removes the meeting lines from a description, so the
// dialog can show the meeting number + password once and keep the rest (agenda,
// preparation notes) as the description.
export function stripMeetingDetails(text) {
  if (typeof text !== 'string') return ''
  const kept = text
    .split(/[\r\n]+/)
    .map((line) => line.trim())
    .filter((line) => {
      if (!line) return false
      if (TENCENT_MARKER.test(line)) return false
      if (INVITE_LINK.test(line)) return false
      if (/会议号|入会密码|会议密码|密码\s*[:：]|meeting\s*id/i.test(line)) return false
      if (/wemeet/i.test(line)) return false
      return true
    })
  return kept.join('\n').trim()
}

// isTencentMeeting is the week-view question: does this occurrence come with a
// meeting number or invite link? The chip icon and the detail dialog must agree,
// so both go through parseTencentMeeting.
export function isTencentMeeting(occurrence) {
  if (!occurrence) return false
  return parseTencentMeeting(occurrence.notes, occurrence.location, occurrence.title).found
}

// parseTencentMeeting reads description / location / title text. Anything that
// is not clearly a Tencent Meeting (no marker, or no number/link) stays empty,
// so a Zoom or Feishu invite is never dressed up as a Tencent one.
export function parseTencentMeeting(...inputs) {
  const text = inputs
    .filter((value) => typeof value === 'string' && value.trim() !== '')
    .join('\n')
  if (!text || !TENCENT_MARKER.test(text)) return EMPTY_MEETING

  const linkMatch = text.match(INVITE_LINK)
  const link = linkMatch ? linkMatch[0] : ''

  let rawCode = ''
  const labelled = text.match(LABELLED_CODE) || text.match(TITLE_CODE) || text.match(HEADER_CODE)
  if (labelled) rawCode = labelled[1]
  const passwordMatch = text.match(PASSWORD)
  const password = passwordMatch ? passwordMatch[1] : ''
  if (!rawCode) {
    const grouped = text.match(GROUPED_CODE)
    if (grouped) rawCode = grouped[1]
    else if (password) {
      const bare = text.match(BARE_CODE)
      if (bare) rawCode = bare[1]
    }
  }

  const code = digitsOnly(rawCode)
  const validCode = code.length >= 6 && code.length <= 12 ? code : ''
  if (!validCode && !link) return EMPTY_MEETING

  return {
    found: true,
    code: validCode,
    codeLabel: formatMeetingCode(validCode),
    // A number that only repeats the meeting number is not a password.
    password: password && password !== validCode ? password : '',
    link,
    joinURL: validCode ? `${WEMEET_PREFIX}${validCode}` : link,
  }
}
