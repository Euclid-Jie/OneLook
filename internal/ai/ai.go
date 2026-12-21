// Package ai talks to one OpenAI-compatible HTTP surface for the "chat → new
// plan" feature:
//
//	POST {base}/chat/completions    (LLM plans a schedule as strict JSON)
//
// The package is transport only. It never writes to OneLook's database: the
// LLM only proposes an Action and the user confirms it in the UI, which then
// goes through the same App.CreateSeries path (and the same validation) that
// onelook-cli drives. The API key travels in the Authorization header and is
// never logged.
//
// URL safety goes through internal/netguard like every other outbound request.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"onelook/internal/netguard"
)

// Message is one chat turn of an OpenAI-compatible endpoint.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Config is one endpoint's connection settings (BaseURL without the resource
// suffix, Model ID, and the API key sent as a Bearer token).
type Config struct {
	BaseURL string
	Model   string
	APIKey  string
}

// Action is the schedule draft the LLM proposed. Empty RRule means one-off.
type Action struct {
	Title           string `json:"title"`
	Notes           string `json:"notes"`
	RRule           string `json:"rrule"`
	StartDate       string `json:"startDate"`
	DefaultTime     string `json:"defaultTime"`
	DurationMinutes int    `json:"durationMinutes"`
	AllDay          bool   `json:"allDay"`
}

// Plan is the parsed model output: a reply for the user plus an optional
// schedule action to confirm.
type Plan struct {
	Reply  string  `json:"reply"`
	Action *Action `json:"action,omitempty"`
}

// maxResponseBytes bounds one model or transcription response.
const maxResponseBytes = 4 << 20

// DefaultTimeout is the per-call HTTP budget.
const DefaultTimeout = 90 * time.Second

// SystemPrompt builds the instruction that pins the model to the JSON contract.
// "now" is rendered in Asia/Shanghai because that is the series default
// timezone, so "明天下午三点" resolves against the user's wall clock.
func SystemPrompt(now time.Time) string {
	loc := time.FixedZone("CST", 8*3600)
	if loaded, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		loc = loaded
	}
	local := now.In(loc)
	weekdays := [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}
	return fmt.Sprintf(`你是 OneLook 桌面日程软件里的「对话新建日程」助手。用户会用中文口语说出想新建的日程，你把它解析成结构化 JSON。

当前时间：%s（%s，Asia/Shanghai）。

只输出一个 JSON 对象，不要 markdown 代码块，不要任何多余文字。只有两种形态：
1) 信息足够，准备新建日程：
{"reply":"给用户的简短中文确认","action":{"title":"标题","startDate":"YYYY-MM-DD","defaultTime":"HH:MM","durationMinutes":60,"allDay":false,"rrule":"","notes":"备注"}}
2) 信息不足需要追问，或者用户只是在聊天：
{"reply":"追问或回答","action":null}

规则：
- title 必填；startDate 必须是 YYYY-MM-DD；非全天时 defaultTime 必须是 24 小时制 HH:MM。
- 用户说「今天/明天/下周三/后天」等相对日期时，按当前时间换算成真实日期。
- 没有提时长时默认 60 分钟；只给了开始时间没给结束时间也按 60 分钟。
- 全天日程：allDay=true，defaultTime 用空字符串，durationMinutes 用 0。
- 一次性日程 rrule 为空字符串；重复日程用 RFC5545 RRULE，例如 FREQ=WEEKLY;BYDAY=MO、FREQ=DAILY、FREQ=MONTHLY;BYMONTHDAY=15、FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR。
- notes 记录地点、参会人、会议号、补充说明；没有就为空字符串。
- 不要编造用户没有说过的日期或时间；缺日期或缺时间就 action=null，并在 reply 里简短追问。
- 你只负责提出新建日程的建议，保存由用户在界面上确认。`, local.Format("2006-01-02 15:04"), weekdays[local.Weekday()])
}

// endpoint appends the resource suffix unless the base URL already carries it.
func endpoint(base, suffix string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", fmt.Errorf("接口地址未配置")
	}
	target := strings.TrimRight(base, "/")
	if !strings.HasSuffix(target, suffix) {
		target += suffix
	}
	if err := netguard.Validate(target); err != nil {
		return "", fmt.Errorf("接口地址无效：%w", err)
	}
	return target, nil
}

// Chat asks an OpenAI-compatible endpoint to classify/plan one user turn.
// messages are the conversation so far (user / assistant only); the system
// prompt is prepended here.
func Chat(ctx context.Context, client *http.Client, cfg Config, messages []Message, now time.Time) (Plan, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return Plan{}, fmt.Errorf("AI 模型 ID 未配置（设置 → AI）")
	}
	target, err := endpoint(cfg.BaseURL, "/chat/completions")
	if err != nil {
		return Plan{}, fmt.Errorf("AI %w", err)
	}
	if client == nil {
		client = &http.Client{Timeout: DefaultTimeout}
	}
	turns := make([]Message, 0, len(messages)+1)
	turns = append(turns, Message{Role: "system", Content: SystemPrompt(now)})
	for _, m := range messages {
		role := strings.ToLower(strings.TrimSpace(m.Role))
		if role != "user" && role != "assistant" {
			continue
		}
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		if len([]rune(content)) > 4000 {
			content = string([]rune(content)[:4000])
		}
		turns = append(turns, Message{Role: role, Content: content})
	}
	if len(turns) == 1 {
		return Plan{}, fmt.Errorf("没有可发送的消息")
	}
	if len(turns) > 41 {
		// Keep the system prompt plus the most recent 40 turns.
		turns = append(turns[:1], turns[len(turns)-40:]...)
	}
	body, err := json.Marshal(map[string]any{
		"model":       strings.TrimSpace(cfg.Model),
		"messages":    turns,
		"temperature": 0.2,
		"stream":      false,
	})
	if err != nil {
		return Plan{}, err
	}
	respBody, err := post(ctx, client, target, cfg.APIKey, "application/json", body)
	if err != nil {
		return Plan{}, err
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return Plan{}, fmt.Errorf("AI 接口返回无法解析：%w", err)
	}
	if len(parsed.Choices) == 0 {
		return Plan{}, fmt.Errorf("AI 接口没有返回内容")
	}
	return parsePlan(parsed.Choices[0].Message.Content), nil
}

// parsePlan reads the JSON object the system prompt asked for. A model that
// ignored the contract (or wrapped the JSON in a code fence) still yields a
// readable reply instead of an error.
func parsePlan(content string) Plan {
	text := strings.TrimSpace(content)
	candidate := extractJSONObject(text)
	if candidate != "" {
		var raw struct {
			Reply  string          `json:"reply"`
			Action json.RawMessage `json:"action"`
		}
		if err := json.Unmarshal([]byte(candidate), &raw); err == nil {
			plan := Plan{Reply: strings.TrimSpace(raw.Reply)}
			actionText := strings.TrimSpace(string(raw.Action))
			if actionText != "" && actionText != "null" {
				var action Action
				if err := json.Unmarshal(raw.Action, &action); err == nil {
					plan.Action = &action
				}
			}
			if plan.Reply == "" && plan.Action == nil {
				plan.Reply = text
			}
			return plan
		}
	}
	return Plan{Reply: text}
}

// extractJSONObject pulls the outermost {...} out of a model reply, tolerating
// markdown fences and leading/trailing prose.
func extractJSONObject(text string) string {
	s := strings.TrimSpace(text)
	if strings.HasPrefix(s, "```") {
		if newline := strings.IndexByte(s, '\n'); newline >= 0 {
			s = s[newline+1:]
		}
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
		s = strings.TrimSpace(s)
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return ""
	}
	return s[start : end+1]
}

// post sends one JSON request to an OpenAI-compatible endpoint and returns the
// raw response body.
func post(ctx context.Context, client *http.Client, target, apiKey, contentType string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 AI 接口：%w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取 AI 接口响应失败：%w", err)
	}
	if len(raw) > maxResponseBytes {
		return nil, fmt.Errorf("AI 接口响应过大")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(raw))
		if len([]rune(snippet)) > 300 {
			snippet = string([]rune(snippet)[:300]) + "…"
		}
		if snippet == "" {
			return nil, fmt.Errorf("AI 接口返回 HTTP %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("AI 接口返回 HTTP %d：%s", resp.StatusCode, snippet)
	}
	return raw, nil
}
