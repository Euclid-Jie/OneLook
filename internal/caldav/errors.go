// Package caldav implements the read-only CalDAV surface used to display
// external calendars and a strictly separated write surface for iCloud's
// "Sp Sync" calendar.
//
// Hard boundaries:
//   - ReadClient can only issue PROPFIND / REPORT / GET. It has no write API and
//     refuses any other method at runtime.
//   - WriteClient only ever touches the single configured iCloud write calendar
//     and only resources whose UID starts with "onelook-".
//   - the write client never reads Sp Sync as a display source: the only extra
//     request it may make is a single-resource etag probe (PROPFIND Depth:0)
//     after a 412 or a missing resource.
package caldav

import (
	"errors"
	"fmt"
	"net/http"
)

// Sentinel errors mapped from HTTP status codes and transport failures.
var (
	ErrAuth          = errors.New("caldav: authentication failed")
	ErrForbidden     = errors.New("caldav: forbidden")
	ErrNotFound      = errors.New("caldav: not found")
	ErrConflict      = errors.New("caldav: precondition failed")
	ErrServer        = errors.New("caldav: server error")
	ErrTimeout       = errors.New("caldav: request timed out")
	ErrMalformed     = errors.New("caldav: malformed response")
	ErrRedirect      = errors.New("caldav: too many redirects")
	ErrWriteBoundary = errors.New("caldav: write boundary violation")
	ErrTarget        = errors.New("caldav: wrong calendar target")
	ErrUID           = errors.New("caldav: rejected UID")
	ErrConfig        = errors.New("caldav: invalid configuration")
)

// ErrAllDeleted means a calendar-query listed resources but every single
// per-resource GET answered 404. It is NOT a failure of the round: it is the
// signal the sync layer turns into "列表全部 404，保留旧缓存".
var ErrAllDeleted = errors.New("caldav: every listed resource answered 404")

// StatusError is the structured form of an HTTP status failure. It keeps the
// sentinel of statusError reachable through errors.Is and lets the sync layer
// recognise the one status class that may degrade to a per-calendar warning
// (a read-only collection the server refuses to REPORT) without matching on
// error strings.
//
// URL is already redacted (no credentials, no query) and is safe to log.
type StatusError struct {
	Method string
	URL    string
	Status int
	// Err is the sentinel of the status class (ErrAuth, ErrNotFound, ...); nil
	// for a status OneLook does not map (e.g. 409).
	Err error
}

func (e *StatusError) Error() string {
	base := fmt.Sprintf("caldav: %s %s: HTTP %d", e.Method, e.URL, e.Status)
	if e.Err == nil {
		return "caldav: unexpected status: " + base
	}
	return e.Err.Error() + ": " + base
}

// Unwrap keeps errors.Is(err, ErrNotFound) working where only the class matters.
func (e *StatusError) Unwrap() error { return e.Err }

// IsCollectionReadDenied reports whether err is a 400/403/404 answer to the
// REPORT that refreshes a read-only calendar collection.
//
// This is the degradation of the collection REPORT: a server may simply refuse to
// list one collection (WeCom answers 404 for some calendars) while the rest of
// the round is fine. Everything else stays an error: 401, 5xx, transport
// failures, malformed bodies, resource-level GETs, discovery and every write.
// (The per-resource GET has its own, narrower degradation — ErrAllDeleted — and
// a single 404 there is a deletion, not a degradation at all.)
func IsCollectionReadDenied(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) || se == nil {
		return false
	}
	if se.Method != MethodReport {
		return false
	}
	switch se.Status {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound:
		return true
	}
	return false
}

// AllDeletedError is the structured form of ErrAllDeleted: the listing returned
// Listed resources and every one of them was gone (HTTP 404) on the per-resource
// GET. WeCom uses "404 on the single-resource GET" to mean "this event was
// deleted", so a listing whose whole body disappeared in one round is far more
// likely a stale listing than N simultaneous deletions — the caller keeps the
// previous cache instead of pruning the calendar away.
type AllDeletedError struct {
	// Listed is the number of resources the calendar-query returned and that
	// were then fetched one by one.
	Listed int
}

func (e *AllDeletedError) Error() string {
	return fmt.Sprintf("%s: calendar-query listed %d resource(s) but every GET got HTTP %d",
		ErrAllDeleted, e.Listed, http.StatusNotFound)
}

// Unwrap keeps errors.Is(err, ErrAllDeleted) working.
func (e *AllDeletedError) Unwrap() error { return ErrAllDeleted }

// statusError converts a non-success HTTP status into a structured error.
// The message never contains credentials.
func statusError(method, url string, resp *http.Response) error {
	if resp == nil {
		return fmt.Errorf("caldav: %s %s: no response", method, redactURL(url))
	}
	se := &StatusError{Method: method, URL: redactURL(url), Status: resp.StatusCode}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		se.Err = ErrAuth
	case resp.StatusCode == http.StatusForbidden:
		se.Err = ErrForbidden
	case resp.StatusCode == http.StatusNotFound:
		se.Err = ErrNotFound
	case resp.StatusCode == http.StatusPreconditionFailed:
		se.Err = ErrConflict
	case resp.StatusCode >= 500:
		se.Err = ErrServer
	}
	return se
}
