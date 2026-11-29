# OneLook

Windows 托盘日程软件：本地计划写进 iCloud「Sp Sync」日历，手机只读查看；企业微信与其它 iCloud 日历只读显示。
Go + Wails v2 + Vue 3 + FullCalendar。需求背景与验收用例见 `PLAN.md`（历史需求文档，不再更新）。

## 当前能力

- **周视图**（FullCalendar timeGrid）：本地计划可拖拽/改期，外部日历事件按所属日历的颜色浅色只读；切换周时自动滚到当周最早日程前 30 分钟（默认 08:00 为上限）。
- **循环计划**：本地存 RRULE，只把未来两周的 occurrence 物化成独立 VEVENT（不写 RRULE 到 iCloud）。
- **单次调整**：移动一次（`overridden`）、跳过/恢复（`skipped`），UID 不变、不产生副本。
  全天日程拖到时间格里按 30 分钟落位（不会变成 24 小时），时间格拖到全天行则占一整天。
- **项目归档**：系列归属某个项目；侧栏「项目归档」点项目就展开它下面的任务（循环任务带 `循环` 标识，点任务直接编辑），归档/恢复一键切换；**周视图永远显示全部日程**（项目是收纳，不是筛选）；删除项目只解绑，不删日程。
- **同步**：每 5 分钟（可配）读外部日历 → 物化 → 只写 `onelook-*` 到「Sp Sync」，指纹短路 + 412 单次探测重试 + `pending_deletes` 重试。日历读取、写日历回读、企业微信逐条 GET 并行；带 ETag 的资源直接复用缓存，企业微信未变化的日程不再重新 GET。本机实测稳态一轮 **0.9–1.4s**，冷启动偶发 2–6s（企业微信 REPORT 的服务器响应时间本身在波动；iCloud + 回读 + 规划约 0.5s）。首次升级或日程变更后会重新拉取。日志打印每轮 `round finished in …` 与各日历耗时。
- **日历配色**：iCloud 把 `calendar-color` 放在 Apple 命名空间（`apple.com/ns/ical`），企业微信用 calendarserver 命名空间，且服务器可能把属性拆到多个 propstat —— PROPFIND 两个命名空间都问、合并同一 response 的所有成功 propstat、统一成 `#rrggbb`。仍然没有颜色的日历可在设置里手动指定（独立列 `color_override`，重新发现日历不会覆盖），没指定时前端按 id 取稳定的回退色（色块 = 可编辑，空心圈 = 只读）。
- **腾讯会议**：外部日程描述里识别「腾讯会议号 / 入会密码 / 邀请链接」，详情页只显示会议号 + 密码（描述里的会议行会被剥掉），一键复制，`加入会议` 通过 `wemeet://page/inmeeting?meeting_code=…` 调起本机客户端；Go 侧重建设校验后的 URL 再交给 ShellExecute，不把原文拼进命令行。
- **手机删除回读**（Phase 2）：只对 `onelook-*` 做每轮 `PROPFIND Depth:1`（只取 href/getetag），连续两轮缺失 + PUT 超 5 分钟 + 404 确认才标记 `phone_deleted`，不会重建。
- **其它**：托盘三态图标、单实例、关闭隐藏、开机启动（HKCU Run）、DPAPI 存密码、文件日志（脱敏）、SQLite 备份导出。

## 构建 / 运行 / 交付

`main.go` 用 `//go:embed all:frontend/dist` 嵌前端，必须先构建前端：

```powershell
npm --prefix frontend install
npm --prefix frontend test          # 128 条纯 node 断言
npm --prefix frontend run build
go build ./...
go test ./...

wails build -platform windows/amd64 -ldflags "-H windowsgui"
# -> build\bin\OneLook.exe
```

**每次交付都必须重新打包**：跑完 `wails build` 并确认 `build\bin\OneLook.exe` 更新过；只跑 `go build` / `npm run build` 不算交付（exe 内嵌 `frontend/dist`，不重新打包用户看不到前端改动）。

打包前先退出正在运行的 OneLook：`wails build` 会把被占用的 exe 改名成 `OneLook.exe~`。

## 数据与凭据

- 数据库/导出/日志：`%APPDATA%\OneLook\`（`onelook.db`、`onelook-export.json`、`onelook.log`；`ONELOOK_DATA_DIR` 可覆盖）。
- 密码：DPAPI 加密文件 `<数据目录>\secrets\`，不写 SQLite、不进日志。
- `key.txt` 是本机真实凭据，已被 `.gitignore` 排除，任何代码都不读它。

## 已知限制

- 手机端是只读展示：在手机上改时间/标题不回传（删除会通过 Phase 2 回读标记为「手机删除」）。
- 只展示未来两周的物化结果；窗口外的历史行保留但不更新。
- 某些企业微信日历的 CalDAV 对象取不到正文（列表有条目、每条 GET 404），此类日历在设置里取消勾选即可，OneLook 侧无法修复。
- 「提醒」等 VTODO 列表不是事件日历，勾选也不会显示事件。
- 归档项目目前只收起货架与「新建计划」下拉，已物化的循环仍按计划推送；「归档 = 停止未来推送」需要另做（涉及物化与远端删除）。
- iCloud 某些账号/日历不发布颜色，此时用设置里的手动取色；手动色优先于服务器色。
