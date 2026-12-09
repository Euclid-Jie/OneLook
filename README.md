# OneLook

Windows 托盘日程软件：本地计划写进 iCloud「Sp Sync」日历，手机端只读查看；企业微信和其它 iCloud 日历只读显示。

Go + Wails v2 + Vue 3 + FullCalendar，单文件 exe，本地 SQLite 是唯一编辑源。

## 功能

- **周视图**：FullCalendar timeGrid，本地计划可拖拽/改期；外部日历事件按所属日历的颜色浅色只读。时间重叠的日程并排分栏，不会互相叠压。
- **循环计划**：本地存 RRULE，只把未来两周的 occurrence 物化成独立 VEVENT；不写 RRULE 到 iCloud。
- **单次调整**：移动一次、跳过/恢复本次；UID 不变，不产生副本。
- **点击**：左键单击本地计划直接打开「编辑整个系列」；右键弹五项菜单（编辑本次 / 编辑系列 / 跳过本次 / 恢复本次 / 删除系列）。外部只读事件左键看详情，没有菜单。
- **项目归档**：系列归属某个项目；侧栏展开项目查看任务，归档/恢复一键切换；周视图永远显示全部日程（项目是收纳，不是筛选）。
- **只读日历**：企业微信、iCloud 其它日历只读；日历颜色可手动覆盖。
- **订阅 ICS**：设置里粘一个 `.ics` 链接（节假日、赛程、别人共享的日历）即可只读订阅；条件 GET（ETag / Last-Modified），未变化时一个 304 就结束；解析失败保留旧缓存，只把错误记在那个订阅上。
- **同步**：按间隔读取外部日历 → 物化窗口 → 只写 `onelook-*` 到写日历；指纹短路、412 重试、`pending_deletes` 重试、手机删除回读。
- **腾讯会议**：从外部日程描述识别会议号/密码/邀请链接，校验后一键入会。
- **托盘**：左键点击图标直接显示并聚焦窗口，右键弹菜单；关闭窗口隐藏到托盘、三态图标、单实例、开机启动、DPAPI 存密码、文件日志、退出时 JSON 导出。

## 打包（Windows）

### 环境要求

- Windows 10 / 11
- Go 1.23+
- Node.js 18+（含 npm）
- Wails v2 CLI：

  ```powershell
  go install github.com/wailsapp/wails/v2/cmd/wails@latest
  ```

- WebView2 Runtime（Windows 10/11 一般已内置）

检查环境：

```powershell
go version
node -v
wails doctor
```

### 一次完整打包

```powershell
cd OneLook

# 1. 前端依赖（测试和手动构建需要；wails build 也会自动安装）
npm --prefix frontend install

# 2. 测试
npm --prefix frontend test
go test ./...

# 3. 打包（前端会被内嵌进 exe）
wails build -platform windows/amd64 -ldflags "-H windowsgui"
```

产物：`build\bin\OneLook.exe`。单文件，无需额外 DLL；目标机只需要 WebView2。

### 打包注意事项

- **打包前先退出正在运行的 OneLook**。exe 被占用时 Wails 会把它改名为 `OneLook.exe~`，新包不会覆盖旧文件。
- **只跑 `go build ./...` 或 `npm run build` 不算打包**：exe 内嵌 `frontend/dist`，前端改动必须重新执行 `wails build`。
- 改版本号：改 `wails.json` 的 `info.productVersion`，重新打包后 exe 属性里的版本随之更新；`build/windows/info.json` 只是模板，一般不用动。
- 修改托盘/窗口图标：`build/windows/icon.ico`、`build/appicon.png`（重生成图标可用 `go run ./tools/icongen`）。

### 开发模式

```powershell
wails dev
```

### 只构建前端

```powershell
npm --prefix frontend run build   # -> frontend/dist
```

`main.go` 通过 `//go:embed all:frontend/dist` 把该目录打进 exe。

## 安装与运行

直接运行 `build\bin\OneLook.exe`：

- 首次启动在「设置」里填企业微信 / iCloud 的 CalDAV 地址与账号，点「加载日历」勾选只读日历。
- 选择一个 iCloud 日历作为写日历（会自动预选名为 `Sp Sync` 的日历）。
- 不填任何账号也能用：在「设置 → 订阅 ICS」粘一个 `.ics` 链接，点「添加订阅」即刻生效。
- 关闭窗口只隐藏到托盘；左键点击托盘图标直接显示窗口，右键菜单可打开主窗口、立即同步、设置、退出。

## 数据与凭据

- 数据目录：`%APPDATA%\OneLook\`
  - `onelook.db`：本地 SQLite（唯一编辑源）
  - `onelook-export.json`：退出时自动导出的 JSON 备份
  - `onelook.log`：诊断日志（已脱敏、有大小上限）
  - `secrets\`：DPAPI 加密的密码
- 环境变量 `ONELOOK_DATA_DIR` 可覆盖数据目录。
- 密码只走 DPAPI，不写 SQLite、不写日志、不写导出。

## 测试

```powershell
npm --prefix frontend test   # node --test：纯函数模型 + UI 契约
go test ./...
```

## 已知限制

- Windows only（Wails、DPAPI、systray）。
- 手机端只读：在手机上改时间/标题不回传；删除会被回读标记为「手机删除」，不会重建。
- 只物化未来两周；窗口外的历史行保留但不再更新。
- **订阅 ICS 是只读的单向通道**：只 GET，不写回，不支持私密（Basic/Digest 认证）的订阅；地址里带账号密码会被拒绝，需要认证的订阅请换成带 token 的只读链接。
- **订阅地址本身就是凭据**：很多 `.ics` 链接（iCloud「日历共享 → 公开」、Google secret address）把访问权放在 query 里，所以它会明文存在 `onelook.db` 和 `onelook-export.json` 里。日志与错误信息只出现脱敏后的 URL（去掉 query 与 userinfo）。
- 订阅的整份 `.ics` 都会进缓存（上限 8 MiB），不受「读取窗口 ±4 周」限制。
- 某些企业微信日历的 CalDAV 对象取不到正文（列表有条目、逐条 GET 404），只能取消勾选。
- 项目是归档不是筛选：已归档项目目前仍会物化和推送，暂不支持「归档 = 停推」。
- 只读日历的刷新不会重绘当前周视图：定时同步更新缓存后，点「上一周/下一周」或「立即同步」才看到手机端的新时间（只有本地计划的物化变化会推送 `occurrence:changed`）。

## 技术栈

Go 1.23+ · Wails v2 · Vue 3 · Vite · Pinia · FullCalendar 6 · modernc.org/sqlite · getlantern/systray

## 目录

```
main.go / app.go / tray.go / window.go / scheduler.go   应用入口、Wails bindings、托盘、同步定时器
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

## License

[MIT](LICENSE) © 2026 OneLook contributors
