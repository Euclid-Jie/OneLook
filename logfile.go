package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// maxLogBytes is the size cap of onelook.log. The file is truncated (not
// renamed) once a line would push it over the cap, so the diagnostics of a
// long-running app stay bounded at one file.
const maxLogBytes = 5 << 20

// LogFileName is the diagnostic log inside the data directory.
const LogFileName = "onelook.log"

// rotatingFile is an io.Writer that keeps one log file under a byte cap.
//
// Logging never fails the app: Write swallows file errors and still reports the
// full length, so a broken sink cannot silence the logger.
type rotatingFile struct {
	mu    sync.Mutex
	path  string
	limit int64
	f     *os.File
}

// openLogFile opens path for appending, creating it (and its directory) when
// needed.
func openLogFile(path string, limit int64) (*rotatingFile, error) {
	if limit <= 0 {
		limit = maxLogBytes
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("onelook: create log directory: %w", err)
		}
	}
	// O_RDWR + Seek(EOF) instead of O_APPEND: on Windows an append-only handle
	// (FILE_APPEND_DATA) cannot truncate itself, which is what the size cap needs.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("onelook: open log file: %w", err)
	}
	if _, err := f.Seek(0, io.SeekEnd); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("onelook: seek log file: %w", err)
	}
	return &rotatingFile{path: path, limit: limit, f: f}, nil
}

// Write appends p, truncating the file first when it would exceed the cap.
func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return 0, os.ErrClosed
	}
	if info, err := r.f.Stat(); err == nil && info.Size()+int64(len(p)) > r.limit {
		if err := r.f.Truncate(0); err == nil {
			if _, err := r.f.Seek(0, io.SeekStart); err == nil {
				marker := fmt.Sprintf("--- %s rotated at %d bytes on %s ---\n",
					LogFileName, info.Size(), time.Now().Format(time.RFC3339))
				_, _ = io.WriteString(r.f, marker)
			}
		}
	}
	n, err := r.f.Write(p)
	if err != nil {
		// A failed disk write must not stop the other sink.
		return len(p), nil
	}
	return n, nil
}

// Close closes the underlying file.
func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f == nil {
		return nil
	}
	f := r.f
	r.f = nil
	return f.Close()
}

// diagWriter is the sink of the app logger: stderr always, plus the bounded log
// file once startup created it.
//
// Attach is safe while other goroutines log: the logger serialises its own calls
// and the field is guarded here, so the logger instance never has to be swapped.
type diagWriter struct {
	mu     sync.Mutex
	stderr io.Writer
	file   io.Writer
}

func newDiagWriter(stderr io.Writer) *diagWriter {
	return &diagWriter{stderr: stderr}
}

// Attach starts mirroring into w (a log file). Passing nil detaches.
func (d *diagWriter) Attach(w io.Writer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.file = w
}

func (d *diagWriter) Write(p []byte) (int, error) {
	d.mu.Lock()
	stderr, file := d.stderr, d.file
	d.mu.Unlock()
	if stderr != nil {
		_, _ = stderr.Write(p)
	}
	if file != nil {
		_, _ = file.Write(p)
	}
	return len(p), nil
}

// attachLogFile mirrors the logger into <dir>/onelook.log. Every line still goes
// through secret.Logger, so a redacted line is what reaches the disk.
func (a *App) attachLogFile(dir string) error {
	if a.diag == nil {
		return fmt.Errorf("onelook: app has no log sink")
	}
	rf, err := openLogFile(filepath.Join(dir, LogFileName), maxLogBytes)
	if err != nil {
		return err
	}
	a.diag.Attach(rf)
	a.mu.Lock()
	a.logFile = rf
	a.mu.Unlock()
	return nil
}

// closeLogFile detaches and closes the log file (idempotent).
func (a *App) closeLogFile() {
	if a.diag != nil {
		a.diag.Attach(nil)
	}
	a.mu.Lock()
	rf := a.logFile
	a.logFile = nil
	a.mu.Unlock()
	if rf != nil {
		_ = rf.Close()
	}
}
