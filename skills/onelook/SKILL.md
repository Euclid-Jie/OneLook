---
name: onelook
description: 操作 OneLook 桌面日程软件：新建/修改循环日程、查询某段日期的日程、移动/跳过/恢复单次日程、管理项目、查看同步状态。仅当用户明确要求操作 OneLook / 安排或查询日程时使用。
license: MIT
disable-model-invocation: true
compatibility: 需要 OneLook 桌面端正在运行；onelook-cli 已在 PATH（否则用完整路径 W:\WorkSpace\OneLook\build\bin\onelook-cli.exe）。
metadata:
  agent_created: true
---

# OneLook 日程操作

**只用 `onelook-cli` 操作。** 不要直接读写 OneLook 的 `onelook.db`，不要 `taskkill` 或重启 `OneLook.exe`。
CLI 走 OneLook 进程内的本地 HTTP API（仅 127.0.0.1、无 Token），界面、物化窗口和同步队列会同步生效。

## 前置检查

```bash
onelook-cli health
```

- 报「找不到 OneLook 运行时信息」或「无法连接」：OneLook 桌面端没在运行，让用户先启动它（数据目录默认 `%APPDATA%\OneLook`，端口写在 `runtime.json`）。
- `onelook-cli` 不在 PATH 时用完整路径 `W:\WorkSpace\OneLook\build\bin\onelook-cli.exe`。
- 不确定命令或字段时执行 `onelook-cli schema`（JSON：全部命令、端点、字段、时间格式）。

## 核心概念（先看懂再动手）

- **series（日程系列）**：日程定义 = 标题 + 循环规则 RRULE + 首次日期 + 时间/时长（或全天）+ 项目。
  - 一次性日程 = `rrule` 为空字符串。
  - `series ls` / `series get <id>` 返回完整定义（含未来 3 次 `preview`）。
- **occurrence（单次日程）**：物化窗口（**今天 00:00 起 15 天**）内某一天的具体日程，有自己的 `id`。
  - **移动一次、跳过本次、恢复本次、重置**都用 occurrence id（先 `occurrences ls` 查）。
  - 移动后 `slotDate` 不变（iCloud UID 依赖它），`status` 变 `overridden`。
  - **窗口外的日期没有 occurrence 行**：更远的计划只在 series 的 `preview` 里（`status: "preview"`），进入窗口才会物化。给远期日期建一次性日程是允许的，但 `occurrences ls` 暂时查不到它。
- **外部只读事件**（企业微信 / 其它 iCloud / 订阅 ICS）：也在 `occurrences ls` 里出现，`source` 为 `wecom` / `icloud` 等、`readOnly: true`，不能移动/跳过。

## 输出与错误约定

- 成功：stdout 为缩进 JSON；失败：stderr `error: <消息> (HTTP <状态码>)`，退出码 1。
- 状态码：400 参数/校验错误；403 Host 非法；404 id 或项目不存在；415 写请求不是 JSON；503 应用未就绪。
- occurrence 的 `start` / `end` 是 `YYYY-MM-DD HH:MM`（本机时区，方便阅读）；`startMs` / `endMs` 是 epoch 毫秒（权威）。全天日程 `end` 是次日 00:00（右开）。
- `occurrence.status`：`active`（默认）| `overridden`（移动过）| `skipped`（跳过）| `preview`（尚未物化）| `external`（只读外部事件）。

## 命令速查

| 需求 | 命令 |
|---|---|
| 所有日程系列 | `onelook-cli series ls` |
| 单个系列详情（含 3 次 preview） | `onelook-cli series get <seriesId>` |
| 新建一次性日程 | `onelook-cli series create --title T --date YYYY-MM-DD --time HH:MM --duration MIN [--notes S] [--category C] [--project ID]` |
| 新建全天 / 循环日程 | `onelook-cli series create --title T --date YYYY-MM-DD [--all-day] [--time HH:MM --duration MIN] --rrule "FREQ=WEEKLY;BYDAY=MO"` |
| 修改系列（只传要改的） | `onelook-cli series update <seriesId> [--title T] [--date D] [--time HH:MM] [--duration MIN] [--all-day] [--rrule R] [--notes S] [--category C] [--project ID]` |
| 删除系列 | `onelook-cli series delete <seriesId> --yes` |
| 查某段时间日程 | `onelook-cli occurrences ls [--start DATE] [--end DATE] [--days N] [--source all\|local\|external] [--q 关键字]` |
| 查已跳过 | `onelook-cli occurrences skipped [--start DATE] [--end DATE] [--days N]` |
| 移动一次 | `onelook-cli occurrences move <occurrenceId> --start "YYYY-MM-DD HH:MM" [--end "..." \| --minutes N] [--all-day]` |
| 整天移到某天 | `onelook-cli occurrences move <occurrenceId> --date YYYY-MM-DD` |
| 跳过 / 恢复 / 重置本次 | `onelook-cli occurrences skip <occurrenceId>` / `restore <occurrenceId>` / `reset <occurrenceId>` |
| 项目 | `onelook-cli projects ls \| create --name N [--color "#RRGGBB"] [--sort-order N] [--archived] \| update <id> [--name N] [--color C] [--sort-order N] [--archive\|--unarchive] \| delete <id> --yes` |
| 日历列表 | `onelook-cli calendars ls` |
| 同步状态 / 立即同步 | `onelook-cli sync status` / `onelook-cli sync now` |
| 机器可读说明 | `onelook-cli schema` |

## 时间与 RRULE 要点

- `--date` / `--start` / `--end`：`YYYY-MM-DD` 或 `YYYY-MM-DD HH:MM`（本机时区）；也接受 RFC3339。
- `occurrences ls` 默认**今天 00:00 起 7 天**。`--end YYYY-MM-DD` **含当天**；`--days N` 从 `--start` 起算（默认 7 天）。
- 非全天日程必须给 `--time HH:MM`；时长不给默认 30 分钟。
- 全天日程加 `--all-day`（不需要 `--time`）。从全天改回定时：`series update <id> --all-day=false --time 09:00 --duration 60`。
- RRULE（RFC 5545，`--rrule`）：
  - `FREQ=DAILY` 每天；`FREQ=WEEKLY;BYDAY=MO,WE,FR` 每周一三五；`FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR` 工作日
  - `FREQ=MONTHLY;BYMONTHDAY=15` 每月 15 日；`FREQ=MONTHLY;BYDAY=1MO` 每月第一个周一；`FREQ=YEARLY` 每年
  - 可追加 `;COUNT=10` 或 `;UNTIL=20261231T235959Z`
  - `startDate` 是首次发生日期：工作日规则从周六开始的话，第一次发生落到下周一。
- 时间参数里的「今天 / 明天 / 下周一」由你先换算成真实日期再传给 CLI，不要把中文相对时间直接传进去。
- 同一槽位一天只物化一次；给 series 改 `rrule`/`time`/`date` 会重建窗口内未跳过/未移动的 occurrence，并返回 `warnings` 提示哪些单独调整会丢失。

## 常见需求 → 做法

1. **「明天下午 3 点开个会，1 小时」**：先算日期 D → `series create --title 开会 --date D --time 15:00 --duration 60` → 记下返回的 `id`；用 `occurrences ls --start D --days 1` 确认 occurrence 已生成。
2. **「每周一 10 点周会」**：`series create --title 周会 --date <下一个周一> --time 10:00 --duration 60 --rrule "FREQ=WEEKLY;BYDAY=MO"`。
3. **「这周有什么安排」**：`occurrences ls --start <本周一> --days 7`（输出按时间排序，含外部只读事件；`source: "local"` 是本地计划）。
4. **「找一下关于 X 的日程」**：`occurrences ls --q X --days 14`（或 `series ls` 看全部系列定义）。
5. **「把明天那个会改到 4 点」**：`occurrences ls --start <明天> --days 1 --q 会` 拿 `id` → `occurrences move <id> --start "<明天> 16:00" --minutes 60`（只改这一次）。
6. **「以后周会都改成 10:30」**：`series ls` 找到系列 `id` → `series update <seriesId> --time 10:30`。
7. **「明天那个会不开了」**：`occurrences ls` 拿 `id` → `occurrences skip <id>`；想恢复用 `occurrences restore <id>`；移到别的时段用 `occurrences move`；挪回系列默认时间用 `occurrences reset <id>`。
8. **「把这个日程归到工作项目」**：`projects ls` 找项目 `id`（没有就 `projects create --name 工作`）→ `series update <seriesId> --project <projectId>`；清归属传 `--project ""`。
9. **「删掉这个循环日程」**：`series ls` 找 `id` → `series delete <id> --yes`（会同时排期删除远端 iCloud 事件）。只删一次用 `occurrences skip`。
10. **「手机/iCloud 同步了吗」**：`sync status` 看 `pendingChanges` / `lastError`；需要立刻推送用 `sync now`（会真的联网跑一轮）。

## 不要做

- 不要直接读写 `%APPDATA%\OneLook\onelook.db`（或任何 OneLook 数据库文件），也不要 `taskkill` / 重启 / 拉起 `OneLook.exe`。
- 不要猜 series id / occurrence id / project id：先 `series ls`、`occurrences ls`、`projects ls` 查真实 id。
- 不要把外部只读事件当成本地计划去修改（`readOnly: true` 的移动/跳过会被服务端拒绝或无效）。
- 不要绕过 CLI 手写 HTTP 请求；排查问题时才考虑 `curl`（写请求必须带 `Content-Type: application/json`）。
