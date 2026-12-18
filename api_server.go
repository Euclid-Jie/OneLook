package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"onelook/internal/apiconfig"
	"onelook/internal/lifecycle"
	"onelook/internal/store"
)

// localAPI is the loopback-only HTTP surface that onelook-cli (and any local
// LLM agent driving it) uses to add, reschedule, skip and query plans.
//
// Every handler reuses the same App methods as the desktop UI, so the
// materialization window, the sync engine gate (a.edit) and the frontend
// refresh event behave exactly like a click in the window.
//
// There is no token: the app is single-user and the listener only binds
// 127.0.0.1. Two guards still apply — the Host header must name the loopback
// listener (DNS rebinding) and writes must be application/json (a browser
// cannot send that cross-origin without a CORS preflight, which is never
// answered).
type localAPI struct {
	app  *App
	srv  *http.Server
	ln   net.Listener
	port int
}

// apiListenPort returns the preferred listen port (ONELOOK_API_PORT overrides).
func apiListenPort() int {
	if raw := strings.TrimSpace(os.Getenv("ONELOOK_API_PORT")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p >= 0 && p <= 65535 {
			return p
		}
	}
	return apiconfig.DefaultPort
}

// startAPIServer binds the loopback listener and publishes runtime.json.
// An occupied default port falls back to an ephemeral port, so a second
// loopback service can never keep the CLI offline.
func (a *App) startAPIServer() error {
	a.apiMu.Lock()
	defer a.apiMu.Unlock()
	if a.api != nil {
		return nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", apiListenPort()))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return err
	}
	api := &localAPI{app: a, ln: ln, port: ln.Addr().(*net.TCPAddr).Port}
	api.srv = &http.Server{
		Handler:           api.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := apiconfig.WriteRuntime(apiconfig.RuntimeInfo{
		PID:       os.Getpid(),
		Port:      api.port,
		StartedAt: time.Now().Format(time.RFC3339),
	}); err != nil {
		_ = ln.Close()
		return err
	}
	a.api = api
	go func(srv *http.Server, l net.Listener) { _ = srv.Serve(l) }(api.srv, ln)
	a.logger.Printf("%s: local API listening on 127.0.0.1:%d", lifecycle.AppName, api.port)
	return nil
}

// stopAPIServer closes the listener and removes the runtime file.
func (a *App) stopAPIServer() {
	a.apiMu.Lock()
	api := a.api
	a.api = nil
	a.apiMu.Unlock()
	if api == nil {
		return
	}
	_ = api.srv.Close()
	_ = api.ln.Close()
	apiconfig.RemoveRuntime()
}

func (s *localAPI) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)

	mux.HandleFunc("GET /api/v1/series", s.handleListSeries)
	mux.HandleFunc("POST /api/v1/series", s.handleCreateSeries)
	mux.HandleFunc("GET /api/v1/series/{id}", s.handleGetSeries)
	mux.HandleFunc("PATCH /api/v1/series/{id}", s.handlePatchSeries)
	mux.HandleFunc("DELETE /api/v1/series/{id}", s.handleDeleteSeries)

	mux.HandleFunc("GET /api/v1/occurrences", s.handleListOccurrences)
	mux.HandleFunc("GET /api/v1/skipped-occurrences", s.handleListSkippedOccurrences)
	mux.HandleFunc("PATCH /api/v1/occurrences/{id}", s.handleMoveOccurrence)
	mux.HandleFunc("POST /api/v1/occurrences/{id}/skip", s.handleSkipOccurrence)
	mux.HandleFunc("POST /api/v1/occurrences/{id}/restore", s.handleRestoreOccurrence)
	mux.HandleFunc("POST /api/v1/occurrences/{id}/reset", s.handleResetOccurrence)

	mux.HandleFunc("GET /api/v1/projects", s.handleListProjects)
	mux.HandleFunc("POST /api/v1/projects", s.handleCreateProject)
	mux.HandleFunc("PATCH /api/v1/projects/{id}", s.handlePatchProject)
	mux.HandleFunc("DELETE /api/v1/projects/{id}", s.handleDeleteProject)

	mux.HandleFunc("GET /api/v1/calendars", s.handleListCalendars)
	mux.HandleFunc("GET /api/v1/sync", s.handleGetSyncStatus)
	mux.HandleFunc("POST /api/v1/sync", s.handleTriggerSync)
	return s.guard(mux)
}

// guard enforces the loopback host check and the JSON content type on writes,
// then emits the same occurrence:changed event a UI edit emits.
func (s *localAPI) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.validHost(r.Host) {
			writeAPIError(w, http.StatusForbidden, "invalid host header")
			return
		}
		write := r.Method != http.MethodGet && r.Method != http.MethodHead
		if write {
			ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
			if !strings.HasPrefix(ct, "application/json") {
				writeAPIError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
				return
			}
		}
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if write && rec.status < http.StatusBadRequest {
			s.app.logAPIWrite(r.Method, r.URL.Path, rec.status)
			s.app.EmitStatus(eventOccurrenceChange, map[string]any{"at": time.Now().UnixMilli()})
		}
	})
}

// validHost blocks DNS rebinding: only loopback Host headers on the listening
// port are accepted.
func (s *localAPI) validHost(host string) bool {
	h, p, err := net.SplitHostPort(strings.TrimSpace(host))
	if err != nil {
		return false
	}
	if p != strconv.Itoa(s.port) {
		return false
	}
	switch strings.ToLower(h) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

// logAPIWrite keeps one redacted audit line per successful CLI write in
// onelook.log (the app has no separate audit table).
func (a *App) logAPIWrite(method, path string, status int) {
	a.logger.Printf("%s: api %s %s -> %d", lifecycle.AppName, method, path, status)
}

func (s *localAPI) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeAPIJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"app":     lifecycle.AppName,
		"pid":     os.Getpid(),
		"port":    s.port,
		"time":    time.Now(),
		"dataDir": apiconfig.DataDir(),
	})
}

// --- shared helpers ---

func writeAPIJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil {
		_, _ = w.Write([]byte("{}"))
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, status int, msg string) {
	writeAPIJSON(w, status, map[string]string{"error": msg})
}

func writeBackendError(w http.ResponseWriter, err error) {
	writeAPIError(w, statusForAPIError(err), err.Error())
}

// statusForAPIError maps the App's user-facing validation errors to HTTP codes.
func statusForAPIError(err error) int {
	if err == nil {
		return http.StatusOK
	}
	if errors.Is(err, ErrNotReady) {
		return http.StatusServiceUnavailable
	}
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not found"), strings.Contains(msg, "不存在"):
		return http.StatusNotFound
	case strings.Contains(msg, "不能为空"), strings.Contains(msg, "过长"),
		strings.Contains(msg, "必须是"), strings.Contains(msg, "必须提供"),
		strings.Contains(msg, "无效"), strings.Contains(msg, "不能超过"),
		strings.Contains(msg, "不能是空白"), strings.Contains(msg, "earlier"),
		strings.Contains(msg, "invalid"), strings.Contains(msg, "required"),
		strings.Contains(msg, "must "), strings.Contains(msg, "cannot "),
		strings.Contains(msg, "bad "):
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

const maxAPIBodyBytes = 1 << 20

// decodeAPIBody parses a JSON request body into dst, rejecting unknown fields.
// An empty body is accepted when allowEmpty is true.
func decodeAPIBody(r *http.Request, dst any, allowEmpty bool) error {
	if r.Body == nil {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("request body is required")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxAPIBodyBytes+1))
	if err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	if len(body) > maxAPIBodyBytes {
		return fmt.Errorf("request body too large")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		if allowEmpty {
			return nil
		}
		return fmt.Errorf("request body is required")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid request body: %w", err)
	}
	return nil
}

// decodeEmptyBody accepts an absent or empty JSON object body (action endpoints
// still reject unknown fields).
func decodeEmptyBody(r *http.Request) error {
	var ignored struct{}
	return decodeAPIBody(r, &ignored, true)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusRecorder) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(p []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(p)
}
