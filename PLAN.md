# OneLook — 实施计划（给 ship）

> 状态：计划，未开工。
> 目标：用 Go + Wails 做一个 PyLot 风格的托盘桌面日程软件 `OneLook.exe`，替代 SP + wecom-icloud-bridge 插件。
> 新项目目录：`W:\WorkSpace\OneLook`。**不要动 PyLot 的数据库/进程**，只参考它的 Wails + systray 结构。

---

## 0. 分期（先做简单版）

### Phase 1（MVP，本次实现）

- 本地计划只写 `Sp Sync`；**不读 `Sp Sync`**。
- 企业微信 / iCloud 其它日历只读。
- 循环只物化未来两周；支持本地“跳过某一次 / 单独移动某一次”。
- 手机端是**只读展示端**：在手机上删除或改时间，Phase 1 不回传。
  - 手机删掉某条后，OneLook 不会知道；只要本地内容不变，就不会主动重建；但本地之后修改了该 occurrence 或系列，可能会重新写回。
  - 要删除/修改，请在 OneLook 里操作。

### Phase 2（后续）

- 回读 `Sp Sync` 的 `onelook-*` 事件：手机删除 → 标记 `skipped/phone_deleted`，不重建。
- 可选：手机改时间 → 回传为 `overridden`。
- 每天首次全量 etag 查询兜底。

---

## 1. 需求边界（已确认）

### 要做

- 一个本地周视图规划表，可以新建/编辑/删除计划。
- **只读**企业微信 CalDAV 的选中日历，显示为只读事件。
- **只读** iCloud 选中日历（例如 `work`），显示为只读事件。
- 本地计划**只写** iCloud 的 `Sp Sync` 日历（名字不变；配置里存日历 URL/ID）。
- 循环计划：本地保存循环规则，**只把未来两周的 occurrence 物化成独立的 iCloud VEVENT**。
- 支持“跳过某一次”和“单独移动某一次”。
- Wails + systray 托盘常驻；关闭窗口隐藏到托盘；单实例；`OneLook.exe`。
- 无提醒、无计时、无休息、无任务勾选、无项目/标签体系。

### 不做

- **不写企业微信**（任何方法都不写）。
- 不创建/不修改企业微信应用，不需要 corpsecret / access_token。
- 不做手机端 App；手机通过 iCloud 日历看 `Sp Sync`。
- **Phase 1 不做 `Sp Sync` 回读**；手机端删除/改时间不回传。Phase 2 再做。
- 不写 RRULE 到 iCloud（循环靠“未来两周物化”实现，不靠 iCloud 展开）。
- 不做外部日历事件的编辑/回写。

### 数据流

```
企业微信 ──只读 CalDAV──► OneLook ──本地计划──► iCloud「Sp Sync」──► iPhone
iCloud 其它日历 ──只读 CalDAV──► OneLook
```

---

## 2. 技术栈与工程形态

照 PyLot（`W:\WorkSpace\PyLot`）的形态，但代码全新：

| 层 | 选型 |
|---|---|
| 后端 | Go 1.23+，Wails v2（latest stable，当前 v2.9.x） |
| 前端 | Vue 3 + Vite + Pinia（Wails `vue` 模板起步） |
| 周视图 / 拖拽 | FullCalendar v6（`@fullcalendar/vue3` + `@fullcalendar/timegrid` + `@fullcalendar/interaction`） |
| 托盘 | `github.com/getlantern/systray` v1.2.2 |
| 数据库 | `modernc.org/sqlite`（纯 Go，无 CGO） |
| 循环展开 | `github.com/teambition/rrule-go` |
| 凭据 | Windows Credential Manager（`wincred`）或 DPAPI；**不落明文 SQLite/日志** |
| 构建 | `wails build -platform windows/amd64 -ldflags "-H windowsgui"` |
| 产物 | `build/bin/OneLook.exe` |

### 目录

```
W:\WorkSpace\OneLook\
  main.go                  Wails + systray
  app.go                   暴露给前端的 bindings
  internal/
    caldav/                CalDAV client（PROPFIND/REPORT/GET/PUT/DELETE）
    ics/                   ICS 解析/生成（TZ08、VTIMEZONE、all-day、RRULE 解析）
    recurrence/            循环规则 → occurrence（rrule-go 封装）
    store/                 SQLite schema/queries
    sync/                  读外部日历 + 物化 + 写 Sp Sync
    secret/                Windows 凭据
  frontend/                Vue 3 + Vite
  build/windows/           icon_free.ico / icon_busy.ico / icon_error.ico
  wails.json
  go.mod
  PLAN.md
```

### app.go Wails Bindings（前后端接口约定）

| 方法 | 参数 | 返回 | 说明 |
|---|---|---|---|
| `GetOccurrences(startMs, endMs int64)` | 窗口 epoch ms | `[]OccurrenceView` | 本地 + 外部事件（含 RRULE 展开），供周视图渲染 |
| `CreateSeries(req SeriesRequest)` | 系列定义 | `SeriesView` | 新建系列并立即物化 |
| `UpdateSeries(id string, req SeriesRequest)` | 系列 ID + 新定义 | `SeriesView`，`warnings []string` | 修改系列；warnings 返回受影响的 overridden/skipped 条目数 |
| `DeleteSeries(id string)` | 系列 ID | `error` | 删系列 + 触发 DELETE |
| `OverrideOccurrence(id string, req OverrideRequest)` | occurrence ID + 新时间 | `OccurrenceView` | 单次移动（`overridden`） |
| `SkipOccurrence(id string)` | occurrence ID | — | 跳过本次 |
| `RestoreOccurrence(id string)` | occurrence ID | `OccurrenceView` | 恢复跳过的 occurrence |
| `TriggerSync()` | — | — | 手动触发同步 |
| `GetSyncStatus()` | — | `SyncStatus` | 托盘状态 + 最后同步时间 + 错误信息 |
| `GetCalendars()` | — | `[]CalendarView` | 已登记日历列表 |
| `LoadCalendars(source string)` | `'wecom'`/`'icloud'` | `[]CalendarView` | 发现并枚举日历（见 6.0） |
| `SaveSettings(s Settings)` | 配置对象 | `error` | 写 `settings` 表 + 触发重连 |
| `GetSettings()` | — | `Settings` | 读配置 |
| `TestConnection(source string)` | `'wecom'`/`'icloud'` | `ConnectionResult` | 测试连接 |

前端通过 Wails 事件总线接收 push：`sync:status`（同步完成）、`sync:error`（同步失败）、`occurrence:changed`（物化后 occurrence 列表变化）。

### 托盘行为（照 PyLot）

- `systray` goroutine 必须 `runtime.LockOSThread()`。
- `SingleInstanceLock`：`onelook-single-instance`；二次启动显示已有窗口。
- `OnBeforeClose`：隐藏窗口，不退出。
- 托盘菜单：显示主窗口 / 立即同步 / 设置 / 退出（`runtime.Quit`，走 `OnShutdown` 清理）。
- 托盘图标状态：空闲 / 同步中 / 同步失败。
- 窗口大小持久化；可选开机启动（注册表 Run 或启动目录）。

---

## 3. 数据模型（SQLite）

```sql
-- 非敏感配置
CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value TEXT
);

-- 日历登记
CREATE TABLE calendars (
  id TEXT PRIMARY KEY,              -- source + ':' + url 的稳定 hash
  source TEXT NOT NULL,             -- 'wecom' | 'icloud'
  url TEXT NOT NULL,
  display_name TEXT,
  color TEXT,
  is_read INTEGER NOT NULL DEFAULT 0,
  is_write INTEGER NOT NULL DEFAULT 0,
  last_sync_at INTEGER,
  last_error TEXT
);

-- 外部只读事件缓存（WeCom / iCloud 非写日历）
CREATE TABLE external_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  calendar_id TEXT NOT NULL,
  uid TEXT NOT NULL,
  recurrence_id TEXT,               -- 例外 occurrence（如有）
  summary TEXT,
  description TEXT,
  location TEXT,
  start_ms INTEGER,
  end_ms INTEGER,
  all_day INTEGER,
  rrule TEXT,
  etag TEXT,
  raw_ics TEXT,
  fetched_at INTEGER,
  UNIQUE(calendar_id, uid, recurrence_id)
);

-- 本地循环系列 / 一次性计划
CREATE TABLE series (
  id TEXT PRIMARY KEY,              -- UUID
  title TEXT NOT NULL,
  notes TEXT,
  category TEXT,
  rrule TEXT,                       -- 空字符串 = 一次性
  start_date TEXT NOT NULL,         -- YYYY-MM-DD，第一次 occurrence 的日期
  default_time TEXT,                 -- 定时系列：'HH:MM'（24h，本地时间）；全天为 NULL
  default_duration_minutes INTEGER,  -- 时长（分钟）；全天为 NULL
  all_day INTEGER NOT NULL DEFAULT 0,
  timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
  is_active INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER,
  updated_at INTEGER
);

-- 物化出来的 occurrence（本地是权威）
CREATE TABLE occurrences (
  id TEXT PRIMARY KEY,              -- UUID
  series_id TEXT NOT NULL,
  slot_date TEXT NOT NULL,          -- 循环槽位日期 YYYY-MM-DD；移动后也不变
  start_ms INTEGER,                 -- 当前生效开始
  end_ms INTEGER,
  all_day INTEGER,
  status TEXT NOT NULL,             -- 'active' | 'overridden' | 'skipped' | 'deleted'
  override_start_ms INTEGER,        -- 仅 overridden/skipped 保留
  override_end_ms INTEGER,
  override_all_day INTEGER,
  icloud_uid TEXT NOT NULL,
  icloud_href TEXT,
  etag TEXT,
  sequence INTEGER NOT NULL DEFAULT 0,
  fingerprint TEXT,
  dirty INTEGER NOT NULL DEFAULT 1,
  synced_at INTEGER,
  last_seen_at INTEGER,
  skip_reason TEXT,                 -- Phase 1: 'user'；Phase 2 增加 'phone_deleted'
  UNIQUE(series_id, slot_date)
);

-- 删除失败/系列删除时的待删资源
CREATE TABLE pending_deletes (
  icloud_uid TEXT PRIMARY KEY,
  icloud_href TEXT,
  etag TEXT,
  retry_count INTEGER NOT NULL DEFAULT 0,  -- 超过 5 次写日志后忽略
  created_at INTEGER
);

CREATE TABLE sync_state (
  calendar_id TEXT PRIMARY KEY,
  last_sync_at INTEGER,
  last_error TEXT
);
-- Phase 2 迁移再补：
-- ALTER TABLE occurrences ADD COLUMN phone_deleted_at INTEGER;
-- ALTER TABLE sync_state ADD COLUMN sync_token TEXT;

-- schema 版本号存 settings 表：key='schema_version', value='1'。
-- 启动时按版本号顺序执行迁移 SQL；Phase 2 升到 value='2'。
```

### 关键字段说明

- `slot_date` 是**循环槽位**，不是移动后的日期。
  - 例：`更新净值` 的 12-01 occurrence 被移动到 12-02 10:00，`slot_date` 仍是 `2026-12-01`，UID 仍是 `onelook-<seriesId>-20261201@local`。
  - 这样改系列/重算窗口时不会把它当成新 occurrence，也不会产生第二条。
- `status`：
  - `active`：按系列默认时间。
  - `overridden`：本次被单独移动/改时间；用 `override_*`。
  - `skipped`：本次跳过；iCloud 事件删除；重算不重建。
  - `deleted`：待删除/已删除（用于重试或系列删除）。
- `icloud_uid`：
  - 循环：`onelook-<seriesId>-<slotYYYYMMDD>@local`
  - 一次性：`onelook-<seriesId>-<slotYYYYMMDD>@local`（同样规则即可）
- `sequence`：每次 PUT 递增；`LAST-MODIFIED`/`DTSTAMP` 写当前 UTC。
- `fingerprint`：SHA-256(ICS 正文，剔除 `DTSTAMP`/`LAST-MODIFIED` 行)；不变则跳过 PUT。
- `dirty`：本地编辑/物化后置 1；PUT/DELETE 成功后清 0。

---

## 4. 循环与 occurrence 语义

### 4.1 循环规则

- 存标准 RRULE 字符串 + `start_date` + 默认时间。
- UI 预设映射：
  - 每天：`FREQ=DAILY;INTERVAL=n`
  - 每周：`FREQ=WEEKLY;INTERVAL=n;BYDAY=MO,TU,...`
  - 每月某日：`FREQ=MONTHLY;INTERVAL=n;BYMONTHDAY=d`
  - 每月第几个周几：`FREQ=MONTHLY;INTERVAL=n;BYDAY=1WE`（第一个周三）
  - 每年：`FREQ=YEARLY;INTERVAL=n`
  - 工作日：`FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR`
- 可选 `UNTIL` / `COUNT`；即使有，也只物化窗口内的。
- 一遍性计划：`rrule=''`，只有 `start_date` 一个槽位。

### 4.2 物化窗口

- `WINDOW_DAYS = 14`（可配置）。
- `windowStart = 本地今天 00:00`；`windowEndExclusive = windowStart + 15 天`（即包含今天和之后 14 天）。
- 用 `rrule-go` 在 `[windowStart, windowEndExclusive)` 内生成槽位。
- 每个槽位：
  - 有 occurrence 行 → 保留 `status`/`override_*`，按需 PUT。
  - 没有 → 新建 `active`，PUT。
- 窗口内但规则不再生成的槽位：
  - `active`/`overridden` → 删除 iCloud 事件 + 行（系列规则改了）。
  - `skipped` → 删行（本来无事件）。
- 窗口外的行：保留为历史，不动。
- 窗口随日期滚动；新槽位进入窗口时自动补写。
- 应用离线一段时间后重新启动：只补当前窗口，不追补错过的过去槽位。

### 4.3 单独移动一次

- 用户在周视图把某 occurrence 拖到另一个时间/日期。
- 设置：
  - `status='overridden'`
  - `override_start_ms/end_ms/override_all_day` = 新值
  - `start_ms/end_ms/all_day` = 新值（生效值）
  - `dirty=1`
- 同步：用**同一个 UID** PUT（DTSTART/DTEND 改成新值），不新建。
- 拖回系列默认时间/日期：清 `override_*`，`status='active'`，PUT。
- 单次改标题/备注暂不做（标题/备注属于系列）；如果以后要做，加 `override_title` 等字段。

### 4.4 跳过某一次

- `status='skipped'`；保留 `override_*`（如果之前移动过）。
- `skip_reason='user'`（用户主动跳过）；Phase 2 再增加 `'phone_deleted'`。
- 同步：DELETE 该 UID 的 iCloud 事件；`dirty` 清 0；行保留。
- 重算窗口：看到 `skipped` 行 → 不重建。
- Phase 2：手机端删除检测见 5.4；Phase 1 不做。
- 用户点“恢复本次”：
  - 有 `override_*` → `status='overridden'`，恢复 override 时间；
  - 无 → `status='active'`，用系列默认时间；
  - PUT。
- 跳过的 occurrence 在周视图默认隐藏；系列详情里可看到“已跳过”，可恢复。

### 4.5 编辑整个系列

保存系列时：

1. 重新计算窗口内槽位。
2. 对已有 occurrence：
   - `skipped`：保持跳过；不创建事件；如果以后恢复，用新的系列默认/override。
   - `overridden`：保留移动后的时间；标题/备注用新系列值；PUT（如果内容变了）。如果新规则不再包含该槽位 → 删除事件 + 行（保存前警告）。
   - `active`：用新的系列默认时间/全天设置；PUT。
3. 新槽位：创建 `active`，PUT。
4. 窗口内不再生成的槽位：按 4.2 删除。
5. 窗口外的历史行：不动。

**保存规则变更时必须警告**：如果窗口内有 `overridden`/`skipped` 行，提示“修改循环规则会删除这些日期的单独调整/跳过记录”。

### 4.6 删除系列

- 删除该系列所有 occurrence 的 iCloud 事件（窗口内 + 窗口外有记录的历史行）。
- 行删除；失败的进 `pending_deletes` 重试。
- 如果以后要“结束系列但保留历史”，另做；MVP 直接删干净。

### 4.7 一次性计划

- 用同一套 `series`/`occurrences`：`rrule=''`，一个槽位。
- 编辑 = 改 occurrence；删除 = 删事件/行。
- 不参与“未来两周”循环重算（窗口外也不生成）。

---

## 5. iCloud 写入（Sp Sync）

### 5.1 目标

- 只写配置里选定的 iCloud 写日历（`Sp Sync`）。
- 一个 occurrence = 一个 `.ics` 资源；不写 RRULE。
- UID 稳定；重复 sync 幂等；不产生副本。

### 5.2 ICS 生成

- `VCALENDAR` + 单个 `VEVENT`。
- 必填：`UID`、`DTSTAMP`、`LAST-MODIFIED`、`SEQUENCE`、`DTSTART`、`DTEND`、`SUMMARY`。
- 全天：`DTSTART;VALUE=DATE:YYYYMMDD` / `DTEND;VALUE=DATE:次日`。
- 定时：`DTSTART:...Z` / `DTEND:...Z`（UTC；中国无夏令时）。
- `DESCRIPTION`/`LOCATION` 可选。
- `SEQUENCE` 每次更新 +1；`LAST-MODIFIED`/`DTSTAMP` = 当前 UTC。
- 文件名：`encodeURIComponent(uid).ics`。
- 不写 `RRULE`、`EXDATE`、`RECURRENCE-ID`（occurrence 已经是展开后的独立事件）。

### 5.3 PUT / DELETE

- `PUT` 到 `<writeCalendarUrl>/<encodedUid>.ics`，`Content-Type: text/calendar; charset=utf-8`。
- 有 etag 时带 `If-Match`；412 时 GET 新 etag 重试，仍失败则强制 PUT（单写者，LWW）。
- 成功后保存 `href`、`etag`、`sequence`。
- `DELETE`；404 视为成功。
- 删除失败/系列删除 → `pending_deletes`，每轮重试。
- 内容指纹（`fingerprint`）= SHA-256(ICS 正文)，计算前剔除 `DTSTAMP` 和 `LAST-MODIFIED` 行；上次 PUT 的值存 `occurrences.fingerprint`，不变则跳过 PUT。

### 5.4 Phase 2：回读 Sp Sync（删除/修改回传）

> Phase 1 不实现本节；Phase 1 不读 `Sp Sync`。本节留给第二期。

OneLook 不把 `Sp Sync` 当展示源，但 Phase 2 要回读自己写的 `onelook-*` 事件，否则手机端删除会被忽略，甚至下次系列变更时又被写回来。

- 用 iCloud CalDAV `sync-collection`（带 `sync_state.sync_token`）或全量 `calendar-query` 只取 `getetag`（不需要 `calendar-data`）。
- 只处理 UID 前缀 `onelook-`；忽略旧的 `sp-*` 和外部事件。
- 对本地 `status in ('active','overridden')` 且 `synced_at != null`、`dirty=0` 的 occurrence：
  - 回读存在 → 更新 `etag` / `last_seen_at`，不动。
  - 回读缺失（404 / 全量查询没有） → `status='skipped'`、`skip_reason='phone_deleted'`、`phone_deleted_at=now`、`dirty=0`。**不重建。**
- 以下情况不能当成“手机删除”：
  - `synced_at=null`（还没写成功）
  - `dirty=1`（本地有改动，正准备写）
  - `status in ('skipped','deleted')`（本来就不该有事件）
  - `pending_deletes` 里有这条
- 如果事件存在但 ETag 变了：说明手机端改过。Phase 1 不回传；Phase 2 可以扩展为“回传时间/标题”，否则本地内容变化时按本地覆盖（LWW）。
- 全量查询用于第一次运行、sync-token 失效或 `sync-collection` 不可用；建议每天首次同步做一次全量 etag 查询兜底，避免 token 漏事件。全量查询也只处理 `onelook-*`。
- 本地 DB 仍是权威；需要备份/导出（SQLite 文件 + JSON 导出）。

Phase 2 需要的 schema 迁移：

```sql
ALTER TABLE occurrences ADD COLUMN phone_deleted_at INTEGER;
ALTER TABLE sync_state ADD COLUMN sync_token TEXT;
```

---

## 6. 外部日历读取（只读）

### 6.0 CalDAV 日历发现流程

设置页「加载日历」背后的标准发现流程，由 `LoadCalendars` binding 实现：

**iCloud：**
1. `PROPFIND /.well-known/caldav`（Depth:0）→ 跟随重定向，取 `current-user-principal`。
2. `PROPFIND <principal>`（Depth:0）→ 取 `calendar-home-set`。
3. `PROPFIND <calendar-home>`（Depth:1）→ 枚举各日历集合，取 `displayname`、`calendar-color`。
4. 自动识别 `Sp Sync`（写日历候选），其余作只读候选。

**企业微信：**
1. 入口固定 `https://caldav.wecom.work/calendar/`，直接 `PROPFIND`（Depth:1）枚举日历。
2. 其余同上；`calendar-multiget` 403，读事件要逐条 GET（见 6.1）。

发现结果写入 `calendars` 表；用户勾选后标记 `is_read=1` 或 `is_write=1`。**写日历只允许选一个 iCloud 日历**（`is_write` 最多一行为 1）。

### 6.1 企业微信 CalDAV

复用 `W:\WorkSpace\wecom-icloud-bridge` 的实测结论：

- 入口必须是 `https://caldav.wecom.work/calendar/`。
- 无 `LAST-MODIFIED`；`ETag = unix(DTSTAMP 按 UTC+8)`，可当版本号。
- `calendar-query` 只回 href，不回正文；`calendar-multiget` 403 → **逐条 GET**。
- 时区是非标准 `TZID=TZ08` + 内嵌 `VTIMEZONE`；解析要按内嵌 VTIMEZONE 的偏移，不能交给 `Intl`/时区库直接猜。
- 只读；不做任何 PUT/DELETE。
- 读取窗口：`±4 周`（可配置），只缓存窗口内事件。
- 选中日历由设置页决定。

### 6.2 iCloud 读取

- 只读选中日历（如 `work`）；`calendar-query` 直接返回 `calendar-data`，解析。
- 支持 RRULE 主事件；在**内存中**按读取窗口展开，不写入 `external_events` 表（表里只存主事件行）；`GetOccurrences` binding 返回时合并展开结果。
- 不读写日历 `Sp Sync`。
- 读取窗口同样 `±4 周`。

### 6.3 外部事件缓存

- `external_events` 按 `calendar_id + uid + recurrence_id` upsert。
- 每轮刷新窗口；窗口内不再出现的删除。
- 外部事件只读展示；点击只显示详情，不可编辑。
- 外部事件不参与本地 occurrence 的生成/写入。

---

## 7. 同步流程

每次同步（手动 / 托盘 / 每 5 分钟）：

1. 读外部日历（WeCom + iCloud 选中项）→ upsert `external_events`。
2. 物化本地系列：对每个 active series，计算窗口槽位，创建/更新 occurrence；`skipped` 槽位不重建。
3. 推送 dirty occurrences：
   - `status=active/overridden` → PUT。
   - `status=skipped/deleted` → DELETE（或进 pending_deletes）。
4. 处理 `pending_deletes`。
5. 更新 `sync_state` / 托盘图标 / 前端事件 `sync:status`。
6. 任何一步失败：记录 `last_error`，不阻塞本地编辑；下一轮重试。

> Phase 2 在步骤 1 和 2 之间插入“回读 Sp Sync 的 `onelook-*`”，用于手机删除/修改回传；Phase 1 没有这一步。

同步必须幂等：同一状态连续跑 3 轮，iCloud 上不应出现重复资源，内容不变时不应重复 PUT。

**并发安全**：同步 goroutine 和 UI 编辑共用同一个 SQLite 连接池；使用全局互斥锁（或串行 work channel）保证每次只有一个 goroutine 写 `series`/`occurrences`。只读查询（`GetOccurrences`）可并发进行；写操作排队等锁。

---

## 8. UI（Wails 窗口）

### 8.1 主窗口

- 顶部：`OneLook`、日期范围、上一周/今天/下一周、同步状态、`立即同步`、设置。
- 左侧：日历列表（企业微信 / iCloud / 本地计划），带颜色和只读标记。
- 主区：周视图（7 列），全天行 + 时间网格。
  - 本地计划 occurrence：可拖拽、可点击。
  - 外部事件：浅色/只读样式，不可拖拽。
- 点击空白：新建计划（预填日期/时间）。
- 点击本地 occurrence：
  - 编辑本次
  - 编辑整个系列
  - 跳过本次 / 恢复本次
  - 删除整个系列
- 拖拽本地 occurrence：移动本次（`overridden`）；拖回默认位置恢复 `active`。
- 外部事件点击：只读详情。

### 8.2 系列编辑弹窗

- 标题、备注、分类（可选）、全天开关、开始日期、时间、时长。
- 循环预设：每天 / 每周（周几、每 N 周）/ 每月某日 / 每月第几个周几 / 每年 / 工作日。
- 结束条件：永不 / 到某天 / 次数（可选）。
- 预览：接下来 3 次 occurrence。
- 保存时如果规则变化影响窗口内的 overridden/skipped 行，弹确认。

### 8.3 设置

- 企业微信：URL、用户名、密码（获取密码后可能失效，需更新）。
- iCloud：URL、用户名、App 专用密码。
- `加载日历` → 勾选只读日历；单独选择 iCloud 写日历（`Sp Sync`）。
- 同步间隔、读取窗口周数、物化窗口天数（默认 14）。
- 开机启动、主题、窗口大小。
- `测试连接` 按钮。
- 密码存 Windows Credential Manager / DPAPI，不写日志。

### 8.4 托盘

- 显示主窗口 / 立即同步 / 设置 / 退出。
- 图标：空闲 / 同步中 / 失败。
- 关闭窗口隐藏；单实例。

---

## 9. 验收用例（以「更新净值」为例）

### 9.1 初始数据

- 系列：`更新净值`
- 规则：`FREQ=WEEKLY;INTERVAL=1;BYDAY=TU`
- 开始：`2026-11-17`（周二）
- 默认：全天
- 当前日期：2026-11-28（周六）
- 物化窗口：`2026-11-28` ~ `2026-12-12`（不含 12-12 之后的 12-15）

### 9.2 步骤与期望

| # | 操作 | 期望 |
|---|---|---|
| 1 | 创建系列并同步 | `Sp Sync` 出现 12-01、12-08 两条全天事件；UID `onelook-<seriesId>-20261201@local`、`...-20261208@local`；iPhone 可见 |
| 2 | 再同步 2 次 | 无重复；内容不变不重复 PUT |
| 3 | 把 12-01 拖到 12-01 10:00–10:30 | 同一个 UID 变成定时事件；12-08 仍全天；无第二条 |
| 4 | 跳过 12-08 | 12-08 事件被删除；再同步不重建；行 `status=skipped` |
| 5 | 恢复 12-08 | 事件重新出现（全天）；UID 不变 |
| 6 | 把模拟日期推到 12-01 再同步 | 窗口包含 12-15；自动创建 12-15 事件；12-08 若仍跳过则不重建 |
| 7 | 改系列标题为「更新净值（新）」 | 12-01（已移动）和 12-15 标题更新；12-01 保持 10:00；跳过的不产生事件 |
| 8 | 改规则为每周三 | 12-01/12-08/12-15 的旧槽位删除（含已移动/跳过的，保存前有警告）；新建 12-02/12-09 等周三槽位 |
| 9 | 删除系列 | 该系列所有 occurrence 事件删除；行删除；无残留 |
| 10 | 连续同步 3 轮 | 无重复、无多余事件、无 WeCom 写入 |

### 9.3 回归检查

- 企业微信：只做 PROPFIND/REPORT/GET，不出现 PUT/DELETE。
- iCloud 只读日历：不出现 PUT/DELETE。
- `Sp Sync`：只出现 `onelook-*` UID；不写 `sp-*`。
- 全天事件：`DTSTART;VALUE=DATE`，`DTEND` 次日。
- 定时事件：UTC `...Z`。
- 跳过/移动后 UID 不变。
- 同一 occurrence 多轮同步不产生第二条。

---

### 9.4 Phase 2 验收（不在 MVP）

| # | 操作 | 期望 |
|---|---|---|
| P2-1 | 在 iPhone 上删除 12-08 | 下一轮同步标记 `skipped/phone_deleted`；不会重建；OneLook 显示“已跳过（手机删除）” |
| P2-2 | 在 OneLook 恢复 12-08 | 重新写回同 UID 的全天事件 |
| P2-3 | 在 iPhone 上把 12-01 改到 11:00 | Phase 2 可选：OneLook 把该 occurrence 标记 `overridden`，时间变为 11:00；不产生第二条 |
| P2-4 | 删除整个系列的所有未来事件 | 每条标记 `phone_deleted`；系列保留；不自动停系列 |

---

## 10. 从 SP 迁移（可选，不阻塞 MVP）

- 读取最新 SP 备份 `backups/*.json` 的 `taskRepeatCfg`：
  - `更新净值`：`WEEKLY`，周二，startDate 2026-11-17 → `FREQ=WEEKLY;BYDAY=TU`
  - `更新代销材料`：`WEEKLY`，周二，startDate 2026-11-17
  - `后维月报 图片`：`MONTHLY`，第一个周三 → `FREQ=MONTHLY;BYDAY=1WE`，首个 occurrence 2026-12-02
- 只导入这三条循环规则，不导入历史已完成任务。
- 旧 `sp-*` 事件处理：
  1. 先禁用 SP 插件 provider（停止 R3 写入）。
  2. 确认一轮同步没有新 `sp-*`。
  3. 再删除 `Sp Sync` 里旧的 `sp-*` 事件（手机或一次性脚本）。**顺序不能反**，否则插件会重建。
  4. OneLook 稳定一周后再卸载 SP/插件；卸载会清插件 link table，但 OneLook 不需要。

---

## 11. 实施顺序（给 ship）

1. **脚手架**：Wails `vue` 模板 + systray + 单实例 + 关闭隐藏 + SQLite + 设置表。
2. **CalDAV/ICS 核心**：PROPFIND/REPORT/GET、日历发现（6.0）、ICS 解析、TZ08/VTIMEZONE、all-day、RRULE 展开；用 `httptest` mock CalDAV server 跑单元测试，不依赖真实凭据。
3. **iCloud 写探针**：往 `Sp Sync` 写 2 周测试系列（`onelook-test-*` UID），GET 读回；**此步用真实企业微信/iCloud 凭据验证**，包括日历发现流程和逐条 GET；iPhone 确认；DELETE 清理。
4. **数据层/循环引擎**：series/occurrences、窗口物化、skip/override、系列编辑/删除。
5. **同步循环**：外部读、物化、PUT/DELETE、pending_deletes、指纹/幂等、托盘状态。
6. **UI**：周视图、拖拽、occurrence 菜单、系列编辑、设置。
7. **导入 SP 三条循环规则**（可选）。
8. **验收**：跑第 9 节用例；做真实 iPhone 检查；再接 SP 退役流程。

---

## 12. 风险与注意

- 企业微信 CalDAV 只读结论来自现有仓库实测；新代码要复用，不要重新猜。
- iCloud 写 VEVENT/全天/定时已验证；`onelook-*` UID 是新的，仍需真机验证。
- 物化窗口只有 14 天：手机只看到未来两周；这是明确需求，不是 bug。
- 系列规则变更会删除窗口内的 overridden/skipped 槽位；UI 必须警告。
- OneLook Phase 1 不读 `Sp Sync`：手机端删除/改时间不回传；手机是只读展示端。Phase 2 再补。
- Phase 2 的删除检测只对 `synced_at != null && dirty=0` 的 active/overridden 行生效，避免把“尚未写入/本地待写”误判成删除。
- 本地 DB 是唯一编辑源；必须提供 SQLite 备份/导出。
- **退出时脏数据**：`OnShutdown` 检查 `dirty=1` 的 occurrence 数；若 > 0 且网络不通，写日志记录；下次启动时优先跑一次同步再刷 UI。
- 不要动 PyLot 的 `build/bin/script-manager.db` 或进程；OneLook 是独立项目。
- 不要在仓库/日志/PLAN 里写密码；测试凭据从本机已有配置读取，正式版存 Windows 凭据。

---

## 13. 开放问题（实现前确认）

1. 过去的 occurrence 事件：保留作为历史（默认），还是超过 N 天自动清理？（MVP 先保留。）
2. 删除系列时是否删除历史事件？（MVP 先全删；如果要保留历史，加“结束系列”。）
3. 单次 occurrence 是否允许改标题/备注？（MVP 只允许改时间/全天/跳过；标题属于系列。）
4. 分类/颜色：MVP 只用一个本地计划颜色，还是现在就做分类？（建议先不做。）
5. 开机启动：默认关，设置里开。
6. （Phase 2）手机上把某个系列的所有未来 occurrence 都删了：只逐条标记 `phone_deleted`，系列继续；要不要提示“是否暂停/删除整个系列”？（建议后续加提示，不自动删系列。）
7. （Phase 2）手机端改时间/标题：是否回传为 `overridden`？Phase 1 不做。
