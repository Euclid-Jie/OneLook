package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"onelook/internal/apiconfig"
)

// --- series ---

func cmdSeries(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: onelook-cli series ls|get|create|update|delete")
	}
	action, rest := args[0], args[1:]
	switch action {
	case "ls":
		return cmdSeriesList()
	case "get":
		return cmdSeriesGet(rest)
	case "create":
		return cmdSeriesCreate(rest)
	case "update":
		return cmdSeriesUpdate(rest)
	case "delete":
		return cmdSeriesDelete(rest)
	default:
		return fmt.Errorf("未知子命令 series %s", action)
	}
}

func cmdSeriesList() error {
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("GET", "/api/v1/series", nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdSeriesGet(args []string) error {
	id, _, err := splitID(args, "series get")
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("GET", "/api/v1/series/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdSeriesCreate(args []string) error {
	t := newTracker("series create")
	title := t.fs.String("title", "", "标题（必填）")
	date := t.fs.String("date", "", "首次发生日期 YYYY-MM-DD（必填）")
	clock := t.fs.String("time", "", "开始时间 HH:MM（非全天必填）")
	duration := t.fs.Int("duration", 0, "时长分钟（默认 30）")
	allDay := t.fs.Bool("all-day", false, "全天日程")
	rrule := t.fs.String("rrule", "", "RFC5545 循环规则（留空为一次性日程）")
	notes := t.fs.String("notes", "", "备注")
	category := t.fs.String("category", "", "分类")
	project := t.fs.String("project", "", "所属项目 ID（--project \"\" 表示未分组）")
	timezone := t.fs.String("timezone", "", "IANA 时区（默认 Asia/Shanghai）")
	t.parse(args)

	if strings.TrimSpace(*title) == "" {
		return fmt.Errorf("--title 必填")
	}
	if strings.TrimSpace(*date) == "" {
		return fmt.Errorf("--date 必填（YYYY-MM-DD）")
	}
	if !*allDay && strings.TrimSpace(*clock) == "" {
		return fmt.Errorf("--time HH:MM 必填（或加 --all-day）")
	}
	payload := map[string]any{
		"title":           strings.TrimSpace(*title),
		"notes":           *notes,
		"category":        strings.TrimSpace(*category),
		"rrule":           strings.TrimSpace(*rrule),
		"startDate":       strings.TrimSpace(*date),
		"defaultTime":     strings.TrimSpace(*clock),
		"durationMinutes": *duration,
		"allDay":          *allDay,
	}
	if t.has("project") {
		payload["projectId"] = strings.TrimSpace(*project)
	}
	if t.has("timezone") {
		payload["timezone"] = strings.TrimSpace(*timezone)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("POST", "/api/v1/series", payload)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdSeriesUpdate(args []string) error {
	id, rest, err := splitID(args, "series update")
	if err != nil {
		return err
	}
	t := newTracker("series update")
	title := t.fs.String("title", "", "标题")
	date := t.fs.String("date", "", "首次发生日期 YYYY-MM-DD")
	clock := t.fs.String("time", "", "开始时间 HH:MM")
	duration := t.fs.Int("duration", 0, "时长分钟")
	allDay := t.fs.Bool("all-day", false, "全天日程")
	rrule := t.fs.String("rrule", "", "RFC5545 循环规则（传空字符串改为一次性）")
	notes := t.fs.String("notes", "", "备注")
	category := t.fs.String("category", "", "分类")
	project := t.fs.String("project", "", "所属项目 ID（传空字符串表示未分组）")
	timezone := t.fs.String("timezone", "", "IANA 时区")
	t.parse(rest)

	type field struct {
		name string
		key  string
		val  any
	}
	fields := []field{
		{"title", "title", strings.TrimSpace(*title)},
		{"date", "startDate", strings.TrimSpace(*date)},
		{"time", "defaultTime", strings.TrimSpace(*clock)},
		{"duration", "durationMinutes", *duration},
		{"all-day", "allDay", *allDay},
		{"rrule", "rrule", strings.TrimSpace(*rrule)},
		{"notes", "notes", *notes},
		{"category", "category", strings.TrimSpace(*category)},
		{"project", "projectId", strings.TrimSpace(*project)},
		{"timezone", "timezone", strings.TrimSpace(*timezone)},
	}
	payload := map[string]any{}
	for _, f := range fields {
		if t.has(f.name) {
			payload[f.key] = f.val
		}
	}
	if len(payload) == 0 {
		return fmt.Errorf("没有要更新的字段，使用 --help 查看可用参数")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("PATCH", "/api/v1/series/"+url.PathEscape(id), payload)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdSeriesDelete(args []string) error {
	id, rest, err := splitID(args, "series delete")
	if err != nil {
		return err
	}
	t := newTracker("series delete")
	yes := t.fs.Bool("yes", false, "确认删除")
	t.parse(rest)
	if err := requireYes(*yes, "日程系列"); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("DELETE", "/api/v1/series/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

// --- occurrences ---

func cmdOccurrences(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: onelook-cli occurrences ls|skipped|move|skip|restore|reset")
	}
	action, rest := args[0], args[1:]
	switch action {
	case "ls":
		return cmdOccurrencesList(rest, "/api/v1/occurrences")
	case "skipped":
		return cmdOccurrencesList(rest, "/api/v1/skipped-occurrences")
	case "move":
		return cmdOccurrencesMove(rest)
	case "skip":
		return cmdOccurrenceAction(rest, "skip", "POST", "/skip")
	case "restore":
		return cmdOccurrenceAction(rest, "restore", "POST", "/restore")
	case "reset":
		return cmdOccurrenceAction(rest, "reset", "POST", "/reset")
	default:
		return fmt.Errorf("未知子命令 occurrences %s", action)
	}
}

func cmdOccurrencesList(args []string, path string) error {
	t := newTracker("occurrences ls")
	start := t.fs.String("start", "", "起始时间：YYYY-MM-DD 或 YYYY-MM-DD HH:MM（默认今天 00:00）")
	end := t.fs.String("end", "", "结束时间：YYYY-MM-DD（含当天）或 YYYY-MM-DD HH:MM（默认 start + 7 天）")
	days := t.fs.Int("days", 0, "从 start 起的天数（未给 --end 时使用，默认 7）")
	source := t.fs.String("source", "all", "过滤来源 all|local|external")
	keyword := t.fs.String("q", "", "按标题/备注/地点关键字过滤（不区分大小写）")
	t.parse(args)

	switch strings.ToLower(strings.TrimSpace(*source)) {
	case "", "all", "local", "external":
	default:
		return fmt.Errorf("--source 只能是 all|local|external")
	}
	startMS, endMS, err := resolveOccurrenceRange(*start, *end, *days)
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("startMs", strconv.FormatInt(startMS, 10))
	q.Set("endMs", strconv.FormatInt(endMS, 10))
	if src := strings.ToLower(strings.TrimSpace(*source)); src != "" && src != "all" {
		q.Set("source", src)
	}
	if kw := strings.TrimSpace(*keyword); kw != "" {
		q.Set("q", kw)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("GET", path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdOccurrencesMove(args []string) error {
	id, rest, err := splitID(args, "occurrences move")
	if err != nil {
		return err
	}
	t := newTracker("occurrences move")
	start := t.fs.String("start", "", "新开始时间：YYYY-MM-DD HH:MM 或 YYYY-MM-DD")
	end := t.fs.String("end", "", "新结束时间；--all-day 时可省略（默认一天）")
	date := t.fs.String("date", "", "整天移到某天 YYYY-MM-DD（等价于 all-day 的 --start 该日 00:00）")
	minutes := t.fs.Int("minutes", 0, "时长分钟（与 --start 搭配，自动算 --end）")
	allDay := t.fs.Bool("all-day", false, "按全天日程移动（占满整天）")
	t.parse(rest)

	payload := map[string]any{}
	if t.has("all-day") {
		payload["allDay"] = *allDay
	}
	switch {
	case strings.TrimSpace(*date) != "":
		day, dateOnly, err := parseLocalTime(*date, time.Local)
		if err != nil || !dateOnly {
			return fmt.Errorf("--date 必须是 YYYY-MM-DD")
		}
		payload["start"] = day.Format("2006-01-02 15:04")
		payload["end"] = day.AddDate(0, 0, 1).Format("2006-01-02 15:04")
		payload["allDay"] = true
	case strings.TrimSpace(*start) != "":
		startText := strings.TrimSpace(*start)
		payload["start"] = startText
		switch {
		case strings.TrimSpace(*end) != "":
			payload["end"] = strings.TrimSpace(*end)
		case *minutes > 0:
			startTime, _, err := parseLocalTime(startText, time.Local)
			if err != nil {
				return err
			}
			payload["end"] = startTime.Add(time.Duration(*minutes) * time.Minute).Format("2006-01-02 15:04")
		}
	default:
		return fmt.Errorf("需要 --start（或 --date YYYY-MM-DD）")
	}
	if _, ok := payload["end"]; !ok {
		allDayTrue, _ := payload["allDay"].(bool)
		if !allDayTrue {
			return fmt.Errorf("需要 --end 或 --minutes（或加 --all-day 占满一天）")
		}
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("PATCH", "/api/v1/occurrences/"+url.PathEscape(id), payload)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdOccurrenceAction(args []string, action, method, suffix string) error {
	id, rest, err := splitID(args, "occurrences "+action)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("用法: onelook-cli occurrences %s <id>", action)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do(method, "/api/v1/occurrences/"+url.PathEscape(id)+suffix, nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

// --- projects ---

func cmdProjects(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: onelook-cli projects ls|create|update|delete")
	}
	action, rest := args[0], args[1:]
	switch action {
	case "ls":
		return cmdProjectsList()
	case "create":
		return cmdProjectsCreate(rest)
	case "update":
		return cmdProjectsUpdate(rest)
	case "delete":
		return cmdProjectsDelete(rest)
	default:
		return fmt.Errorf("未知子命令 projects %s", action)
	}
}

func cmdProjectsList() error {
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("GET", "/api/v1/projects", nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdProjectsCreate(args []string) error {
	t := newTracker("projects create")
	name := t.fs.String("name", "", "项目名（必填）")
	color := t.fs.String("color", "", "颜色 #RGB 或 #RRGGBB")
	sortOrder := t.fs.Int("sort-order", 0, "排序值")
	archived := t.fs.Bool("archived", false, "创建即归档")
	t.parse(args)

	if strings.TrimSpace(*name) == "" {
		return fmt.Errorf("--name 必填")
	}
	payload := map[string]any{"name": strings.TrimSpace(*name)}
	if t.has("color") {
		payload["color"] = strings.TrimSpace(*color)
	}
	if t.has("sort-order") {
		payload["sortOrder"] = *sortOrder
	}
	if t.has("archived") {
		payload["isArchived"] = *archived
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("POST", "/api/v1/projects", payload)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdProjectsUpdate(args []string) error {
	id, rest, err := splitID(args, "projects update")
	if err != nil {
		return err
	}
	t := newTracker("projects update")
	name := t.fs.String("name", "", "项目名")
	color := t.fs.String("color", "", "颜色 #RGB 或 #RRGGBB（空字符串清除）")
	sortOrder := t.fs.Int("sort-order", 0, "排序值")
	archive := t.fs.Bool("archive", false, "归档")
	unarchive := t.fs.Bool("unarchive", false, "取消归档")
	t.parse(rest)

	if *archive && *unarchive {
		return fmt.Errorf("--archive 与 --unarchive 只能选一个")
	}
	payload := map[string]any{}
	if t.has("name") {
		payload["name"] = strings.TrimSpace(*name)
	}
	if t.has("color") {
		payload["color"] = strings.TrimSpace(*color)
	}
	if t.has("sort-order") {
		payload["sortOrder"] = *sortOrder
	}
	if *archive {
		payload["isArchived"] = true
	}
	if *unarchive {
		payload["isArchived"] = false
	}
	if len(payload) == 0 {
		return fmt.Errorf("没有要更新的字段，使用 --help 查看可用参数")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("PATCH", "/api/v1/projects/"+url.PathEscape(id), payload)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdProjectsDelete(args []string) error {
	id, rest, err := splitID(args, "projects delete")
	if err != nil {
		return err
	}
	t := newTracker("projects delete")
	yes := t.fs.Bool("yes", false, "确认删除")
	t.parse(rest)
	if err := requireYes(*yes, "项目"); err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("DELETE", "/api/v1/projects/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

// --- calendars / sync ---

func cmdCalendars(args []string) error {
	if len(args) == 0 || args[0] != "ls" {
		return fmt.Errorf("用法: onelook-cli calendars ls")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do("GET", "/api/v1/calendars", nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

func cmdSync(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: onelook-cli sync status|now")
	}
	method := "GET"
	switch args[0] {
	case "status":
	case "now":
		method = "POST"
	default:
		return fmt.Errorf("用法: onelook-cli sync status|now")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	raw, err := c.do(method, "/api/v1/sync", nil)
	if err != nil {
		return err
	}
	printRaw(raw)
	return nil
}

// --- schema ---

func schemaDoc() any {
	return map[string]any{
		"name":        "onelook-cli",
		"description": "OneLook 本地日程 CLI：新建/修改循环日程（series）、查询/移动/跳过单次日程（occurrences）、项目与同步状态。所有命令输出 JSON；错误输出到 stderr 且退出码非 0。",
		"connection": map[string]any{
			"transport":   "HTTP loopback 127.0.0.1（无 Token，OneLook 启动后自动监听）",
			"runtimeFile": apiconfig.RuntimeFilePath(),
			"envOverride": []string{"ONELOOK_API_URL", "ONELOOK_DATA_DIR"},
			"note":        "CLI 从数据目录（默认 %APPDATA%\\OneLook，ONELOOK_DATA_DIR 可覆盖）的 runtime.json 读取端口；端口默认 17322，被占用时自动换端口。",
		},
		"model": map[string]any{
			"series":     "日程系列（本地计划）：标题/备注/分类/项目/循环规则 RRULE/开始日期/默认时间/时长/全天。rrule 为空 = 一次性日程。",
			"occurrence": "某一天的具体日程实例（物化窗口：今天 00:00 起 15 天）。移动/跳过/恢复/重置都针对 occurrence id。",
			"window":     "只有物化窗口内的日期会有 occurrence；更远的计划在 series get 的 preview 里可见（status=preview），进入窗口后自动物化。",
			"status":     "occurrence.status: active | overridden（移动过）| skipped（跳过）| deleted | preview | external（只读外部日历）",
		},
		"commands": []string{
			"health",
			"schema",
			"series ls | get <id> | create --title T --date YYYY-MM-DD [--time HH:MM] [--duration MIN] [--all-day] [--rrule RRULE] [--notes S] [--category S] [--project ID] [--timezone IANA] | update <id> [同上字段] | delete <id> --yes",
			"occurrences ls [--start DATE] [--end DATE] [--days N] [--source all|local|external] [--q KEYWORD]",
			"occurrences skipped [--start DATE] [--end DATE] [--days N]",
			"occurrences move <id> --start \"YYYY-MM-DD HH:MM\" [--end \"...\" | --minutes N] [--all-day] | --date YYYY-MM-DD",
			"occurrences skip <id> | restore <id> | reset <id>",
			"projects ls | create --name N [--color C] [--sort-order N] [--archived] | update <id> [--name N] [--color C] [--sort-order N] [--archive|--unarchive] | delete <id> --yes",
			"calendars ls",
			"sync status | now",
		},
		"endpoints": []map[string]string{
			{"method": "GET", "path": "/api/v1/health"},
			{"method": "GET", "path": "/api/v1/series"},
			{"method": "POST", "path": "/api/v1/series"},
			{"method": "GET", "path": "/api/v1/series/{id}"},
			{"method": "PATCH", "path": "/api/v1/series/{id}"},
			{"method": "DELETE", "path": "/api/v1/series/{id}"},
			{"method": "GET", "path": "/api/v1/occurrences?start=&end=&startMs=&endMs=&source=&q="},
			{"method": "GET", "path": "/api/v1/skipped-occurrences?start=&end=&startMs=&endMs="},
			{"method": "PATCH", "path": "/api/v1/occurrences/{id}"},
			{"method": "POST", "path": "/api/v1/occurrences/{id}/skip"},
			{"method": "POST", "path": "/api/v1/occurrences/{id}/restore"},
			{"method": "POST", "path": "/api/v1/occurrences/{id}/reset"},
			{"method": "GET", "path": "/api/v1/projects"},
			{"method": "POST", "path": "/api/v1/projects"},
			{"method": "PATCH", "path": "/api/v1/projects/{id}"},
			{"method": "DELETE", "path": "/api/v1/projects/{id}"},
			{"method": "GET", "path": "/api/v1/calendars"},
			{"method": "GET", "path": "/api/v1/sync"},
			{"method": "POST", "path": "/api/v1/sync"},
		},
		"seriesFields": map[string]string{
			"title":           "标题（必填，最多 200 字）",
			"notes":           "备注",
			"category":        "分类",
			"projectId":       "项目 ID（null/省略 = 新建未分组/更新保持；\"\" = 未分组；非空必须存在）",
			"rrule":           "RFC5545 RRULE，空字符串 = 一次性；如 FREQ=DAILY、FREQ=WEEKLY;BYDAY=MO,WE、FREQ=MONTHLY;BYMONTHDAY=15、FREQ=MONTHLY;BYDAY=1MO、FREQ=YEARLY；可加 ;COUNT=n 或 ;UNTIL=YYYYMMDD",
			"startDate":       "首次发生日期 YYYY-MM-DD（必填）",
			"defaultTime":     "HH:MM（非全天必填；全天忽略）",
			"durationMinutes": "时长分钟（<=0 用默认 30；全天忽略）",
			"allDay":          "是否全天",
			"timezone":        "IANA 时区，默认 Asia/Shanghai",
		},
		"occurrenceFields": map[string]string{
			"id":           "occurrence id（移动/跳过/恢复/重置用）",
			"seriesId":     "所属 series id",
			"title":        "标题",
			"slotDate":     "原定日期 YYYY-MM-DD（移动后不变，iCloud UID 依赖它）",
			"startMs":      "生效开始（epoch 毫秒）",
			"endMs":        "生效结束（epoch 毫秒）",
			"start":        "本机时区可读开始时间 YYYY-MM-DD HH:MM",
			"end":          "本机时区可读结束时间 YYYY-MM-DD HH:MM（全天日程为次日 00:00，右开）",
			"allDay":       "是否全天",
			"status":       "active | overridden | skipped | deleted | preview | external",
			"source":       "local（本地计划）| wecom | icloud | 其它外部来源",
			"readOnly":     "true 表示外部日历只读事件",
			"defaultStartMs": "该槽位的系列默认开始（epoch 毫秒）",
			"defaultEndMs":   "该槽位的系列默认结束（epoch 毫秒）",
			"projectId":    "所属项目 ID",
			"skipReason":   "跳过原因（user / phone_deleted）",
		},
		"timeFormats": []string{
			"YYYY-MM-DD（日期）",
			"YYYY-MM-DD HH:MM（本地时间，首选）",
			"RFC3339（带时区）",
			"epoch 毫秒（API 层也可直接传 startMs/endMs）",
		},
		"occurrenceRange": map[string]string{
			"default": "今天 00:00 起 7 天",
			"--start": "YYYY-MM-DD 或 YYYY-MM-DD HH:MM（默认今天 00:00）",
			"--end":   "YYYY-MM-DD（含当天）或 YYYY-MM-DD HH:MM（默认 start + --days，--days 默认 7）",
		},
		"errors": map[string]string{
			"400": "参数/校验错误",
			"403": "Host 头非回环地址",
			"404": "id 不存在",
			"415": "写请求 Content-Type 不是 application/json",
			"500": "服务端错误",
		},
	}
}
