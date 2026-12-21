# OneLook — 开发与交付须知

Windows 托盘日程软件：Go + Wails v2 + Vue 3 + FullCalendar。当前能力与限制见 `README.md`；仓库只维护现状文档，不再保留计划/开发过程文档。

## 交付规则（必读）

- **每次交付都必须重新打包**：`wails build -platform windows/amd64 -ldflags "-H windowsgui"`，产物 `build\bin\OneLook.exe`。
- 只跑 `go build ./...` / `npm run build` 不算交付：exe 内嵌 `frontend/dist`，前端改动不重新打包用户看不到。
- 打包前先退出正在运行的 OneLook，否则 `wails build` 会把被占用的 exe 改名成 `OneLook.exe~`。
- 交付顺序：`npm --prefix frontend test` → `go test ./...` → `wails build` → 启动 `build\bin\OneLook.exe` 自检。

## 硬约束

- 本地 SQLite 是唯一编辑源；iCloud「Sp Sync」只是投影，只写 `onelook-*`。
- 外部日历（企业微信 / 其它 iCloud / 订阅的 `.ics`）永远只读，不加任何编辑入口。
- 密码只走 DPAPI（`internal/secret`），不写 DB、日志、导出；日志必须脱敏。
- 订阅 ICS：一个订阅 = 一个 `calendars` 行（`source='ics'`）+ `external_events` 缓存，只 GET；HTTP 校验器存在 `calendars.feed_etag / feed_last_modified`（条件 GET，304 短路）。`netguard.Validate` 是传输安全与 URL 脱敏（去 query）的唯一出处，caldav 与新代码共用；带 userinfo 的订阅地址必须在配置边界被拒绝。
- 外部抓取失败一律「保留旧缓存 + 按日历记 last_error」，不允许把整份缓存清空（订阅面里的 404/HTML 登录页同理）。
- 项目是**归档**不是筛选：侧栏点项目展开任务列表，周视图永远全量；已归档项目目前仍会物化/推送（「归档 = 停推」需要另做）。
- 日历颜色：服务器颜色 + `calendars.color_override`（手动优先）；缺色时前端按 id 取稳定回退色。
- 腾讯会议跳转只允许 `wemeet://page/inmeeting` 与 `meeting.tencent.com/dm|j`；Go 侧重建并校验 URL 后再交给 `ShellExecuteW`，不要把原文拼进命令行。会议卡片（`frontend/src/components/MeetingBlock.vue`）三处共用：外部只读详情的 `DetailDialog`、本地计划的 `SeriesDialog` / `OccurrenceDialog`；本地计划的会议号/密码就在备注里，不要只在外置详情里做。
- 对话新建只提议不写库：`internal/ai` 只调接口并解析 `{reply, action}`，保存必须在编辑弹窗里走 `CreateSeries`；API Key 与 CalDAV 密码一样走 DPAPI（`secret.AccountAIApiKey`，不回显、不进 DB/日志/导出），接口地址走 `netguard.Validate`（https；明文 http 仅回环）。剪贴板入口已按用户要求删除，不要重新加回。
- 拖拽规则：全天 → 时间格固定 30 分钟；时间格 → 全天占一整天。
- 点击语义：本地日程**左键单击 = 编辑整个系列**（不弹菜单、零延迟），**右键 = 五项菜单**（`eventDidMount` 挂 `contextmenu`、`eventWillUnmount` 卸，FC 没有 contextmenu 回调）；外部只读事件左键 `openDetail`，不挂右键。拖拽/缩放收尾时浏览器仍会补一个 `click`（mousedown+mouseup 同一元素），靠 `eventDragStart/Stop`、`eventResizeStart/Stop` 置位抑制，否则每拖一次都蹦弹窗——别改成单击延迟判双击的方案（那会把单击拖进 ~230ms）。
- 托盘点击：左键 = 显示并聚焦主窗口（`systray.SetOnTapped`，在 `newTray` 里注册），右键 = 菜单（不设 `SetOnSecondaryTapped`）。handler 只能在 `newTray` 设，不能挪进 `onReady`：消息线程读它，需要 goroutine 启动建立的 happens-before。库固定用 `fyne.io/systray`；getlantern v1.2.2 把左右键都喂给 `showMenu` 且没有点击回调。
- 时间重叠：`slotEventOverlap: false`，日程并排分栏不叠压；窄栏由 `.ol-chip` 的 container query 降级显示。
- 时区：`DTSTART;TZID=` 先按 IANA 名解析（exe 内嵌 `time/tzdata`），VTIMEZONE 只对非 IANA 名（企微 `TZ08`）兜底。Apple 的 Asia/Shanghai VTIMEZONE 带 1986–1991 夏令时，按「最近 DTSTART 就取 TZOFFSETTO」会把 09:00 读成 +0900（少 1 小时）。
- 同步性能：日历读取/回读/企业微信 GET 并行；`external_events.href + etag` 用于增量复用，不要退回“每轮全量 GET”。

## 目录速查

- `api_server.go` / `api_handlers.go`：本地 CLI HTTP API（仅 `127.0.0.1`、无 Token；Host 校验 + 写请求必须 `application/json`），复用 App 方法并推 `occurrence:changed`
- `internal/apiconfig`：数据目录与 `runtime.json` 约定（App 与 CLI 共用；`ONELOOK_DATA_DIR` 覆盖）
- `cmd/onelook-cli`：`onelook-cli.exe` 客户端（文档 `docs/onelook-cli.md`，AI skill `skills/onelook/SKILL.md`）
- `internal/caldav`：CalDAV 发现 / 只读抓取 / 写边界 / 颜色归一
- `internal/feed`：订阅 `.ics` 的 GET（条件 GET、8 MiB 上限、重定向逐跳校验）
- `internal/netguard`：传输安全规则（https；明文 http 仅 loopback）+ URL 脱敏
- `internal/sync`：同步轮、物化驱动、手机删除回读、订阅刷新（`feed.go`）
- `internal/store`：SQLite schema（当前 v6）与持久化
- `internal/shell`：Windows URL 启动（`ShellExecuteW`）
- `frontend/src/lib`：纯函数模型（项目 / 系列 / 日历 / 会议 / 周视图），node 可测
- `frontend/src/components`：FullCalendar 包装与各个弹窗
- `meeting.go`：腾讯会议 URL 校验 + 一键入会 binding
- `ai_bindings.go` / `internal/ai`：对话新建的 `AIPlanConversation` binding 与 OpenAI 兼容客户端（`ai.base_url` / `ai.model` + DPAPI 存 Key）
- `frontend/src/components/MeetingBlock.vue`：会议号/密码/加入会议卡片（外部详情与本地计划弹窗共用）
