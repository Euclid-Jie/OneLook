// Package feed fetches one subscribed iCalendar feed over plain HTTP(S).
//
// A subscription is a URL the user pastes in Settings (节假日日历、球队赛程、别人
// 共享的 .ics 链接). It is strictly read-only: the only verb this package issues
// is GET, nothing is ever written back, and every hop of a redirect chain is
// re-checked by the transport guard.
//
// The feed's HTTP validators (ETag / Last-Modified) are passed in and sent as
// If-None-Match / If-Modified-Since, so an unchanged feed costs one 304 instead
// of a full body.
package feed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"onelook/internal/netguard"
)

// MaxBodyBytes caps one download at 8 MiB, the same bound the CalDAV client
// uses: a broken or hostile host cannot exhaust memory.
const MaxBodyBytes = 8 << 20

// UserAgent identifies OneLook to the feed host.
const UserAgent = "OneLook/0.1"

// DefaultTimeout is the per-request budget when the caller injects no client.
const DefaultTimeout = 30 * time.Second

// maxHops bounds a redirect chain.
const maxHops = 5

// Fetch errors. They are exported so the sync layer and the "测试订阅" binding can
// stay readable without matching on strings.
var (
	ErrConfig      = errors.New("feed: invalid subscription")
	ErrRedirect    = errors.New("feed: too many redirects")
	ErrNotCalendar = errors.New("feed: response is not an iCalendar body")
	ErrTooLarge    = errors.New("feed: response exceeds the size limit")
	ErrTimeout     = errors.New("feed: request timed out")
)

// StatusError is one non-success HTTP answer.
//
// URL is already redacted (no userinfo, no query): a subscription URL often
// carries its access token in the query, so the raw URL must never be logged,
// stored in last_error or shown in a dialog.
type StatusError struct {
	URL    string
	Status int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("feed: %s answered HTTP %d", e.URL, e.Status)
}

// Request is one download.
type Request struct {
	// URL is the subscription address as the user pasted it.
	URL string
	// ETag and LastModified are the validators of the last successful download;
	// empty means "no cache, please send the whole body".
	ETag         string
	LastModified string
	// Username and Password enable HTTP basic auth for a private feed. They are
	// held in memory only and never logged (the caller keeps them in DPAPI).
	Username string
	Password string
}

// Result is one download outcome. NotModified is set when the host answered 304:
// the caller keeps its cache and only refreshes its bookkeeping.
type Result struct {
	NotModified bool
	Body        string
	// ETag and LastModified are the validators to store for the next round. They
	// fall back to the request's own values when the host answers without them,
	// so a 304 loop can never lose the validator it depends on.
	ETag         string
	LastModified string
}

// Fetch performs one conditional GET. client may be nil (a default 30s client is
// used); the caller's client is copied, never mutated.
func Fetch(ctx context.Context, client *http.Client, req Request) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	target := strings.TrimSpace(req.URL)
	if target == "" {
		return Result{}, fmt.Errorf("%w: empty feed URL", ErrConfig)
	}
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}
	// Copy so CheckRedirect does not mutate the caller's value; redirects are
	// followed by hand so each hop can be re-validated.
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	current := target
	for hop := 0; hop < maxHops; hop++ {
		if err := netguard.Validate(current); err != nil {
			return Result{}, fmt.Errorf("%w: %v", ErrConfig, err)
		}
		resp, err := get(ctx, &c, current, req)
		if err != nil {
			return Result{}, err
		}

		switch resp.status {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
			http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			next, err := redirectTarget(current, resp.location)
			if err != nil {
				return Result{}, err
			}
			current = next
			continue

		case http.StatusNotModified:
			return Result{
				NotModified:  true,
				ETag:         firstNonEmpty(resp.etag, req.ETag),
				LastModified: firstNonEmpty(resp.modified, req.LastModified),
			}, nil

		case http.StatusOK:
		default:
			return Result{}, &StatusError{URL: netguard.Redact(current), Status: resp.status}
		}

		body := string(resp.body)
		if !looksLikeCalendar(body) {
			// A login page, an HTML error page or a JSON quota message: fail with
			// the shape of the problem instead of caching a calendar with 0 events.
			return Result{}, fmt.Errorf("%w: %s", ErrNotCalendar, netguard.Redact(current))
		}
		return Result{
			Body:         body,
			ETag:         resp.etag,
			LastModified: resp.modified,
		}, nil
	}
	return Result{}, fmt.Errorf("%w: gave up after %d hops from %s",
		ErrRedirect, maxHops, netguard.Redact(target))
}

// response is the normalised outcome of one GET.
type response struct {
	status   int
	etag     string
	modified string
	location string
	body     []byte
}

// get performs one GET request. Every error message is built from the REDACTED
// URL, and the inner url.Error is unwrapped so the query token cannot leak
// through its Error() string.
func get(ctx context.Context, client *http.Client, target string, req Request) (response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return response{}, fmt.Errorf("%w: %v", ErrConfig, err)
	}
	if req.Username != "" || req.Password != "" {
		httpReq.SetBasicAuth(req.Username, req.Password)
	}
	httpReq.Header.Set("Accept", "text/calendar, text/plain;q=0.5, */*;q=0.1")
	httpReq.Header.Set("User-Agent", UserAgent)
	if req.ETag != "" {
		httpReq.Header.Set("If-None-Match", req.ETag)
	}
	if req.LastModified != "" {
		httpReq.Header.Set("If-Modified-Since", req.LastModified)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		redacted := netguard.Redact(target)
		if isTimeout(ctx, err) {
			return response{}, fmt.Errorf("%w: GET %s", ErrTimeout, redacted)
		}
		return response{}, fmt.Errorf("feed: GET %s: %v", redacted, innerError(err))
	}
	data, readErr := readLimited(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil {
		if errors.Is(readErr, errTooLarge) {
			return response{}, fmt.Errorf("%w: %s", ErrTooLarge, netguard.Redact(target))
		}
		return response{}, fmt.Errorf("feed: read %s: %v", netguard.Redact(target), readErr)
	}
	return response{
		status:   resp.StatusCode,
		etag:     resp.Header.Get("ETag"),
		modified: resp.Header.Get("Last-Modified"),
		location: resp.Header.Get("Location"),
		body:     data,
	}, nil
}

// errTooLarge is the internal signal of readLimited.
var errTooLarge = errors.New("feed: body too large")

func readLimited(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBodyBytes {
		return nil, errTooLarge
	}
	return data, nil
}

// redirectTarget resolves one Location header against the current URL.
func redirectTarget(current, location string) (string, error) {
	if strings.TrimSpace(location) == "" {
		return "", fmt.Errorf("%w: redirect without Location from %s",
			ErrRedirect, netguard.Redact(current))
	}
	base, err := url.Parse(current)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrConfig, err)
	}
	next, err := url.Parse(location)
	if err != nil {
		return "", fmt.Errorf("%w: bad Location %q from %s", ErrRedirect, location, netguard.Redact(current))
	}
	return base.ResolveReference(next).String(), nil
}

// looksLikeCalendar is a cheap shape check: a feed whose first bytes are HTML or
// JSON is a captive login page, not a calendar.
func looksLikeCalendar(body string) bool {
	return strings.Contains(body, "BEGIN:VCALENDAR")
}

// innerError unwraps url.Error so its URL (which still carries the query token)
// is not part of the message.
func innerError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}

func isTimeout(ctx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	return ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
