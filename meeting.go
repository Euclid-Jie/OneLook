package main

import (
	"fmt"
	"net/url"
	"strings"

	"onelook/internal/shell"
)

// Tencent Meeting jumps.
//
// The desktop client registers the `wemeet` scheme on Windows and macOS:
//
//	wemeet://page/inmeeting?meeting_code=<digits>
//
// The binding never forwards the raw string it receives. It rebuilds the URL
// from a validated scheme, host, path and digit-only meeting code, so a crafted
// description cannot smuggle an arbitrary protocol (file:, javascript:, ...) or
// a shell metacharacter into ShellExecute.

const weMeetJoinPrefix = "wemeet://page/inmeeting?meeting_code="

// meetingCodeDigits keeps the digits of a meeting number and rejects anything
// outside 6..12 digits (Tencent Meeting numbers are 9-11 digits today).
func meetingCodeDigits(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	code := b.String()
	if len(code) < 6 || len(code) > 12 {
		return ""
	}
	return code
}

// buildJoinURL validates one candidate join link and rebuilds it.
func buildJoinURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("onelook: 会议链接为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("onelook: 会议链接无效")
	}
	switch strings.ToLower(u.Scheme) {
	case "wemeet":
		if !strings.EqualFold(u.Host, "page") || u.Path != "/inmeeting" {
			return "", fmt.Errorf("onelook: 不支持的腾讯会议链接")
		}
		code := meetingCodeDigits(u.Query().Get("meeting_code"))
		if code == "" {
			return "", fmt.Errorf("onelook: 会议号无效")
		}
		return weMeetJoinPrefix + code, nil
	case "https":
		host := strings.ToLower(u.Hostname())
		if host != "meeting.tencent.com" && host != "meetings.tencent.com" {
			return "", fmt.Errorf("onelook: 只支持腾讯会议的入会链接")
		}
		path := u.EscapedPath()
		if !strings.HasPrefix(path, "/dm/") && !strings.HasPrefix(path, "/j/") {
			return "", fmt.Errorf("onelook: 不支持的腾讯会议邀请链接")
		}
		// Query, fragment and userinfo are dropped on purpose.
		return "https://" + host + path, nil
	}
	return "", fmt.Errorf("onelook: 不支持的链接协议")
}

// OpenMeetingURL starts the Tencent Meeting client (or the browser for an
// invite link). The frontend only ever passes a parsed meeting sentence, but the
// URL is still rebuilt here before the shell sees it.
func (a *App) OpenMeetingURL(raw string) error {
	target, err := buildJoinURL(raw)
	if err != nil {
		return err
	}
	return shell.Open(target)
}
