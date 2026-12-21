<div align="center">

<img src="onelook-icon.svg" alt="OneLook" width="72" height="72" />

# OneLook

**轻量级 Windows 托盘日程聚合软件 — 本地 SQLite 为唯一编辑源**

[![Release](https://img.shields.io/github/v/release/Euclid-Jie/OneLook?color=blue)](https://github.com/Euclid-Jie/OneLook/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/Platform-Windows%2010%2F11-0078D6?logo=windows)](https://github.com/Euclid-Jie/OneLook/releases)
[![Wails v2](https://img.shields.io/badge/Built%20with-Wails%20v2%20%2B%20Go%20%2B%20Vue%203-42b883)](https://wails.io)

**简体中文** | [English](README_EN.md)

</div>

---

**OneLook** 是一款单文件 Windows 托盘日程应用：将本地计划单向同步至 iCloud「Sp Sync」日历供手机端只读查看，同时聚合显示企业微信、其它 iCloud 日历和任意 `.ics` 订阅日历。基于 **Go + Wails v2 + Vue 3 + FullCalendar** 构建，本地 SQLite 为唯一编辑源，零外部运行依赖。

## 核心功能

- **周视图**：FullCalendar `timeGrid`，本地计划可直接拖拽改期；外部日历按所属日历颜色浅色只读展示；重叠日程自动并排分栏，互不叠压。
- **循环计划**：本地保存 RRULE，只把未来两周的 occurrence 物化成独立 VEVENT 写入 iCloud，不向 iCloud 写复杂 RRULE。
- **单次调整**：支持移动单次、跳过/恢复本次；UID 保持不变，不产生重复副本。
- **直觉化交互**：左键单击本地计划直接编辑整个系列；右键弹出五项菜单（编辑本次 / 编辑系列 / 跳过本次 / 恢复本次 / 删除系列）；外部只读事件左键查看详情。
- **项目归档**：系列可归属指定项目，侧栏展开查看任务并支持一键归档/恢复；周视图始终呈现全部日程（项目仅作收纳，不做筛选）。
- **多源只读日历**：支持聚合企业微信、iCloud 其它日历，并可自定义覆盖显示颜色。
- **订阅 ICS**：粘贴 `.ics` 链接（节假日、赛程、共享日历等）即可只读订阅；支持条件 GET（`ETag` / `Last-Modified`），未变化时 304 跳过，解析失败时保留旧缓存。
- **稳健同步**：定时拉取外部日历 → 窗口物化 → 仅写 `onelook-*` 到写日历；支持指纹短路、412 冲突重试、`pending_deletes` 重试与手机端删除回读。
- **腾讯会议一键入会**：从日程描述（外部只读事件与本地计划均支持）识别会议号、密码与邀请链接，校验后一键拉起入会。
- **本地 CLI（AI 接入）**：进程内 `127.0.0.1` HTTP API + `onelook-cli`，供本机其他 AI / 脚本新建/修改/查询日程、移动/跳过单次日程、管理项目；无 Token（单人本机），OneLook 启动后自动监听。
- **对话新建**：工具栏「对话新建」打开文字对话面板，在「设置 → AI 对话新建」配好 OpenAI 兼容接口（接口地址 / 模型 ID / DPAPI 存的 API Key）后，用一句话描述日程（也可以直接粘贴一整段会议通知）；AI 只给出建议卡片，点「填入新建计划」才打开编辑框并走正常 `CreateSeries` 保存（不会静默创建）。本地计划带会议号/密码时，编辑弹窗里同样有会议号/密码与「加入会议」。
- **托盘与安全**：左键点击托盘图标直接唤醒聚焦，右键弹菜单；关闭窗口隐藏至托盘、三态图标、单实例、开机自启、Windows DPAPI 加密存密码、脱敏日志、退出自动 JSON 备份。

---

## 下载与快速开始

前往 [Releases](https://github.com/Euclid-Jie/OneLook/releases) 下载单文件可执行程序 **`OneLook.exe`**，双击即可运行（Windows 10/11 通常已内置 WebView2 Runtime）：

1. 首次启动后进入 **设置**，填入企业微信 / iCloud 的 CalDAV 地址与账号，点击 **加载日历** 勾选只读日历。
2. 选择一个 iCloud 日历作为写日历（会自动预选名为 `Sp Sync` 的日历）。
3. **不填任何账号也能用**：在 **设置 → 订阅 ICS** 粘贴一个 `.ics` 链接，点击 **添加订阅** 即可生效。
4. 关闭主窗口会隐藏到系统托盘；左键点击托盘图标立即显示窗口，右键菜单可进行同步、设置或退出。

### 本地 CLI（AI 接入）

OneLook 启动后会在 `127.0.0.1`（默认端口 `17322`，被占用时自动换；`ONELOOK_API_PORT` 可覆盖）监听一个本机 HTTP API，配套命令行客户端 `onelook-cli` 让本机的其他 AI / 脚本直接操作日程（无需在设置里启用）：

- 新建/修改/删除日程系列（`series`）、查询某段时间的日程与已跳过列表、移动/跳过/恢复/重置单次日程（`occurrences`）、管理项目、查看同步状态或立即同步。
- 所有操作复用桌面端 App 方法：物化窗口、同步队列、界面刷新（Wails 事件 `occurrence:changed`）与手动操作一致。
- **无 Token / 密钥**（单人本机）：只监听 `127.0.0.1`，校验回环 `Host` 头，写请求必须是 `application/json`，不返回 CORS 头；端口写在数据目录的 `runtime.json`。
- 成功写操作在 `onelook.log` 留一行审计（`api POST /api/v1/... -> 200`）。

```powershell
# 构建 CLI（产物 build\bin\onelook-cli.exe）
go build -o build\bin\onelook-cli.exe .\cmd\onelook-cli

onelook-cli health
onelook-cli series create --title 周会 --date 2026-12-21 --time 10:00 --duration 60 --rrule "FREQ=WEEKLY;BYDAY=MO"
onelook-cli occurrences ls --start 2026-12-21 --days 14
onelook-cli occurrences move <occurrenceId> --start "2026-12-22 14:00" --minutes 60
onelook-cli occurrences skip <occurrenceId>
```

完整命令、HTTP 端点、时间/RRULE 约定，以及给其他 AI 使用的 Skill（`skills/onelook/SKILL.md`，设置了 `disable-model-invocation`，需显式调用）见 [docs/onelook-cli.md](docs/onelook-cli.md)。

---

## 数据与凭据安全

- 默认数据目录：`%APPDATA%\OneLook\`（可通过环境变量 `ONELOOK_DATA_DIR` 覆盖）
  - `onelook.db`：本地 SQLite（唯一编辑源）
  - `onelook-export.json`：退出时自动导出的 JSON 备份
  - `onelook.log`：诊断日志（已自动脱敏、带大小上限）
  - `secrets\`：通过 Windows DPAPI 加密保存的凭据（CalDAV 密码，以及对话新建的 API Key `onelook/ai/api_key`）
  - `runtime.json`：本地 CLI API 的监听端口（OneLook 运行时存在，退出时删除）
- **密码只走 DPAPI**，绝不写入 SQLite、日志或导出文件。

---

## 从源码构建（Windows）

### 环境要求

- Windows 10 / 11（含 WebView2 Runtime）
- Go 1.23+
- Node.js 18+（含 npm）
- Wails v2 CLI：`go install github.com/wailsapp/wails/v2/cmd/wails@latest`

```powershell
# 检查环境
go version
node -v
wails doctor
```

### 完整打包步骤

```powershell
cd OneLook

# 1. 安装前端依赖（测试与手动构建需要；wails build 也会自动安装）
npm --prefix frontend install

# 2. 运行测试
npm --prefix frontend test
go build -o build\bin\onelook-cli.exe .\cmd\onelook-cli   # 可选：让 CLI 端到端测试从 skip 变为执行
go test ./...

# 3. 打包单文件 exe（前端通过 go:embed 内嵌）
wails build -platform windows/amd64 -ldflags "-H windowsgui"
```

`api_cli_e2e_test.go` 会用真实的 `onelook-cli.exe` 打真实 loopback API（临时数据库，不碰真实数据）；未构建 CLI 时该用例自动跳过。

产物位于 `build\bin\OneLook.exe`（单文件，无需额外 DLL）。

### 打包与开发提示

- **打包前请先退出正在运行的 OneLook**，否则 exe 被占用时 Wails 会将其改名为 `OneLook.exe~`，新包无法覆盖旧文件。
- **前端改动必须重新执行 `wails build`**：`main.go` 通过 `//go:embed all:frontend/dist` 打包前端，仅跑 `go build ./...` 不会包含最新前端。
- 修改版本号：更新 `wails.json` 中的 `info.productVersion` 后重新打包。
- 修改图标：替换 `build/windows/icon.ico`、`build/appicon.png`（可用 `go run ./tools/icongen` 重新生成）。
- 开发模式（热重载）：`wails dev`；仅构建前端：`npm --prefix frontend run build`。

---

## 已知限制

- **仅支持 Windows**（依赖 Wails、DPAPI、systray）。
- **手机端只读**：在手机端修改时间或标题不回传；在手机端删除会被回读并标记为“手机删除”，不会重新创建。
- **两周物化窗口**：循环计划只物化未来两周；窗口外的历史记录保留但不再更新。
- **订阅 ICS 限制**：只读单向通道（仅 GET），不支持 Basic/Digest 认证或 URL 中携带账号密码，需使用带 token 的只读链接；整份 `.ics` 缓存上限为 8 MiB。日志与报错信息中会自动对订阅 URL 做脱敏处理。
- 部分企业微信日历的 CalDAV 对象可能列表可见但逐条 GET 返回 404，需取消勾选。
- 项目归档仅用于侧栏收纳，已归档项目仍会继续物化与推送。
- 只读日历定时刷新缓存后，需切换周次或点击“立即同步”以重绘当前周视图。

---

## 技术栈与目录结构

**技术栈**：Go 1.23+ · Wails v2 · Vue 3 · Vite · Pinia · FullCalendar 6 · `modernc.org/sqlite` · `getlantern/systray`

```text
main.go / app.go / tray.go / window.go / scheduler.go   应用入口、Wails bindings、托盘、同步定时器
ai_bindings.go / internal/ai                           对话新建：OpenAI 兼容 /chat/completions（只提议，不写库）
api_server.go / api_handlers.go                        本地 CLI HTTP API（loopback、无 Token）
cmd/onelook-cli     CLI 客户端（onelook-cli.exe）
internal/apiconfig  数据目录与 runtime.json 约定（App 与 CLI 共用）
internal/caldav     CalDAV 发现、只读抓取、写入边界、颜色归一
internal/feed       订阅 .ics 的 HTTP GET（条件 GET、大小上限、只读）
internal/netguard   传输安全规则（https，明文 http 仅 loopback）与 URL 脱敏
internal/ics        ICS 解析/生成、时区（IANA 优先，VTIMEZONE 兜底 TZ08）
internal/recurrence 循环规则展开、窗口物化、单次移动/跳过
internal/store      SQLite schema（v6）与持久化
internal/sync       同步轮、外部日历读取、写日历回读
internal/secret     DPAPI 凭据
internal/lifecycle  单实例、托盘状态、开机启动、退出策略
internal/shell      Windows URL 启动（ShellExecuteW）
internal/trayicon   托盘图标
frontend/src        Vue 3 + FullCalendar 周视图与各弹窗
frontend/test       node --test 测试
tools/icongen       图标生成
```

---

## License

[MIT](LICENSE) © 2026 OneLook contributors
