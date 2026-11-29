package main

import (
	"strings"
	"testing"
)

func TestBuildJoinURL(t *testing.T) {
	ok := []struct{ in, want string }{
		{"wemeet://page/inmeeting?meeting_code=299294644", weMeetJoinPrefix + "299294644"},
		{"wemeet://page/inmeeting?meeting_code=299-294-644", weMeetJoinPrefix + "299294644"},
		{"wemeet://page/inmeeting?meeting_code=739%20761%208085", weMeetJoinPrefix + "7397618085"},
		{"wemeet://page/inmeeting?meeting_code=123456&token=x", weMeetJoinPrefix + "123456"},
		{"https://meeting.tencent.com/dm/AbCdEf123", "https://meeting.tencent.com/dm/AbCdEf123"},
		{"https://meeting.tencent.com/dm/AbCdEf123?from=email", "https://meeting.tencent.com/dm/AbCdEf123"},
		{"https://meetings.tencent.com/j/123456789", "https://meetings.tencent.com/j/123456789"},
	}
	for _, c := range ok {
		got, err := buildJoinURL(c.in)
		if err != nil {
			t.Fatalf("buildJoinURL(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("buildJoinURL(%q) = %q; want %q", c.in, got, c.want)
		}
	}

	bad := []string{
		"",
		"javascript:alert(1)",
		"file:///C:/Windows/System32/cmd.exe",
		"wemeet://page/other?meeting_code=123456789",
		"wemeet://evil/inmeeting?meeting_code=123456789",
		"wemeet://page/inmeeting?meeting_code=12",
		"wemeet://page/inmeeting?meeting_code=1234567890123",
		"https://meeting.tencent.com.evil.example/dm/abc",
		"https://evil.example/dm/abc",
		"https://meeting.tencent.com/meeting/abc",
		"http://meeting.tencent.com/dm/abc", // https only
	}
	for _, in := range bad {
		if got, err := buildJoinURL(in); err == nil {
			t.Fatalf("buildJoinURL(%q) = %q; want an error", in, got)
		}
	}
}

func TestMeetingCodeDigits(t *testing.T) {
	cases := []struct{ in, want string }{
		{"299-294-644", "299294644"},
		{"#腾讯会议：123 456 789", "123456789"},
		{"7397618085", "7397618085"},
		{"12", ""},
		{"1234567890123", ""},
		{"abc", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := meetingCodeDigits(c.in); got != c.want {
			t.Fatalf("meetingCodeDigits(%q) = %q; want %q", c.in, got, c.want)
		}
	}
	if !strings.HasPrefix(weMeetJoinPrefix, "wemeet://") {
		t.Fatal("the join prefix must stay on the wemeet scheme")
	}
}
