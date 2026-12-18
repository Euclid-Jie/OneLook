# OneLook 本地 CLI（onelook-cli）

供本机的其他 AI / 脚本操作 OneLook：新建/修改日程系列、查询某段时间的日程、移动/跳过/恢复单次日程、管理项目、查看同步状态。
所有操作都走 OneLook 进程内的本地 HTTP API（复用桌面端 App 方法），因此物化窗口、同步引擎和界面刷新与手动操作一致。

> 参考隔壁 PyLot 的做法，但因为是单人本机使用，**没有 Token / 密钥 / 权限开关**：OneLook 启动后自动监听 `127.0.0.1`，CLI 从数据目录的 `runtime.json` 读取端口。

## 架构

```
其他 AI / 终端 ──► onelook-cli.exe ──HTTP 127.0.0.1（无 Token）──► OneLook 进程内 API ──► App 方法
```

- 只监听 `127.0.0.1`，不暴露到局域网；默认端口 `17322`，被占用时自动换随机端口并写入 `runtime.json`。
- 没有 Token，但保留两条低成本防护：
  - `Host` 头必须是回环地址且端口等于当前监听端口（防 DNS rebinding）。
  - 写请求（POST/PATCH/DELETE）必须是 `Content-Type: application/json`（浏览器跨站发这种请求要过 CORS 预检，而 API 不返回任何 CORS 头），因此普通网页无法驱动它。
- 响应不设置任何 CORS 头。成功写操作记一行日志到 `onelook.log`（`api POST /api/v1/... -> 200`），并推送 Wails 事件 `occurrence:changed` 让界面立刻刷新。
- 数据目录：默认 `%APPDATA%\OneLook\`（与 `onelook.db` 相同），`ONELOOK_DATA_DIR` 可覆盖；`runtime.json` 就放在这里。
- 写操作与界面一致：改 series/occurrence 只写本地编辑源并标脏，下一次同步轮（定时或 `sync now`）才推送 iCloud；`sync status` 的 `pendingChanges` 就是待推送数量。

## 启用

无需启用：OneLook 启动后 API 自动监听，`runtime.json` 写入数据目录；退出时删除。

端口可用环境变量 `ONELOOK_API_PORT` 覆盖（`0` 表示每次随机端口；`runtime.json` 里的始终是真实端口）。

如果启动时绑定失败（例如权限问题），只会在 `onelook.log` 记一行 `local API unavailable`，不影响桌面端其它功能。

## 构建与安装

```powershell
cd W:\WorkSpace\OneLook
go build -o build\bin\onelook-cli.exe .\cmd\onelook-cli
```

把 `build\bin` 加入 PATH，或把 `onelook-cli.exe` 复制到 PATH 中的目录（例如 `%USERPROFILE%\.pi\agent\bin`）。
CLI 默认从数据目录读取端口，也可用环境变量覆盖：

- `ONELOOK_API_URL`（如 `http://127.0.0.1:17322`）
- `ONELOOK_DATA_DIR`（与桌面端一致的数据目录）

## 给其他 AI 用：Skill

`skills/onelook/SKILL.md` 是本仓库里的 skill 源文件，可安装到 Pi 用户技能目录：

```powershell
copy W:\WorkSpace\OneLook\skills\onelook\SKILL.md "$env:USERPROFILE\.pi\agent\skills\onelook\SKILL.md"
```

frontmatter 设了 `disable-model-invocation: true`：模型不会自动调用，必须用户显式 `/skill:onelook` 才加载。Skill 覆盖前置检查、命令速查、RRULE 写法、时间格式、常见需求做法。

## 模型：series 与 occurrence

OneLook 的日程分两层，CLI 也按这两层组织：

- **series（日程系列）**：标题 / 备注 / 分类 / 项目 / 循环规则 RRULE / 首次发生日期 / 默认时间 / 时长 / 是否全天。
  - `rrule` 为空字符串 = 一次性日程；否则是 RFC 5545 RRULE（如 `FREQ=WEEKLY;BYDAY=MO,WE`）。
  - 「编辑整个系列」改的是它；改标题/备注只把窗口内的行标脏重推，改规则/时间/日期会重建窗口内未跳过/未移动的 occurrence，并在 PATCH `warnings` 里提示会丢掉哪些单独调整。
- **occurrence（单次日程）**：物化窗口（今天 00:00 起 15 天）内某一天的具体日程，带自己的 `id`。
  - 移动一次、跳过本次、恢复本次、重置回默认都针对 occurrence id；移动后 `slotDate` 不变（iCloud UID 依赖它）。
  - **只有物化窗口内的日期才有 occurrence**。更远的计划在 `series get` 的 `preview` 里可见（`status: "preview"`），进入窗口后自动物化；`occurrences ls` 查不到窗口外的行。
  - 外部只读日历（企业微信 / 其它 iCloud / 订阅 ICS）的事件也会出现在 `occurrences ls` 里：`source` 是 `wecom` / `icloud` 等、`readOnly: true`，不能移动/跳过。

## 常用命令

所有命令输出 JSON（便于其他 AI 解析）；错误写到 stderr 且退出码非 0。

```powershell
onelook-cli health
onelook-cli schema                       # 机器可读的命令/端点/字段清单
onelook-cli series ls
onelook-cli series get <seriesId>
onelook-cli series create --title 周会 --date 2026-12-21 --time 10:00 --duration 60 `
  --rrule "FREQ=WEEKLY;BYDAY=MO" --notes "项目同步" --category 工作
onelook-cli series update <seriesId> --title 周会（改） --time 10:30
onelook-cli series delete <seriesId> --yes

onelook-cli occurrences ls                               # 今天起 7 天
onelook-cli occurrences ls --start 2026-12-21 --days 14
onelook-cli occurrences ls --start 2026-12-21 --end 2026-12-23 --source local --q 周会
onelook-cli occurrences skipped --start 2026-12-21 --days 7
onelook-cli occurrences move <occurrenceId> --start "2026-12-22 14:00" --minutes 60
onelook-cli occurrences move <occurrenceId> --date 2026-12-23        # 整天移到 12-23（all-day）
onelook-cli occurrences skip <occurrenceId>
onelook-cli occurrences restore <occurrenceId>
onelook-cli occurrences reset <occurrenceId>

onelook-cli projects ls
onelook-cli projects create --name 工作 --color "#3366ff"
onelook-cli projects update <projectId> --archive
onelook-cli projects delete <projectId> --yes

onelook-cli calendars ls
onelook-cli sync status
onelook-cli sync now
```

## 时间格式

- `--date` / `--start` / `--end`：`YYYY-MM-DD` 或 `YYYY-MM-DD HH:MM`（本机时区），也接受 RFC3339。
- `occurrences ls --end YYYY-MM-DD` **含当天**（自动算到次日 00:00）；`--days N` 从 `--start` 起算，默认 7 天。
- occurrence 输出同时给 `startMs`/`endMs`（epoch 毫秒，权威）与 `start`/`end`（`YYYY-MM-DD HH:MM`，本机时区，方便阅读）。
- 全天日程 `start` 为当天 00:00、`end` 为次日 00:00（右开，和 ICS 一致）。

## RRULE 示例

| 规则 | 含义 |
|---|---|
| （空字符串） | 一次性 |
| `FREQ=DAILY` | 每天 |
| `FREQ=WEEKLY;BYDAY=MO,WE,FR` | 每周一/三/五 |
| `FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR` | 工作日 |
| `FREQ=MONTHLY;BYMONTHDAY=15` | 每月 15 日 |
| `FREQ=MONTHLY;BYDAY=1MO` | 每月第一个周一 |
| `FREQ=YEARLY` | 每年 |

可追加 `;COUNT=10`（共 10 次）或 `;UNTIL=20261231T235959Z`。
`startDate` 是首次发生日期：工作日规则若从周六开始，第一次发生会落到下一个工作日。

## HTTP 端点

完整清单见 `onelook-cli schema`。摘要：

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/health` | 连通性 / PID / 端口 / 数据目录 |
| GET/POST | `/api/v1/series` | 列表（完整定义 + preview）/ 新建（`SeriesRequest`） |
| GET/PATCH/DELETE | `/api/v1/series/{id}` | 详情 / 局部修改（只传要改的字段）/ 删除 |
| GET | `/api/v1/occurrences` | 区间日程：`start`/`end` 或 `startMs`/`endMs`，可选 `source=local|external`、`q=关键字` |
| GET | `/api/v1/skipped-occurrences` | 已跳过列表（同样的区间参数） |
| PATCH | `/api/v1/occurrences/{id}` | 移动一次：`{"start":"2026-12-22 14:00","end":"2026-12-22 15:00","allDay":false}` |
| POST | `/api/v1/occurrences/{id}/skip` | 跳过本次 |
| POST | `/api/v1/occurrences/{id}/restore` | 恢复本次（保留移动过的位置） |
| POST | `/api/v1/occurrences/{id}/reset` | 重置回系列默认位置 |
| GET/POST | `/api/v1/projects` | 项目列表（含合成的「未分组」行）/ 新建 |
| PATCH/DELETE | `/api/v1/projects/{id}` | 局部修改（改名/颜色/排序/归档）/ 删除（系列变未分组，不删日程） |
| GET | `/api/v1/calendars` | 已注册日历（URL 已脱敏：去掉 query/userinfo） |
| GET/POST | `/api/v1/sync` | 同步状态 / 立即同步一轮 |

`SeriesRequest` 字段：`title`（必填）、`notes`、`category`、`projectId`（省略/null = 新建未分组、更新保持；`""` = 清除；非空必须存在）、`rrule`、`startDate`（必填 `YYYY-MM-DD`）、`defaultTime`（`HH:MM`，非全天必填）、`durationMinutes`（`<=0` 用默认 30）、`allDay`、`timezone`（默认 `Asia/Shanghai`）。

移动 payload 的 `start`/`end` 可传本机时间字符串或毫秒数；`allDay` 省略时沿用该 occurrence 当前的全天标记；全天的移动若省略 `end` 默认占一天。

错误响应统一为 `{"error": "..."}`，状态码：400 校验失败、403 Host 非法、404 不存在、415 写请求不是 JSON、500 服务端错误、503 应用未就绪。

## 响应示例

`onelook-cli occurrences ls --start 2026-12-21 --days 1`（节选）：

```json
[
  {
    "id": "55e269e67c8145b79042ba9c72f4ce12",
    "seriesId": "1f6c9a24-3d70-4b81-9e52-6a0d7c4b8e02",
    "title": "周会",
    "slotDate": "2026-12-21",
    "startMs": 1797818400000,
    "endMs": 1797822000000,
    "allDay": false,
    "status": "active",
    "projectId": "",
    "source": "local",
    "readOnly": false,
    "defaultStartMs": 1797818400000,
    "defaultEndMs": 1797822000000,
    "start": "2026-12-21 10:00",
    "end": "2026-12-21 11:00"
  }
]
```

外部只读事件同形，带 `source: "wecom" | "icloud" | ...`、`calendarId`、`readOnly: true`、`status: "external"` 与 `location`。
`series get` 的 `preview` 是接下来最多 3 次槽位（尚未物化时 `status: "preview"`）。

## 直接调 HTTP

CLI 只是很薄的客户端；排查或脚本直连时直接打 `http://127.0.0.1:<runtime.json 的 port>`：

```powershell
$port = (Get-Content "$env:APPDATA\OneLook\runtime.json" | ConvertFrom-Json).port
curl.exe "http://127.0.0.1:$port/api/v1/series"
curl.exe -X POST "http://127.0.0.1:$port/api/v1/series" `
  -H "Content-Type: application/json" `
  -d '{"title":"周会","startDate":"2026-12-21","defaultTime":"10:00","durationMinutes":60}'
```

注意：写请求必须带 `Content-Type: application/json`（否则 415）；`Host` 必须是 `127.0.0.1:<port>` / `localhost:<port>`（否则 403）。`occurrences` 查询的 `start`/`end` 是**右开**区间（与 CLI 的 `--end 日期含当天` 不同，CLI 会自动把日期结束换成次日 00:00）。

## 排查

| 现象 | 原因 / 处理 |
|---|---|
| `找不到 OneLook 运行时信息` | OneLook 没运行，或 `ONELOOK_DATA_DIR` 与桌面端不一致；启动 OneLook 后重试 |
| `无法连接 OneLook (http://127.0.0.1:...)` | `runtime.json` 已过期（OneLook 刚被杀掉/崩溃）——重新启动 OneLook；`runtime.json` 会在下次启动时重写 |
| `403 invalid host header` | 用 `localhost` 但端口没对上（`runtime.json` 里是真实端口），或用了非回环 Host |
| `415 Content-Type must be application/json` | 写请求没带 JSON Content-Type（CLI 会自动带） |
| `503 onelook: app is not ready` | OneLook 启动失败（如数据库被占用），看 `onelook.log` / 界面上的启动错误 |
| `404 ... not found / 不存在` | id 不存在或已被删除；先 `series ls` / `occurrences ls` 查真实 id |
| 端口不是 17322 | 17322 被占用，OneLook 选了随机端口；以 `runtime.json` 为准（或设 `ONELOOK_API_PORT` 固定） |

## 实现位置与测试

- `internal/apiconfig/` — 数据目录与 `runtime.json` 的读写（App 与 CLI 共用）。
- `api_server.go` — 本地 HTTP 服务生命周期、路由、Host/Content-Type 守卫、错误码映射。
- `api_handlers.go` — 全部处理函数（直接调用 App 的 Wails binding 方法）、可读时间字段、URL 脱敏。
- `app.go` — `startup` 里启动 API、`shutdown` 里关闭；`dataDir()` 复用 `apiconfig.DataDir()`。
- `cmd/onelook-cli/` — CLI 客户端。
- `api_server_test.go` — 服务端测试（生命周期、守卫、项目/系列/occurrence、runtime.json）。
- `api_cli_e2e_test.go` — 用真实 `onelook-cli.exe` 打真实 API 的端到端测试（未构建 CLI 时自动跳过）。
- `cmd/onelook-cli/main_test.go` — 客户端与时间解析测试。
- `skills/onelook/SKILL.md` — 给其他 AI 使用的 skill 源文件。

```powershell
go build -o build\bin\onelook-cli.exe .\cmd\onelook-cli   # 让端到端测试生效
go test ./...
```
