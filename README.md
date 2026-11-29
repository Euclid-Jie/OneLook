# OneLook

Windows 托盘日程软件：本地计划写进 iCloud「Sp Sync」日历，手机只读查看；企业微信与其它 iCloud 日历只读显示。
Go + Wails v2 + Vue 3 + FullCalendar。需求背景与验收用例见 `PLAN.md`（历史需求文档，不再更新）。

## 当前能力

- **周视图**（FullCalendar timeGrid）：本地计划可拖拽/改期，外部日历事件浅色只读。
- **循环计划**：本地存 RRULE，只把未来两周的 occurrence 物化成独立 VEVENT（不写 RRULE 到 iCloud）。
- **单次调整**：移动一次（`overridden`）、跳过/恢复（`skipped`），UID 不变、不产生副本。
- **项目分组**：系列归属某个项目，侧栏按项目分桶/筛选、带系列计数；删除项目只解绑，不删日程。
- **同步**：每 5 分钟（可配）读外部日历 → 物化 → 只写 `onelook-*` 到「Sp Sync」，指纹短路 + 412 单次探测重试 + `pending_deletes` 重试。
- **手机删除回读**（Phase 2）：只对 `onelook-*` 做每轮 `PROPFIND Depth:1`（只取 href/getetag），连续两轮缺失 + PUT 超 5 分钟 + 404 确认才标记 `phone_deleted`，不会重建。
- **其它**：托盘三态图标、单实例、关闭隐藏、开机启动（HKCU Run）、DPAPI 存密码、文件日志（脱敏）、SQLite 备份导出。

## 构建 / 运行

`main.go` 用 `//go:embed all:frontend/dist` 嵌前端，必须先构建前端：

```powershell
npm --prefix frontend install
npm --prefix frontend test          # 108 条纯 node 断言
npm --prefix frontend run build
go build ./...
go test ./...

wails build -platform windows/amd64 -ldflags "-H windowsgui"
# -> build\bin\OneLook.exe
```

构建前先退出正在运行的 OneLook：`wails build` 会把被占用的 exe 改名成 `OneLook.exe~`。

## 数据与凭据

- 数据库/导出/日志：`%APPDATA%\OneLook\`（`onelook.db`、`onelook-export.json`、`onelook.log`；`ONELOOK_DATA_DIR` 可覆盖）。
- 密码：DPAPI 加密文件 `<数据目录>\secrets\`，不写 SQLite、不进日志。
- `key.txt` 是本机真实凭据，已被 `.gitignore` 排除，任何代码都不读它。

## 已知限制

- 手机端是只读展示：在手机上改时间/标题不回传（删除会通过 Phase 2 回读标记为「手机删除」）。
- 只展示未来两周的物化结果；窗口外的历史行保留但不更新。
- 某些企业微信日历的 CalDAV 对象取不到正文（列表有条目、每条 GET 404），此类日历在设置里取消勾选即可，OneLook 侧无法修复。
- 「提醒」等 VTODO 列表不是事件日历，勾选也不会显示事件。
