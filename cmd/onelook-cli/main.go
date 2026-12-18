// onelook-cli is a small command line client for the local OneLook HTTP API.
// It discovers the listening port from the runtime.json OneLook writes under
// its data directory (see internal/apiconfig). Output is always JSON.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"onelook/internal/apiconfig"
)

type client struct {
	base  string
	httpc *http.Client
}

type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s (HTTP %d)", e.Message, e.Status)
}

func newClient() (*client, error) {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("ONELOOK_API_URL")), "/")
	if base == "" {
		info, err := apiconfig.ReadRuntime()
		if err != nil || info.Port <= 0 {
			return nil, fmt.Errorf("找不到 OneLook 运行时信息 (%s)：OneLook 可能未运行", apiconfig.RuntimeFilePath())
		}
		base = fmt.Sprintf("http://127.0.0.1:%d", info.Port)
	}
	return &client{
		base: base,
		// TriggerSync can block for a full sync round (network); give it room.
		httpc: &http.Client{Timeout: 2 * time.Minute},
	}, nil
}

func (c *client) do(method, path string, body any) (json.RawMessage, error) {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, reader)
	if err != nil {
		return nil, err
	}
	// Writes must be application/json: the API refuses form/text bodies so a
	// random web page cannot drive it through a CORS-simple request.
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 OneLook (%s)：%w", c.base, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return nil, &apiError{Status: resp.StatusCode, Message: e.Error}
		}
		return nil, &apiError{Status: resp.StatusCode, Message: strings.TrimSpace(string(raw))}
	}
	return json.RawMessage(raw), nil
}

func printRaw(raw json.RawMessage) {
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		fmt.Println(string(raw))
		return
	}
	fmt.Println(buf.String())
}

func printAny(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Println("null")
		return
	}
	fmt.Println(string(b))
}

// tracker wraps a FlagSet and records which flags were explicitly provided.
type tracker struct {
	fs  *flag.FlagSet
	set map[string]bool
}

func newTracker(name string) *tracker {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.SetOutput(os.Stderr)
	return &tracker{fs: fs, set: map[string]bool{}}
}

func (t *tracker) parse(args []string) {
	if err := t.fs.Parse(args); err != nil {
		os.Exit(2)
	}
	t.fs.Visit(func(f *flag.Flag) { t.set[f.Name] = true })
}

func (t *tracker) has(name string) bool { return t.set[name] }

// splitID splits "<id> [flags]" off a subcommand's arguments.
func splitID(args []string, cmd string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, fmt.Errorf("用法: onelook-cli %s <id> [flags]", cmd)
	}
	id := strings.TrimSpace(args[0])
	if id == "" || strings.HasPrefix(id, "-") {
		return "", nil, fmt.Errorf("无效的 id: %q", args[0])
	}
	return id, args[1:], nil
}

func requireYes(yes bool, what string) error {
	if !yes {
		return fmt.Errorf("删除%s需要显式加上 --yes 确认", what)
	}
	return nil
}

// parseLocalTime parses a CLI time argument in the machine's local timezone.
// dateOnly reports a bare YYYY-MM-DD (midnight), which callers treat as an
// inclusive calendar day where appropriate.
func parseLocalTime(raw string, loc *time.Location) (t time.Time, dateOnly bool, err error) {
	if loc == nil {
		loc = time.Local
	}
	text := strings.TrimSpace(raw)
	if text == "" {
		return time.Time{}, false, fmt.Errorf("时间为空")
	}
	if n, convErr := strconv.ParseInt(text, 10, 64); convErr == nil {
		return time.UnixMilli(n).In(loc), false, nil
	}
	if len(text) == 10 {
		if parsed, parseErr := time.ParseInLocation("2006-01-02", text, loc); parseErr == nil {
			return parsed, true, nil
		}
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05", "2006-01-02 15:04",
		"2006-01-02T15:04:05", "2006-01-02T15:04",
	} {
		if parsed, parseErr := time.ParseInLocation(layout, text, loc); parseErr == nil {
			return parsed, false, nil
		}
	}
	if parsed, parseErr := time.Parse(time.RFC3339, text); parseErr == nil {
		return parsed.In(loc), false, nil
	}
	return time.Time{}, false, fmt.Errorf("无法识别的时间 %q（用 YYYY-MM-DD、YYYY-MM-DD HH:MM 或 RFC3339）", raw)
}

// resolveOccurrenceRange turns the occurrences ls/skipped flags into a
// half-open [startMS, endMS) range. A bare date in --end is inclusive (the
// range runs to the next midnight), matching how people read "到 12 月 8 日".
func resolveOccurrenceRange(startRaw, endRaw string, days int) (int64, int64, error) {
	loc := time.Local
	now := time.Now().In(loc)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	if strings.TrimSpace(startRaw) != "" {
		parsed, _, err := parseLocalTime(startRaw, loc)
		if err != nil {
			return 0, 0, fmt.Errorf("--start %w", err)
		}
		start = parsed
	}
	var end time.Time
	if strings.TrimSpace(endRaw) != "" {
		parsed, dateOnly, err := parseLocalTime(endRaw, loc)
		if err != nil {
			return 0, 0, fmt.Errorf("--end %w", err)
		}
		if dateOnly {
			parsed = parsed.AddDate(0, 0, 1)
		}
		end = parsed
	} else {
		n := days
		if n <= 0 {
			n = 7
		}
		end = start.AddDate(0, 0, n)
	}
	if !end.After(start) {
		return 0, 0, fmt.Errorf("结束时间必须晚于开始时间")
	}
	return start.UnixMilli(), end.UnixMilli(), nil
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Print(usageText)
		return
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(usageText)
		return
	case "schema":
		printAny(schemaDoc())
		return
	}

	resource := args[0]
	rest := args[1:]
	var err error
	switch resource {
	case "health":
		err = cmdHealth()
	case "series":
		err = cmdSeries(rest)
	case "occurrences":
		err = cmdOccurrences(rest)
	case "projects":
		err = cmdProjects(rest)
	case "calendars":
		err = cmdCalendars(rest)
	case "sync":
		err = cmdSync(rest)
	default:
		err = fmt.Errorf("未知命令 %q，运行 onelook-cli --help 查看用法", resource)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func cmdHealth() error {
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("GET", "/api/v1/health", nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

const usageText = `onelook-cli — OneLook 本地日程 CLI（输出均为 JSON）

连接方式：
  从 OneLook 数据目录的 runtime.json 读取端口（%APPDATA%\OneLook\runtime.json）；
  可用环境变量 ONELOOK_API_URL 覆盖（如 http://127.0.0.1:17322）。
  OneLook 桌面端启动后自动监听 127.0.0.1，无需 Token、无需在设置里启用。

概念：
  series（日程系列）      标题/备注/分类/项目/循环规则 RRULE/开始日期/默认时间/时长/全天
                          一次性日程 = 空 rrule；循环日程用 RFC5545 RRULE
  occurrences（单次日程） 物化窗口（今天起 15 天）里某一天的具体日程；移动/跳过/恢复/重置针对它

查询：
  health                        检查连接
  schema                        机器可读的命令/端点/字段清单

日程系列：
  series ls                                      所有日程系列（含未来 3 次 preview）
  series get <id>
  series create --title T --date YYYY-MM-DD
                [--time HH:MM] [--duration MIN] [--all-day]
                [--rrule RRULE] [--notes TEXT] [--category C]
                [--project ID] [--timezone IANA]
  series update <id> [同上字段，只改传入的]
  series delete <id> --yes

单次日程：
  occurrences ls [--start DATE] [--end DATE] [--days N]
                 [--source local|external|all] [--q KEYWORD]
  occurrences skipped [--start DATE] [--end DATE] [--days N]
  occurrences move <id> --start "YYYY-MM-DD HH:MM" [--end "..." | --minutes N] [--all-day]
  occurrences move <id> --date YYYY-MM-DD          # 整天移到某天（自动 all-day）
  occurrences skip <id> | restore <id> | reset <id>

项目：
  projects ls
  projects create --name N [--color "#RRGGBB"] [--sort-order N] [--archived]
  projects update <id> [--name N] [--color C] [--sort-order N] [--archive|--unarchive]
  projects delete <id> --yes

日历与同步：
  calendars ls                  已注册日历（只读列表，订阅 URL 已脱敏）
  sync status | now             同步状态 / 立即同步一轮

RRULE 示例：
  FREQ=DAILY                         每天
  FREQ=WEEKLY;BYDAY=MO,WE,FR         每周一/三/五
  FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR   工作日
  FREQ=MONTHLY;BYMONTHDAY=15         每月 15 日
  FREQ=MONTHLY;BYDAY=1MO             每月第一个周一
  FREQ=YEARLY                        每年
  可追加 ;COUNT=10 或 ;UNTIL=20261231

示例：
  onelook-cli series create --title 周会 --date 2026-12-07 --time 10:00 --duration 60 --rrule "FREQ=WEEKLY;BYDAY=MO"
  onelook-cli occurrences ls --start 2026-12-07 --days 7
  onelook-cli occurrences move <occurrenceId> --start "2026-12-08 14:00" --minutes 60
  onelook-cli occurrences skip <occurrenceId>
`
