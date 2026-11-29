package caldav

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// WriteUIDPrefix is the only UID namespace OneLook may create or modify.
const WriteUIDPrefix = "onelook-"

// ForbiddenUIDPrefix is the legacy SP plugin namespace. OneLook never touches
// those events (PLAN 9.3 / 10).
const ForbiddenUIDPrefix = "sp-"

// PutResult reports what the write client did.
type PutResult struct {
	Href    string
	ETag    string
	Created bool
	// Retried is true when the 412 recovery path ran exactly once.
	Retried bool
}

// WriteClient writes expanded occurrences into the single configured iCloud
// calendar. It is a physically separate type from ReadClient so a read path can
// never accidentally write (PLAN 1/6.1).
type WriteClient struct {
	doer     *httpDoer
	calendar *url.URL
}

// allowedWriteMethods is the complete verb set of the write path. REPORT is
// deliberately absent: Phase 2 reads the write calendar back through PROPFIND
// Depth:1 (href + getetag only) and never requests calendar-data (PLAN 5.4).
// PROPFIND also serves the single-resource etag probe after a 412 and the 404
// confirmation of a suspected phone deletion.
var allowedWriteMethods = map[string]bool{
	http.MethodPut:    true,
	http.MethodDelete: true,
	MethodPropfind:    true,
}

// NewWriteClient builds a write client for ONE iCloud calendar.
func NewWriteClient(source Source, calendarURL string, creds Credentials, opts ...Option) (*WriteClient, error) {
	if source != SourceICloud {
		return nil, fmt.Errorf("%w: writes are only allowed to iCloud (got %q)", ErrTarget, source)
	}
	trimmed := strings.TrimSpace(calendarURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty write calendar URL", ErrConfig)
	}
	if err := validateTransportURL(trimmed); err != nil {
		return nil, err
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfig, err)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%w: write calendar URL must not carry query/fragment", ErrConfig)
	}
	if strings.Contains(u.Path, "..") {
		return nil, fmt.Errorf("%w: write calendar URL must not contain '..'", ErrConfig)
	}
	// The collection form is canonical from here on: every request and every
	// resource href is built from calendarPrefix(), which needs the trailing
	// slash.
	normalized, err := normalizeCollectionURL(trimmed)
	if err != nil {
		return nil, err
	}
	calendar, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfig, err)
	}
	cfg := newClientConfig(opts)
	return &WriteClient{
		doer:     newHTTPDoer(cfg, creds, allowedWriteMethods),
		calendar: calendar,
	}, nil
}

// CalendarURL returns the fixed write target.
func (w *WriteClient) CalendarURL() string { return w.calendar.String() }

// calendarPrefix is the URL prefix every written resource must stay under.
func (w *WriteClient) calendarPrefix() string {
	return strings.TrimRight(w.calendar.String(), "/") + "/"
}

// Href builds the resource URL of one occurrence (PLAN 5.2: <uid>.ics under the
// write calendar).
func (w *WriteClient) Href(uid string) (string, error) {
	if err := validateWriteUID(uid); err != nil {
		return "", err
	}
	return w.calendarPrefix() + url.PathEscape(uid) + ".ics", nil
}

// Put writes one occurrence. etag may be empty (creation / force overwrite).
// A 412 triggers exactly one etag probe plus one retry; a second 412 is returned
// as ErrConflict so the caller keeps dirty=1 and records the conflict.
func (w *WriteClient) Put(ctx context.Context, uid, body, etag string) (PutResult, error) {
	if err := validateWriteUID(uid); err != nil {
		return PutResult{}, err
	}
	if strings.TrimSpace(body) == "" {
		return PutResult{}, fmt.Errorf("%w: empty ICS body", ErrConfig)
	}
	href, err := w.Href(uid)
	if err != nil {
		return PutResult{}, err
	}

	res, err := w.putOnce(ctx, href, body, etag)
	if err == nil {
		return w.result(res, href, false), nil
	}
	if !errors.Is(err, ErrConflict) {
		return PutResult{}, err
	}

	newETag, probeErr := w.ProbeETag(ctx, href)
	switch {
	case errors.Is(probeErr, ErrNotFound):
		newETag = "" // resource disappeared: plain create
	case probeErr != nil:
		return PutResult{}, fmt.Errorf("%w: etag probe failed: %v", ErrConflict, probeErr)
	}

	res, err = w.putOnce(ctx, href, body, newETag)
	if err != nil {
		return PutResult{}, err
	}
	return w.result(res, href, true), nil
}

func (w *WriteClient) putOnce(ctx context.Context, href, body, etag string) (*httpResult, error) {
	if err := w.validateHref(href); err != nil {
		return nil, err
	}
	return w.request(ctx, http.MethodPut, href, []byte(body), etag, "")
}

// Delete removes one occurrence. 404 counts as success (idempotent delete) and a
// 412 gets the same single probe+retry treatment as PUT.
func (w *WriteClient) Delete(ctx context.Context, uid, href, etag string) error {
	if err := validateWriteUID(uid); err != nil {
		return err
	}
	if strings.TrimSpace(href) == "" {
		built, err := w.Href(uid)
		if err != nil {
			return err
		}
		href = built
	}
	if err := w.validateHref(href); err != nil {
		return err
	}

	err := w.deleteOnce(ctx, href, etag)
	if err == nil || errors.Is(err, ErrNotFound) {
		return nil
	}
	if !errors.Is(err, ErrConflict) {
		return err
	}

	newETag, probeErr := w.ProbeETag(ctx, href)
	if errors.Is(probeErr, ErrNotFound) {
		return nil // already gone
	}
	if probeErr != nil {
		return fmt.Errorf("%w: etag probe failed: %v", ErrConflict, probeErr)
	}
	err = w.deleteOnce(ctx, href, newETag)
	if err == nil || errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

func (w *WriteClient) deleteOnce(ctx context.Context, href, etag string) error {
	_, err := w.request(ctx, http.MethodDelete, href, nil, etag, "")
	return err
}

// ProbeETag reads getetag of ONE resource with PROPFIND Depth:0.
//
// It also serves the 404 confirmation of the Phase 2 read-back (PLAN 5.4 rule
// 3); its result must never be turned into display data.
func (w *WriteClient) ProbeETag(ctx context.Context, href string) (string, error) {
	if err := w.validateHref(href); err != nil {
		return "", err
	}
	res, err := w.request(ctx, MethodPropfind, href, []byte(propfindETagBody), "", "0")
	if err != nil {
		return "", err
	}
	if res.status != http.StatusMultiStatus && res.status != http.StatusOK {
		return "", statusError(MethodPropfind, res.url, &http.Response{StatusCode: res.status})
	}
	ms, err := parseMultiStatus(res.body)
	if err != nil {
		return "", err
	}
	for _, r := range ms.Responses {
		for _, ps := range r.Propstats {
			if ps.Status != "" && !isSuccessStatus(ps.Status) {
				continue
			}
			if v := strings.TrimSpace(ps.Prop.GetETag); v != "" {
				return v, nil
			}
		}
	}
	return "", nil
}

// -------------------------------------------------- read-back of the write path

// ResourceETag is one resource the write calendar listed (PLAN 5.4).
// It carries no calendar-data: only the href and the getetag property.
type ResourceETag struct {
	Href string
	ETag string
}

// ResourceETags enumerates the write calendar with ONE PROPFIND Depth:1 that
// asks for getetag only (never calendar-data, PLAN 5.4).
//
// The result is the raw presence list of the calendar; deciding what a missing
// resource means is the caller's job (internal/sync/readback.go).
//
// The call is strict on purpose: an unparsable body, a non-207 answer or a
// response without any successful propstat is an error, because a partial list
// would look exactly like a phone-side deletion.
func (w *WriteClient) ResourceETags(ctx context.Context) ([]ResourceETag, error) {
	// Same canonical collection form as the read path: the Depth:1 PROPFIND must
	// carry the trailing slash.
	collection, err := normalizeCollectionURL(w.calendar.String())
	if err != nil {
		return nil, err
	}
	res, err := w.request(ctx, MethodPropfind, collection, []byte(propfindETagBody), "", "1")
	if err != nil {
		return nil, err
	}
	if res.status != http.StatusMultiStatus {
		return nil, fmt.Errorf("%w: PROPFIND Depth:1 answered %d instead of 207", ErrMalformed, res.status)
	}
	ms, err := parseMultiStatus(res.body)
	if err != nil {
		return nil, err
	}
	base := mustParseURL(res.url)
	collectionKey := pathKey(collection)
	out := make([]ResourceETag, 0, len(ms.Responses))
	for _, r := range ms.Responses {
		href, err := resolveHref(base, r.Href)
		if err != nil {
			return nil, err
		}
		if pathKey(href) == collectionKey {
			continue // the calendar collection itself
		}
		etag, ok := responseETag(r)
		if !ok {
			return nil, fmt.Errorf("%w: %s carries no successful propstat", ErrMalformed, redactURL(href))
		}
		out = append(out, ResourceETag{Href: href, ETag: etag})
	}
	return out, nil
}

// responseETag returns the etag of one multistatus response and whether it had a
// successful propstat at all (a 404 propstat means the listing is incomplete).
func responseETag(r response) (string, bool) {
	etag := ""
	ok := false
	for _, ps := range r.Propstats {
		if ps.Status != "" && !isSuccessStatus(ps.Status) {
			continue
		}
		ok = true
		if v := strings.TrimSpace(ps.Prop.GetETag); v != "" {
			etag = v
		}
	}
	return etag, ok
}

// pathKey normalises a DAV href to a comparable path: the query and fragment are
// dropped and percent escapes are decoded, so "%40local" and "@local" match.
func pathKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	p := u.Path
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	return strings.TrimSuffix(p, "/")
}

func (w *WriteClient) result(res *httpResult, href string, retried bool) PutResult {
	return PutResult{
		Href:    href,
		ETag:    strings.TrimSpace(res.header.Get("ETag")),
		Created: res.status == http.StatusCreated,
		Retried: retried,
	}
}

// ------------------------------------------------------------- request layer

// request performs one write/probe request and maps non-2xx statuses.
func (w *WriteClient) request(ctx context.Context, method, href string, body []byte, etag, depth string) (*httpResult, error) {
	contentType := ""
	if method == http.MethodPut {
		contentType = "text/calendar; charset=utf-8"
	} else if len(body) > 0 {
		contentType = "application/xml; charset=utf-8"
	}
	extra := map[string]string{"If-Match": etag}
	res, err := w.doer.doWithHeaders(ctx, method, href, depth, body, contentType, extra)
	if err != nil {
		return nil, err
	}
	switch {
	case res.status >= 200 && res.status < 300:
		return res, nil
	case res.status == http.StatusNotFound:
		return res, fmt.Errorf("%w: %s %s", ErrNotFound, method, redactURL(href))
	default:
		return res, statusError(method, res.url, &http.Response{StatusCode: res.status})
	}
}

// validateHref refuses any URL outside the configured write calendar.
func (w *WriteClient) validateHref(href string) error {
	u, err := url.Parse(href)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTarget, err)
	}
	abs := w.calendar.ResolveReference(u).String()
	if !strings.HasPrefix(abs, w.calendarPrefix()) {
		return fmt.Errorf("%w: %s is not inside the write calendar", ErrTarget, redactURL(href))
	}
	if strings.Contains(u.Path, "..") {
		return fmt.Errorf("%w: %s escapes the write calendar", ErrTarget, redactURL(href))
	}
	return nil
}

// validateWriteUID enforces the onelook- namespace and blocks path tricks.
func validateWriteUID(uid string) error {
	u := strings.TrimSpace(uid)
	switch {
	case u == "":
		return fmt.Errorf("%w: empty UID", ErrUID)
	case strings.HasPrefix(u, ForbiddenUIDPrefix):
		return fmt.Errorf("%w: %q belongs to the legacy SP plugin; OneLook never writes it", ErrUID, u)
	case !strings.HasPrefix(u, WriteUIDPrefix):
		return fmt.Errorf("%w: %q does not start with %q", ErrUID, u, WriteUIDPrefix)
	case strings.ContainsAny(u, "/\\?#% \r\n\t"):
		return fmt.Errorf("%w: %q contains an illegal character", ErrUID, u)
	case strings.Contains(u, ".."):
		return fmt.Errorf("%w: %q contains '..'", ErrUID, u)
	case hasControlByte(u):
		return fmt.Errorf("%w: %q contains a control character", ErrUID, u)
	}
	return nil
}

// hasControlByte rejects NUL and friends: they would truncate paths or header
// values somewhere deeper in the stack.
func hasControlByte(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
