// Package netguard owns the one transport-safety rule every outbound request of
// OneLook obeys: the URL must be absolute, plaintext HTTP is only allowed for
// loopback (tests, local CalDAV), and everything else has to be HTTPS.
//
// It is shared by the CalDAV clients and the ICS feed fetcher on purpose: a
// second copy of this rule is a second place to forget it.
package netguard

import (
	"fmt"
	"net/url"
)

// Validate refuses a URL the app must not talk to.
func Validate(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("bad URL: %w", err)
	}
	if u.Host == "" {
		return fmt.Errorf("%q has no host", Redact(raw))
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "127.0.0.1" || host == "::1" || host == "localhost" {
			return nil
		}
		return fmt.Errorf("plaintext http is only allowed for loopback (%s)", host)
	default:
		return fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
}

// Redact strips the parts of a URL that are credentials before it is logged, put
// in an error message or shown in the UI.
//
// The userinfo is a password and the query is often a capability token: an
// iCloud/Google "secret address" feed carries its whole access right in
// "?token=...", so the query can never reach a log line.
func Redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid-url>"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}
