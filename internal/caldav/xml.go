package caldav

import (
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
)

// DAV multistatus document (only the parts OneLook uses).
type multiStatus struct {
	XMLName   xml.Name   `xml:"DAV: multistatus"`
	Responses []response `xml:"DAV: response"`
}

type response struct {
	Href      string     `xml:"DAV: href"`
	Propstats []propstat `xml:"DAV: propstat"`
}

type propstat struct {
	Status string `xml:"DAV: status"`
	Prop   prop   `xml:"DAV: prop"`
}

type prop struct {
	DisplayName  string       `xml:"DAV: displayname"`
	ResourceType resourceType `xml:"DAV: resourcetype"`
	// CalendarColor is the calendarserver.org spelling (CalendarServer,
	// Nextcloud, ...). AppleCalendarColor is the one iCloud actually answers
	// with; asking for both is the only way to get a colour from every server.
	CalendarColor        string   `xml:"http://calendarserver.org/ns/ calendar-color"`
	AppleCalendarColor   string   `xml:"http://apple.com/ns/ical/ calendar-color"`
	CurrentUserPrincipal hrefProp `xml:"DAV: current-user-principal"`
	CalendarHomeSet      hrefProp `xml:"urn:ietf:params:xml:ns:caldav calendar-home-set"`
	GetETag              string   `xml:"DAV: getetag"`
	CalendarData         string   `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
}

type hrefProp struct {
	Href string `xml:"DAV: href"`
}

type resourceType struct {
	Collection *struct{} `xml:"DAV: collection"`
	Calendar   *struct{} `xml:"urn:ietf:params:xml:ns:caldav calendar"`
}

func (r resourceType) isCalendar() bool { return r.Calendar != nil }

// parseMultiStatus decodes a multistatus body; a body that is not XML yields
// ErrMalformed instead of a panic.
func parseMultiStatus(body []byte) (*multiStatus, error) {
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil, fmt.Errorf("%w: empty body", ErrMalformed)
	}
	var ms multiStatus
	if err := xml.Unmarshal(body, &ms); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if ms.XMLName.Local != "multistatus" {
		return nil, fmt.Errorf("%w: root element %q is not multistatus", ErrMalformed, ms.XMLName.Local)
	}
	return &ms, nil
}

// resolveHref resolves a DAV href against the request URL.
func resolveHref(base *url.URL, href string) (string, error) {
	href = strings.TrimSpace(href)
	if href == "" {
		return "", fmt.Errorf("%w: empty href", ErrMalformed)
	}
	ref, err := url.Parse(href)
	if err != nil {
		return "", fmt.Errorf("%w: bad href %q: %v", ErrMalformed, href, err)
	}
	return base.ResolveReference(ref).String(), nil
}

// redactURL strips credentials and query from a URL before logging.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid-url>"
	}
	u.User = nil
	u.RawQuery = ""
	return u.String()
}

// --------------------------------------------------------------- XML bodies

const propfindPrincipalBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:current-user-principal/></d:prop></d:propfind>`

const propfindHomeSetBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
<d:prop><c:calendar-home-set/></d:prop></d:propfind>`

// propfindCalendarsBody asks for the colour under BOTH namespaces: iCloud
// publishes `apple.com/ns/ical` (that is where the Calendar.app colour lives),
// other servers use `calendarserver.org/ns`. A server simply treats the other
// one as an unknown property, so one round trip covers both.
const propfindCalendarsBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/" xmlns:a="http://apple.com/ns/ical/">
<d:prop><d:resourcetype/><d:displayname/><cs:calendar-color/><a:calendar-color/></d:prop></d:propfind>`

// propfindETagBody is the only property set OneLook ever asks the write
// calendar for: getetag. It is used with Depth:0 (single-resource probe after a
// 412 / 404 confirmation) and with Depth:1 (Phase 2 read-back enumeration).
// calendar-data is deliberately absent, so no event body can enter the process
// from Sp Sync (PLAN 5.4).
const propfindETagBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:"><d:prop><d:getetag/></d:prop></d:propfind>`

// calendarQueryBody builds the read REPORT body.
//
// iCloud answers with calendar-data, WeCom only answers with hrefs; both are
// requested here and the caller falls back to a per-resource GET.
func calendarQueryBody(fromUTC, toUTC string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?>
<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">
<d:prop><d:getetag/><c:calendar-data/></d:prop>
<c:filter><c:comp-filter name="VCALENDAR"><c:comp-filter name="VEVENT">
<c:time-range start="%s" end="%s"/>
</c:comp-filter></c:comp-filter></c:filter>
</c:calendar-query>`, fromUTC, toUTC)
}
