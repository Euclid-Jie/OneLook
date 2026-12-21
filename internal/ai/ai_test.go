package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSystemPromptPinsContract(t *testing.T) {
	now := time.Date(2026, 12, 21, 13, 49, 0, 0, time.FixedZone("CST", 8*3600))
	prompt := SystemPrompt(now)
	for _, want := range []string{"2026-12-21 13:49", "周一", "\"action\":null", "YYYY-MM-DD", "HH:MM", "rrule"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lost %q:\n%s", want, prompt)
		}
	}
}

func TestChatSendsMessagesAndParsesAction(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"reply\":\"已为你准备好：明天 15:00 开会\",\"action\":{\"title\":\"开会\",\"startDate\":\"2026-12-22\",\"defaultTime\":\"15:00\",\"durationMinutes\":60,\"allDay\":false,\"rrule\":\"\",\"notes\":\"\"}}"}}]}`))
	}))
	defer srv.Close()

	cfg := Config{BaseURL: srv.URL, Model: "deepseek-flash", APIKey: "sk-secret"}
	plan, err := Chat(context.Background(), nil, cfg, []Message{{Role: "user", Content: "明天下午三点开个会"}},
		time.Date(2026, 12, 21, 13, 49, 0, 0, time.FixedZone("CST", 8*3600)))
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth != "Bearer sk-secret" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotBody["model"] != "deepseek-flash" {
		t.Fatalf("model = %v", gotBody["model"])
	}
	if gotBody["stream"] != false {
		t.Fatalf("stream = %v", gotBody["stream"])
	}
	messages, _ := gotBody["messages"].([]any)
	if len(messages) != 2 {
		t.Fatalf("messages = %d; want system + user", len(messages))
	}
	first, _ := messages[0].(map[string]any)
	if first["role"] != "system" {
		t.Fatalf("first message role = %v", first["role"])
	}
	if plan.Action == nil {
		t.Fatal("plan.Action is nil")
	}
	if plan.Action.Title != "开会" || plan.Action.StartDate != "2026-12-22" || plan.Action.DefaultTime != "15:00" {
		t.Fatalf("action = %+v", plan.Action)
	}
	if !strings.Contains(plan.Reply, "明天 15:00") {
		t.Fatalf("reply = %q", plan.Reply)
	}
}

func TestChatToleratesFencesAndPlainProse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"好的，我来安排：\n` + "```json" + `\n{\"reply\":\"请确认\",\"action\":{\"title\":\"周会\",\"startDate\":\"2026-12-22\",\"defaultTime\":\"10:00\",\"durationMinutes\":30,\"allDay\":false,\"rrule\":\"\",\"notes\":\"\"}}\n` + "```" + `"}}]}`))
	}))
	defer srv.Close()
	plan, err := Chat(context.Background(), nil, Config{BaseURL: srv.URL, Model: "m"}, []Message{{Role: "user", Content: "x"}}, time.Now())
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if plan.Action == nil || plan.Action.Title != "周会" || plan.Reply != "请确认" {
		t.Fatalf("plan = %+v action = %+v", plan, plan.Action)
	}

	// A model that answers with plain prose (no JSON) must not error out.
	plain := parsePlan("请问会议是几点？")
	if plain.Action != nil || plain.Reply != "请问会议是几点？" {
		t.Fatalf("plain plan = %+v", plain)
	}
	// action: null is the follow-up question shape.
	ask := parsePlan(`{"reply":"哪一天？","action":null}`)
	if ask.Action != nil || ask.Reply != "哪一天？" {
		t.Fatalf("ask plan = %+v", ask)
	}
}

func TestChatErrorsAreReadable(t *testing.T) {
	// Missing model → error before any request.
	if _, err := Chat(context.Background(), nil, Config{BaseURL: "https://example.com"}, nil, time.Now()); err == nil {
		t.Fatal("missing model must fail")
	}
	// Plaintext http to a non-loopback host is refused by netguard.
	if _, err := Chat(context.Background(), nil, Config{BaseURL: "http://example.com", Model: "m"}, []Message{{Role: "user", Content: "x"}}, time.Now()); err == nil {
		t.Fatal("plaintext http to a public host must be refused")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer srv.Close()
	_, err := Chat(context.Background(), nil, Config{BaseURL: srv.URL, Model: "m"}, []Message{{Role: "user", Content: "x"}}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "invalid api key") {
		t.Fatalf("error = %v", err)
	}
}

func TestEndpointAcceptsSuffixAlreadyPresent(t *testing.T) {
	target, err := endpoint("https://api.deepseek.com/v1/chat/completions", "/chat/completions")
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	if target != "https://api.deepseek.com/v1/chat/completions" {
		t.Fatalf("target = %q", target)
	}
	if _, err := endpoint("", "/chat/completions"); err == nil {
		t.Fatal("empty base URL must fail")
	}
	// Plaintext http is refused for anything but loopback (netguard).
	if _, err := endpoint("http://api.example.com/v1", "/chat/completions"); err == nil {
		t.Fatal("plaintext http to a public host must be refused")
	}
	if _, err := endpoint("http://127.0.0.1:8000/v1", "/chat/completions"); err != nil {
		t.Fatalf("loopback http must be allowed: %v", err)
	}
	_ = fmt.Sprint(target)
}
