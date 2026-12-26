<div align="center">

<img src="onelook-icon.svg" alt="OneLook" width="72" height="72" />

# OneLook

**Lightweight Windows Tray Calendar Aggregator with Local SQLite as the Single Source of Truth**

[![Release](https://img.shields.io/github/v/release/Euclid-Jie/OneLook?color=blue)](https://github.com/Euclid-Jie/OneLook/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-0078D6?logo=windows)](https://github.com/Euclid-Jie/OneLook/releases)
[![Wails v2](https://img.shields.io/badge/Built%20with-Wails%20v2%20%2B%20Go%20%2B%20Vue%203-42b883)](https://wails.io)

[简体中文](README.md) | **English**

</div>

---

**OneLook** is a single-binary Windows tray calendar app built with **Go + Wails v2 + Vue 3 + FullCalendar**. It keeps all your local plans in SQLite as the single editable source of truth, pushes materialized events to an iCloud calendar (e.g., `Sp Sync`) for read-only viewing on mobile, and aggregates read-only calendars from WeCom, iCloud, and public `.ics` subscriptions in one clean weekly grid.

## Features

- **Clean Weekly Grid**: FullCalendar `timeGrid` with drag-and-drop rescheduling for local plans, soft-tinted read-only external events, and side-by-side column layout for overlapping events.
- **Pragmatic Recurrence**: Stores `RRULE` locally and materializes only the next two weeks as individual `VEVENT`s to iCloud—avoiding cross-client `RRULE` quirks.
- **Single-Occurrence Overrides**: Move, skip, or restore a single occurrence while keeping the UID stable without creating duplicates.
- **Fast Mouse Ergonomics**: Left-click edits the series; right-click opens a 5-action context menu (Edit occurrence / Edit series / Skip / Restore / Delete series).
- **Project Grouping & Archiving**: Organize series under projects in the sidebar while keeping the weekly grid comprehensive.
- **Multi-Source Read-Only Calendars & ICS Feeds**: Aggregate WeCom & iCloud CalDAV calendars with custom color overrides, plus read-only `.ics` URL subscriptions with conditional GET (`ETag` / `Last-Modified`) and fault-tolerant caching.
- **Resilient CalDAV Sync**: Fingerprint short-circuiting, HTTP 412 conflict retries, `pending_deletes` queue, and mobile-deletion readback.
- **Tencent Meeting One-Click Join**: Detects meeting IDs, passcodes, and invite links in external event descriptions for one-click launch.
- **Native Windows Polish**: System tray (left-click to focus, right-click menu), tri-state tray icon, single-instance lock, auto-start, Windows DPAPI credential encryption, sanitized logging, and JSON export on exit.

---

## Download & Quick Start

Download **`OneLook.exe`** from [Releases](https://github.com/Euclid-Jie/OneLook/releases) and run directly (requires Windows 10/11 with WebView2 Runtime):

1. Open **Settings** to configure iCloud / WeCom CalDAV credentials and select your read-only calendars.
2. Pick an iCloud calendar as the write target (auto-selects `Sp Sync` if present).
3. **Works without any account**: paste any `.ics` URL under **Settings → Subscribe ICS** to view holidays or shared schedules immediately.
4. Closing the window hides OneLook to the system tray; use the tray menu to sync or exit.

---

## Data & Security

Stored under `%APPDATA%\OneLook\` (override with `ONELOOK_DATA_DIR`):

- `onelook.db` — Local SQLite database (single source of truth)
- `onelook-export.json` — Automatic JSON backup written on exit
- `onelook.log` — Size-bounded, URL-sanitized diagnostic log
- `secrets\` — Passwords encrypted exclusively with **Windows DPAPI** (never written to SQLite, logs, or exports)

---

## Build & Test (Windows)

**Prerequisites**: Windows 10/11, Go 1.23+, Node.js 18+, Wails CLI v2 (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`).

```powershell
# Install frontend deps & run tests
npm --prefix frontend install
npm --prefix frontend test
go test ./...

# Build single-file executable (exit any running OneLook instance first)
wails build -platform windows/amd64 -ldflags "-H windowsgui"

# Development mode
wails dev
```

---

## Known Limitations

- **Windows only** (Wails, DPAPI, systray).
- **One-way write to mobile**: Edits made on mobile are not synced back; deletions on mobile are detected and marked rather than recreated.
- **2-week materialization window**: Only the upcoming 2 weeks of recurring events are pushed to the write calendar.
- **ICS subscriptions**: Read-only GET only (no Basic/Digest auth; max 8 MiB cache per feed).

## Tech Stack

Go 1.23+ · Wails v2 · Vue 3 · Vite · Pinia · FullCalendar 6 · `modernc.org/sqlite` · `getlantern/systray`

## License

[MIT](LICENSE) © 2026 OneLook contributors
