package caldav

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
)

// Credentials are CalDAV basic-auth credentials. They are held in memory only
// and never logged (see secret.Redact).
type Credentials struct {
	Username string
	Password string
}

// Option customises a client (tests inject httptest servers).
type Option func(*clientConfig)

type clientConfig struct {
	httpClient    *http.Client
	timeout       time.Duration
	resourceCache map[string]CachedResource
	logf          func(format string, args ...any)
}

// CachedResource is one previously fetched DAV resource: the ETag the server
// listed and the body stored with it. When the current listing reports the same
// ETag, the body is reused instead of downloaded again.
type CachedResource struct {
	ETag string
	Data string
}

// WithResourceCache supplies the per-calendar cache of FetchEvents. Hrefs that
// are not in the map (or whose ETag changed) are downloaded as usual.
// WithLogf mirrors the fetch diagnostics (reused / inline / GET counts) into
// the app log. It is optional; tests leave it nil.
func WithLogf(fn func(format string, args ...any)) Option {
	return func(cfg *clientConfig) {
		cfg.logf = fn
	}
}

func WithResourceCache(cache map[string]CachedResource) Option {
	return func(cfg *clientConfig) {
		cfg.resourceCache = cache
	}
}

// WithHTTPClient injects an HTTP client (used by tests).
func WithHTTPClient(c *http.Client) Option {
	return func(cfg *clientConfig) {
		if c != nil {
			cfg.httpClient = c
		}
	}
}

// WithTimeout overrides the default request timeout.
func WithTimeout(d time.Duration) Option {
	return func(cfg *clientConfig) {
		if d > 0 {
			cfg.timeout = d
		}
	}
}

func newClientConfig(opts []Option) clientConfig {
	cfg := clientConfig{timeout: 30 * time.Second}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.httpClient == nil {
		cfg.httpClient = &http.Client{Timeout: cfg.timeout}
	}
	return cfg
}

// maxBodyBytes caps response bodies so a broken server cannot exhaust memory.
const maxBodyBytes = 8 << 20

// allowedReadMethods is the complete set of verbs the read path may use.
// Anything else is a boundary violation (PLAN 1: never write WeCom, never write
// read-only iCloud calendars).
// DAV verbs are not part of net/http's method constants.
const (
	MethodPropfind = "PROPFIND"
	MethodReport   = "REPORT"
)

var allowedReadMethods = map[string]bool{
	http.MethodGet: true,
	MethodPropfind: true,
	MethodReport:   true,
}

// httpResult is the normalised outcome of one request (after redirects).
type httpResult struct {
	status int
	header http.Header
	body   []byte
	url    string
}

// httpDoer executes requests with basic auth, manual redirect handling and
// deterministic error mapping.
type httpDoer struct {
	client *http.Client
	creds  Credentials
	allow  map[string]bool
}

func newHTTPDoer(cfg clientConfig, creds Credentials, allow map[string]bool) *httpDoer {
	// Copy the client so CheckRedirect does not mutate the caller's value.
	c := *cfg.httpClient
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &httpDoer{client: &c, creds: creds, allow: allow}
}

// do performs one request, following up to 5 redirects while preserving the DAV
// method (PROPFIND/REPORT are not GET-redirectable).
func (d *httpDoer) do(ctx context.Context, method, rawURL, depth string, body []byte, contentType string) (*httpResult, error) {
	return d.doWithHeaders(ctx, method, rawURL, depth, body, contentType, nil)
}

// doWithHeaders is do() plus extra request headers (e.g. If-Match on writes).
func (d *httpDoer) doWithHeaders(ctx context.Context, method, rawURL, depth string, body []byte, contentType string, extra map[string]string) (*httpResult, error) {
	if d.allow != nil && !d.allow[method] {
		return nil, fmt.Errorf("%w: method %s is not allowed on this client", ErrWriteBoundary, method)
	}
	current := rawURL
	for hop := 0; hop < 5; hop++ {
		if err := validateTransportURL(current); err != nil {
			return nil, err
		}
		var reader io.Reader
		if len(body) > 0 {
			reader = strings.NewReader(string(body))
		}
		req, err := http.NewRequestWithContext(ctx, method, current, reader)
		if err != nil {
			return nil, fmt.Errorf("caldav: build request: %w", err)
		}
		if d.creds.Username != "" || d.creds.Password != "" {
			req.SetBasicAuth(d.creds.Username, d.creds.Password)
		}
		if depth != "" {
			req.Header.Set("Depth", depth)
		}
		if len(body) > 0 && contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		req.Header.Set("Accept", "application/xml, text/calendar")
		req.Header.Set("User-Agent", "OneLook/0.1")
		for k, v := range extra {
			if v != "" {
				req.Header.Set(k, v)
			}
		}

		resp, err := d.client.Do(req)
		if err != nil {
			if isTimeout(ctx, err) {
				return nil, fmt.Errorf("%w: %s %s: %v", ErrTimeout, method, redactURL(current), err)
			}
			return nil, fmt.Errorf("caldav: %s %s: %w", method, redactURL(current), err)
		}
		data, readErr := readLimited(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			if isTimeout(ctx, readErr) {
				return nil, fmt.Errorf("%w: %s %s: %v", ErrTimeout, method, redactURL(current), readErr)
			}
			return nil, fmt.Errorf("caldav: read body: %w", readErr)
		}

		switch resp.StatusCode {
		case http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			loc := resp.Header.Get("Location")
			if loc == "" {
				return nil, fmt.Errorf("%w: %s %s: redirect without Location",
					ErrRedirect, method, redactURL(current))
			}
			base, err := url.Parse(current)
			if err != nil {
				return nil, fmt.Errorf("caldav: parse redirect base: %w", err)
			}
			next, err := url.Parse(loc)
			if err != nil {
				return nil, fmt.Errorf("caldav: parse Location %q: %w", loc, err)
			}
			current = base.ResolveReference(next).String()
			continue
		case http.StatusSeeOther:
			// 303 explicitly means "GET this other resource".
			method = http.MethodGet
			body, contentType = nil, ""
			loc := resp.Header.Get("Location")
			if loc == "" {
				return nil, fmt.Errorf("%w: 303 without Location", ErrRedirect)
			}
			base, err := url.Parse(current)
			if err != nil {
				return nil, fmt.Errorf("caldav: parse redirect base: %w", err)
			}
			next, err := url.Parse(loc)
			if err != nil {
				return nil, fmt.Errorf("caldav: parse Location %q: %w", loc, err)
			}
			current = base.ResolveReference(next).String()
			continue
		}
		return &httpResult{status: resp.StatusCode, header: resp.Header, body: data, url: current}, nil
	}
	return nil, fmt.Errorf("%w: gave up after 5 hops from %s", ErrRedirect, redactURL(rawURL))
}

func readLimited(r io.Reader) ([]byte, error) {
	limited := io.LimitReader(r, maxBodyBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if len(data) > maxBodyBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", maxBodyBytes)
	}
	return data, nil
}

func isTimeout(ctx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	if ctx != nil && ctx.Err() != nil {
		return errors.Is(ctx.Err(), context.DeadlineExceeded)
	}
	return false
}

// normalizeCollectionURL returns the canonical form of a calendar COLLECTION
// URL: query and fragment dropped, path terminated by exactly one "/",
// percent escapes kept as they are.
//
// The servers OneLook talks to are shape sensitive (WeCom answers 403 on a bare
// host and needs "/calendar/", iCloud lists collections with a trailing slash),
// so every collection-level request goes through this function. Resource-level
// URLs (the per-event GET href) must NOT be normalized: a resource href is not a
// collection and a trailing slash there points at a different path.
//
// Only the request URL is normalized. The stored calendars.url keeps the form the
// discovery returned, because calendars.id is derived from it (normalizing it
// would register a second row for the same calendar and lose the selection).
func normalizeCollectionURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty collection URL", ErrConfig)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrConfig, err)
	}
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	// RawPath is the escaped path when it differs from Path; both ends must be
	// rewritten together or url.String() would drop the escaping.
	if u.Path == "" {
		u.Path = "/"
		u.RawPath = ""
	} else {
		u.Path = strings.TrimRight(u.Path, "/") + "/"
		if u.RawPath != "" {
			u.RawPath = strings.TrimRight(u.RawPath, "/") + "/"
		}
	}
	return u.String(), nil
}

// validateTransportURL refuses plaintext HTTP to anything but loopback, and
// requires an absolute URL.
func validateTransportURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrConfig, err)
	}
	if u.Host == "" {
		return fmt.Errorf("%w: %q has no host", ErrConfig, redactURL(raw))
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "127.0.0.1" || host == "::1" || host == "localhost" {
			return nil
		}
		return fmt.Errorf("%w: plaintext http is only allowed for loopback (%s)", ErrConfig, host)
	default:
		return fmt.Errorf("%w: unsupported scheme %q", ErrConfig, u.Scheme)
	}
}
