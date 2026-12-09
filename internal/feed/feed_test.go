package feed

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const sampleICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//OneLook//test//EN\r\n" +
	"BEGIN:VEVENT\r\nUID:holiday-1\r\nDTSTART;VALUE=DATE:20260101\r\n" +
	"SUMMARY:元旦\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

// newServer starts a loopback feed host. Loopback plaintext http is the one
// transport the guard allows, so tests never need TLS certificates.
func newServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchReturnsBodyAndValidators(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != UserAgent {
			t.Errorf("User-Agent = %q; want %q", got, UserAgent)
		}
		if r.Method != http.MethodGet {
			t.Errorf("method = %s; the subscription path must only GET", r.Method)
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Last-Modified", "Thu, 01 Jan 2026 00:00:00 GMT")
		_, _ = w.Write([]byte(sampleICS))
	})

	res, err := Fetch(context.Background(), srv.Client(), Request{URL: srv.URL + "/holidays.ics"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if res.NotModified {
		t.Fatal("a 200 answer must not be reported as not modified")
	}
	if res.Body != sampleICS {
		t.Fatalf("body = %q; want the served body", res.Body)
	}
	if res.ETag != `"v1"` {
		t.Fatalf("ETag = %q; want the server value", res.ETag)
	}
	if res.LastModified != "Thu, 01 Jan 2026 00:00:00 GMT" {
		t.Fatalf("LastModified = %q", res.LastModified)
	}
}

func TestFetchSendsValidatorsAndHandles304(t *testing.T) {
	var (
		seenNoneMatch  string
		seenSince      string
		seenAuthHeader string
		calls          int
	)
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		seenNoneMatch = r.Header.Get("If-None-Match")
		seenSince = r.Header.Get("If-Modified-Since")
		seenAuthHeader = r.Header.Get("Authorization")
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(sampleICS))
	})

	client := srv.Client()
	first, err := Fetch(context.Background(), client, Request{
		URL: srv.URL + "/feed.ics", Username: "user", Password: "app-password",
	})
	if err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	if first.NotModified {
		t.Fatal("the first fetch has no cache to revalidate")
	}
	if seenAuthHeader == "" {
		t.Fatal("basic auth was not sent although credentials were supplied")
	}

	second, err := Fetch(context.Background(), client, Request{
		URL:          srv.URL + "/feed.ics",
		ETag:         first.ETag,
		LastModified: "Thu, 01 Jan 2026 00:00:00 GMT",
	})
	if err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if !second.NotModified {
		t.Fatal("a 304 answer must set NotModified")
	}
	if second.Body != "" {
		t.Fatalf("a 304 must carry no body, got %q", second.Body)
	}
	if seenNoneMatch != `"v1"` {
		t.Fatalf("If-None-Match = %q; want the stored validator", seenNoneMatch)
	}
	if seenSince == "" {
		t.Fatal("If-Modified-Since was not sent although a validator was supplied")
	}
	// A 304 without a fresh ETag keeps the stored one, or the next round would
	// lose the validator it depends on.
	if second.ETag != `"v1"` {
		t.Fatalf("ETag after 304 = %q; want the request's validator to survive", second.ETag)
	}
	if second.LastModified != "Thu, 01 Jan 2026 00:00:00 GMT" {
		t.Fatalf("LastModified after 304 = %q", second.LastModified)
	}
	if calls != 2 {
		t.Fatalf("calls = %d; want 2", calls)
	}
}

func TestFetchRefusesNonCalendarBody(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><body>请先登录</body></html>"))
	})
	_, err := Fetch(context.Background(), srv.Client(), Request{URL: srv.URL + "/feed.ics"})
	if !errors.Is(err, ErrNotCalendar) {
		t.Fatalf("err = %v; want ErrNotCalendar", err)
	}
}

func TestFetchStatusErrorIsRedacted(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	const token = "secret-feed-token"
	_, err := Fetch(context.Background(), srv.Client(), Request{
		URL: srv.URL + "/private.ics?token=" + token,
	})
	if err == nil {
		t.Fatal("a 401 must be an error")
	}
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v; want a StatusError with 401", err)
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("the query token leaked into the error: %v", err)
	}
	if !strings.Contains(err.Error(), "/private.ics") {
		t.Fatalf("the error should still name the resource: %v", err)
	}
}

func TestFetchRefusesUnsafeTransport(t *testing.T) {
	for _, target := range []string{
		"http://calendar.example.com/feed.ics", // plaintext outside loopback
		"ftp://calendar.example.com/feed.ics",
		"file:///C:/feed.ics",
		"",
	} {
		_, err := Fetch(context.Background(), nil, Request{URL: target})
		if !errors.Is(err, ErrConfig) {
			t.Fatalf("URL %q: err = %v; want ErrConfig", target, err)
		}
	}
}

func TestFetchFollowsRedirectWithinTheGuard(t *testing.T) {
	var final string
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old.ics" {
			http.Redirect(w, r, "/new.ics", http.StatusFound)
			return
		}
		final = r.URL.Path
		_, _ = w.Write([]byte(sampleICS))
	})

	res, err := Fetch(context.Background(), srv.Client(), Request{URL: srv.URL + "/old.ics"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if final != "/new.ics" {
		t.Fatalf("final path = %q; want the redirect target", final)
	}
	if !strings.Contains(res.Body, "BEGIN:VCALENDAR") {
		t.Fatalf("body = %q", res.Body)
	}
}

func TestFetchRefusesRedirectOutOfTheGuard(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://calendar.example.com/feed.ics", http.StatusFound)
	})
	_, err := Fetch(context.Background(), srv.Client(), Request{URL: srv.URL + "/feed.ics"})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("err = %v; want ErrConfig (every hop is re-validated)", err)
	}
}

func TestFetchRefusesRedirectLoop(t *testing.T) {
	srv := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop.ics", http.StatusFound)
	})
	_, err := Fetch(context.Background(), srv.Client(), Request{URL: srv.URL + "/loop.ics"})
	if !errors.Is(err, ErrRedirect) {
		t.Fatalf("err = %v; want ErrRedirect", err)
	}
}
