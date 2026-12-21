package main

import (
	"context"
	"net/http"
	"strings"

	"onelook/internal/ai"
	"onelook/internal/lifecycle"
	"onelook/internal/secret"
)

// Settings keys of the AI "chat → new plan" feature live in app.go
// (settingAIBaseURL / settingAIModel). The API key is NOT stored in settings:
// it goes to the DPAPI vault under secret.AccountAIApiKey, exactly like the
// CalDAV passwords.

// aiConfig reads the AI endpoint settings plus the vaulted API key.
func (a *App) aiConfig(ctx context.Context) (ai.Config, error) {
	st, err := a.storeReady()
	if err != nil {
		return ai.Config{}, err
	}
	all, err := st.AllSettings(ctx)
	if err != nil {
		return ai.Config{}, err
	}
	cfg := ai.Config{
		BaseURL: strings.TrimSpace(all[settingAIBaseURL]),
		Model:   strings.TrimSpace(all[settingAIModel]),
	}
	a.mu.Lock()
	vault := a.vault
	a.mu.Unlock()
	if vault != nil {
		if key, err := vault.Get(secret.AccountAIApiKey); err == nil {
			cfg.APIKey = key
		}
	}
	return cfg, nil
}

// AIPlanConversation sends one conversation turn (user / assistant) to the
// configured OpenAI-compatible endpoint and returns the reply plus an optional
// draft schedule action for the user to confirm. It never writes to the
// database: the save still goes through CreateSeries.
func (a *App) AIPlanConversation(messages []ai.Message) (ai.Plan, error) {
	if _, err := a.storeReady(); err != nil {
		return ai.Plan{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), ai.DefaultTimeout)
	defer cancel()
	cfg, err := a.aiConfig(ctx)
	if err != nil {
		return ai.Plan{}, err
	}
	plan, err := ai.Chat(ctx, &http.Client{Timeout: ai.DefaultTimeout}, cfg, messages, a.now())
	if err != nil {
		a.logger.Printf("%s: ai chat: %v", lifecycle.AppName, err)
		return ai.Plan{}, a.redactError(err)
	}
	return plan, nil
}
