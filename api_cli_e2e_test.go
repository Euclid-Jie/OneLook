package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCLIBinaryEndToEnd drives the real onelook-cli.exe against the real
// loopback API (no GUI needed). It is skipped when the CLI binary has not been
// built yet; `go build -o build/bin/onelook-cli.exe ./cmd/onelook-cli` enables it.
func TestCLIBinaryEndToEnd(t *testing.T) {
	cli, err := filepath.Abs(filepath.Join("build", "bin", "onelook-cli.exe"))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(cli); statErr != nil {
		t.Skip("onelook-cli.exe not built; run go build -o build/bin/onelook-cli.exe ./cmd/onelook-cli")
	}
	app := newBindingTestApp(t)
	base := newTestLocalAPI(t, app)
	day := todayLocal(t)
	date := day.Format("2006-01-02")

	run := func(wantOK bool, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(cli, args...)
		cmd.Env = append(os.Environ(), "ONELOOK_API_URL="+base)
		out, runErr := cmd.CombinedOutput()
		if wantOK && runErr != nil {
			t.Fatalf("onelook-cli %v failed: %v\n%s", args, runErr, out)
		}
		if !wantOK && runErr == nil {
			t.Fatalf("onelook-cli %v should have failed\n%s", args, out)
		}
		return out
	}

	var health struct {
		OK  bool   `json:"ok"`
		App string `json:"app"`
	}
	if err := json.Unmarshal(run(true, "health"), &health); err != nil || !health.OK || health.App != "OneLook" {
		t.Fatalf("unexpected health: %+v (%v)", health, err)
	}

	// create a twice-a-week series
	createOut := run(true, "series", "create",
		"--title", "周会",
		"--date", date,
		"--time", "10:00",
		"--duration", "60",
		"--rrule", "FREQ=WEEKLY;BYDAY=MO,WE",
		"--notes", "项目同步",
		"--category", "工作",
	)
	var created struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		RRule   string `json:"rrule"`
		Preview []struct {
			Start  string `json:"start"`
			Status string `json:"status"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(createOut, &created); err != nil || created.ID == "" || created.Title != "周会" {
		t.Fatalf("unexpected create output: %s", createOut)
	}

	// list occurrences over the next 7 days and find the first one
	lsOut := run(true, "occurrences", "ls", "--start", date, "--days", "7", "--source", "local")
	var occs []occurrenceResp
	if err := json.Unmarshal(lsOut, &occs); err != nil || len(occs) == 0 {
		t.Fatalf("unexpected occurrences: %s", lsOut)
	}
	first := occs[0]
	if first.Start[len(first.Start)-5:] != "10:00" {
		t.Fatalf("unexpected first occurrence: %+v", first)
	}

	// move it: 14:00 for 90 minutes (the CLI computes end from --minutes)
	moveOut := run(true, "occurrences", "move", first.ID, "--start", date+" 14:00", "--minutes", "90")
	var moved occurrenceResp
	if err := json.Unmarshal(moveOut, &moved); err != nil {
		t.Fatalf("decode move: %v\n%s", err, moveOut)
	}
	if moved.Status != "overridden" || moved.Start != date+" 14:00" || moved.End != date+" 15:30" {
		t.Fatalf("unexpected move: %+v", moved)
	}

	// skip -> shows in skipped -> restore -> reset
	run(true, "occurrences", "skip", first.ID)
	skippedOut := run(true, "occurrences", "skipped", "--start", date, "--days", "7")
	var skipped []occurrenceResp
	if err := json.Unmarshal(skippedOut, &skipped); err != nil || len(skipped) != 1 || skipped[0].ID != first.ID {
		t.Fatalf("unexpected skipped: %s", skippedOut)
	}
	restoreOut := run(true, "occurrences", "restore", first.ID)
	var restored occurrenceResp
	if err := json.Unmarshal(restoreOut, &restored); err != nil || restored.Status != "overridden" {
		t.Fatalf("unexpected restore: %s", restoreOut)
	}
	resetOut := run(true, "occurrences", "reset", first.ID)
	var reset occurrenceResp
	if err := json.Unmarshal(resetOut, &reset); err != nil || reset.Status != "active" || reset.Start[len(reset.Start)-5:] != "10:00" {
		t.Fatalf("unexpected reset: %s", resetOut)
	}

	// all-day shorthand: move it to tomorrow as a whole-day event
	tomorrow := day.AddDate(0, 0, 1).Format("2006-01-02")
	dateMoveOut := run(true, "occurrences", "move", first.ID, "--date", tomorrow)
	var allDay occurrenceResp
	if err := json.Unmarshal(dateMoveOut, &allDay); err != nil {
		t.Fatalf("decode all-day move: %v\n%s", err, dateMoveOut)
	}
	if !allDay.AllDay || allDay.Start != tomorrow+" 00:00" || allDay.Status != "overridden" {
		t.Fatalf("unexpected all-day move: %+v", allDay)
	}

	// series update (partial) and delete
	updateOut := run(true, "series", "update", created.ID, "--title", "周会（改）", "--time", "11:00")
	var updated struct {
		Series struct {
			Title       string `json:"title"`
			DefaultTime string `json:"defaultTime"`
			RRule       string `json:"rrule"`
		} `json:"series"`
	}
	if err := json.Unmarshal(updateOut, &updated); err != nil {
		t.Fatalf("decode update: %v\n%s", err, updateOut)
	}
	if updated.Series.Title != "周会（改）" || updated.Series.DefaultTime != "11:00" || updated.Series.RRule != created.RRule {
		t.Fatalf("unexpected update: %s", updateOut)
	}

	// delete without --yes fails with a clear message, with --yes succeeds
	noYes := run(false, "series", "delete", created.ID)
	if !strings.Contains(string(noYes), "--yes") {
		t.Fatalf("expected a --yes hint, got %s", noYes)
	}
	run(true, "series", "delete", created.ID, "--yes")
	missing := run(false, "series", "get", created.ID)
	if !strings.Contains(string(missing), "404") {
		t.Fatalf("expected a 404 for a deleted series, got %s", missing)
	}
}
