package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"onelook/internal/ai"
	"onelook/internal/secret"
)

// The AI settings follow the CalDAV password contract: the API key is write-only
// and only reaches the DPAPI vault, never the settings table or the JSON export.

const aiKeySentinel = "onlk-sentinel-ai-key-2b7d90"

func TestAISettingsRoundTrip(t *testing.T) {
	h := newSettingsHarness(t)
	if err := h.app.SaveSettings(Settings{
		AIBaseURL: "https://api.deepseek.com/v1",
		AIModel:   "deepseek-flash",
		AIAPIKey:  aiKeySentinel,
	}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	// The key is in the vault, not in the settings table.
	got, err := h.vault.Get(secret.AccountAIApiKey)
	if err != nil || got != aiKeySentinel {
		t.Fatalf("vault key = %q / %v", got, err)
	}
	all, err := h.st.AllSettings(t.Context())
	if err != nil {
		t.Fatalf("AllSettings: %v", err)
	}
	for key, value := range all {
		if strings.Contains(value, aiKeySentinel) || strings.Contains(key, aiKeySentinel) {
			t.Fatalf("settings row %q leaked the AI key", key)
		}
	}
	if all[settingAIBaseURL] != "https://api.deepseek.com/v1" || all[settingAIModel] != "deepseek-flash" {
		t.Fatalf("AI settings rows = %q / %q", all[settingAIBaseURL], all[settingAIModel])
	}

	// GetSettings never echoes the key, only reports it stored.
	settings, err := h.app.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if settings.AIAPIKey != "" {
		t.Fatal("GetSettings echoed the AI API key")
	}
	if !settings.AIKeyStored {
		t.Fatal("GetSettings lost aiKeyStored")
	}
	if settings.AIBaseURL != "https://api.deepseek.com/v1" || settings.AIModel != "deepseek-flash" {
		t.Fatalf("AI settings = %+v", settings)
	}
	raw, _ := json.Marshal(settings)
	if strings.Contains(string(raw), aiKeySentinel) {
		t.Fatal("GetSettings JSON carries the AI API key")
	}

	// An empty key input means "keep the stored one".
	if err := h.app.SaveSettings(Settings{AIModel: "other-model"}); err != nil {
		t.Fatalf("SaveSettings(keep key): %v", err)
	}
	if got, err := h.vault.Get(secret.AccountAIApiKey); err != nil || got != aiKeySentinel {
		t.Fatalf("a settings save without a key dropped it: %q / %v", got, err)
	}
}

func TestAIChatBindingUsesVaultAndEndpoint(t *testing.T) {
	h := newSettingsHarness(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+aiKeySentinel {
			t.Errorf("Authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"reply\":\"已准备好\",\"action\":{\"title\":\"周会\",\"startDate\":\"2026-12-22\",\"defaultTime\":\"10:00\",\"durationMinutes\":60,\"allDay\":false,\"rrule\":\"\",\"notes\":\"\"}}"}}]}`))
	}))
	defer srv.Close()

	h.app.nowFn = func() time.Time { return time.Date(2026, 12, 21, 13, 49, 0, 0, time.Local) }
	if err := h.app.SaveSettings(Settings{AIBaseURL: srv.URL, AIModel: "deepseek-flash", AIAPIKey: aiKeySentinel}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	plan, err := h.app.AIPlanConversation([]ai.Message{{Role: "user", Content: "明天上午十点周会"}})
	if err != nil {
		t.Fatalf("AIPlanConversation: %v", err)
	}
	if plan.Action == nil || plan.Action.Title != "周会" || plan.Action.StartDate != "2026-12-22" {
		t.Fatalf("plan = %+v action=%+v", plan, plan.Action)
	}
	if plan.Reply != "已准备好" {
		t.Fatalf("reply = %q", plan.Reply)
	}
	// Proposing must NOT create anything: the save goes through CreateSeries
	// after the user confirms.
	series, err := h.app.ListSeries()
	if err != nil {
		t.Fatalf("ListSeries: %v", err)
	}
	if len(series) != 0 {
		t.Fatalf("AIPlanConversation wrote %d series; it must only propose", len(series))
	}
}

func TestAIErrorsAreRedacted(t *testing.T) {
	h := newSettingsHarness(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A hostile / buggy endpoint that echoes the Authorization header back.
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"bad key ` + r.Header.Get("Authorization") + `"}`))
	}))
	defer srv.Close()
	if err := h.app.SaveSettings(Settings{AIBaseURL: srv.URL, AIModel: "m", AIAPIKey: aiKeySentinel}); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}
	_, err := h.app.AIPlanConversation([]ai.Message{{Role: "user", Content: "x"}})
	if err == nil {
		t.Fatal("expected an error from the 401 endpoint")
	}
	if strings.Contains(err.Error(), aiKeySentinel) {
		t.Fatalf("the AI API key leaked into the error: %v", err)
	}
	for _, line := range h.app.logger.Lines() {
		if strings.Contains(line, aiKeySentinel) {
			t.Fatalf("the AI API key leaked into a log line: %q", line)
		}
	}
}
