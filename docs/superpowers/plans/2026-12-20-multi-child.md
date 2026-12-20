# 多儿童与跨账号儿童导入 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 为每个账号增加多儿童的数据边界、儿童管理/切换/登录后选择页，以及方案 A（来源账号用户名密码）的跨账号儿童导入，并把现有数据无损迁移到「默认儿童」。

**Architecture:** 新增 `children` 表，账号级 `children` 之下挂 `notebooks`、`recall_logs`、`reports`、`report_agent_runs`、`chat_sessions`（其余通过外键继承）。请求上下文用 `store.WithChild(ctx, userID, childID)` 携带经校验的当前儿童；`Store` 的儿童范围方法从上下文取儿童（缺省回退到该账号最早的「默认儿童」，兼容既有直接调用测试；MCP 多儿童选择见 Task 8），跨儿童读写返回 `ErrNotFound`。会话在 `sessions.active_child_id` 保存当前儿童；浏览器在 `localStorage` 的 `study-words.active-child.<user-id>` 保存偏好。跨账号导入在单个事务内完成。

**Tech Stack:** Go 1.24 / net/http / html/template / htmx / modernc.org/sqlite / vanilla JS / Tailwind CSS 3.4.

**Spec:** `docs/superpowers/specs/2026-12-20-multi-child-design.md`

## Global Constraints

- 儿童名称去除首尾空格，长度 1–40 个字符，同一账号内不区分大小写唯一。
- 不能删除最后一个儿童；删除儿童需要当前账号密码并二次确认，删除当前儿童必须同步指定保留儿童。
- 来源账号凭据只存在于当前请求内，不写数据库、日志、错误页面回显或导出文件。
- 旧导出文件版本 1/2 继续可导入当前儿童；覆盖导入只删除当前儿童的数据。
- 合并规则：同名生词本按名称不区分大小写；同名单词熟练度取高、回忆次数取大、最近回忆时间取新，目标非空释义/音标/例句优先；分组成员并集；回忆记录按「单词+回忆时间+认识与否」去重，冲突保留目标；目标已有同日期报告则跳过来源同日期报告。
- AI 对话历史、MCP 配置/令牌不跨账号导入。
- 儿童切换、删除、导入写请求都需要 CSRF；所有儿童/生词本/报告/聊天/工具 ID 必须校验账号与儿童归属。
- 页面文案使用简体中文；模板不新增 emoji 图标；保留现有 `web/styles_test.go`、`web/palette_test.go` 约束。

## Review Focus

- 旧库迁移后数据完整性：账号有多个生词本/回忆/报告/聊天时全部归属唯一「默认儿童」，且有儿童但无生词本时补一个默认生词本；重复 `Open` 不重复创建。
- 切换儿童后旧页面/API 访问另一儿童资源：`/notebooks/{child1-nb}`, `/reports/{date}`, `/api/chat/...`, 报告 run 流、MCP 工具参数都只返回 404/空。
- 未选择儿童时：GET 跳选择页、htmx 收到 `HX-Redirect`、API 返回 409 `child_required`；选择页只有一个儿童仍显示并预选。
- 导入事务回滚：任一儿童同名未选择、改名非法、改名冲突或目标校验失败时，不留下任何新建儿童/生词本/单词/记录/报告。
- 凭据泄露面：导入失败日志、错误提示、页面 HTML、数据库行都不包含来源密码；预览 token 一次性、绑定目标账号、有过期时间。

---

### Task 1: 文档落地与版本号

**Files:**
- Modify: `.version` (1.9.6 → 1.10.0)
- Test: `version_test.go`, `cmd/server/version_test.go`

- [x] 提交 `README.md` 与 `docs/superpowers/specs/2026-12-20-multi-child-design.md`
- [x] 将 `.version` 更新为 `1.10.0`
- [x] 运行 `go test . ./cmd/server -run Version`

### Task 2: 儿童数据模型、迁移与上下文范围

**Files:**
- Modify: `internal/store/schema.sql`, `internal/store/store.go`, `internal/store/errors.go`
- Create: `internal/store/children.go`
- Modify: `internal/store/users.go`, `internal/store/sessions.go`

**Interfaces:**
- `type Child struct { ID, UserID int64; Name string; CreatedAt, UpdatedAt time.Time }`
- `const DefaultChildName = "默认儿童"`, `ValidateChildName(raw string) (string, error)`
- `WithChild(ctx context.Context, userID, childID int64) context.Context`
- `ChildFromContext(ctx) (ChildScope, bool)`
- `(*Store).childFor(ctx, userID) (int64, error)`（校验上下文儿童归属；无上下文儿童回退最早儿童）
- `ListChildren(ctx, userID) ([]Child, error)`, `ChildByID(ctx, userID, childID) (Child, error)`, `DefaultChild(ctx, userID) (Child, error)`
- `CreateChild(ctx, userID, name) (Child, Notebook, error)`, `RenameChild(ctx, userID, childID, name) (Child, error)`, `DeleteChild(ctx, userID, childID) error`
- `SetSessionActiveChild(ctx, tokenHash string, userID, childID int64) error`（childID=0 清空）
- `Session.ActiveChildID int64`, `Notebook.ChildID int64`
- Errors: `ErrInvalidChildName`, `ErrLastChild`

**Migration:**
- 旧库：`PRAGMA foreign_keys=OFF` 后单事务重建 `notebooks`/`reports`/`report_agent_runs`；为 `recall_logs`、`chat_sessions`、`sessions` 加列并回填；为每个用户创建「默认儿童」，无生词本的儿童补「默认生词本」；索引名保持 `notebooks_one_default`、`report_agent_runs_active`、`report_agent_runs_user_date` 等；结束时 `PRAGMA foreign_key_check` 并恢复 `foreign_keys=ON`。
- 新账号 `insertUser` 同事务创建「默认儿童」与带 `child_id` 的「默认生词本」。
- 测试：`internal/store/children_test.go` 覆盖旧库迁移、可重复打开、隔离、重命名唯一性/长度、删除最后一个与级联、会话当前儿童。

### Task 3: 现有 Store 查询按儿童隔离

**Files:**
- Modify: `internal/store/notebooks.go`, `words.go`, `groups.go`, `recall.go`, `recall_logs.go`, `recall_query.go`, `recall_rounds.go`, `recall_summaries.go`, `reports.go`, `report_data.go`, `report_save.go`, `report_run_write.go`, `report_runs.go`, `export.go`, `import.go`, `chat.go`, `store.go` types

**Interfaces:**
- `SaveReportParams`/`ClaimParams`/`FailureParams` 增加 `ChildID int64`（0 时使用上下文/回退）
- `RecallLogFilter` 不加字段，`QueryRecallLogs` 用 `childFor(ctx,userID)` 过滤
- `Import` 新写生词本与回忆记录带当前儿童 `child_id`，覆盖模式仅删除当前儿童；`Export` 仅导出当前儿童
- 全部 `chat_sessions`/`chat_runs`/`chat_messages`/`chat_proposals` 查询按当前儿童范围校验

**Tests:** 扩展现有 store 测试；新增多儿童隔离测试（列表、ID 访问、回忆日志、报告、聊天、导入覆盖不影响另一儿童）。

### Task 4: 报告、聊天、工具与 MCP 绑定儿童

**Files:**
- Modify: `internal/report/runcontext.go`, `coordinator.go`, `scheduler.go`, `toolbox.go`, `toolbox_read.go`, `toolbox_overview.go`, `toolbox_recall.go`, `writereport.go`
- Modify: `internal/toolregistry/*.go`, `internal/mcpserver/server.go`, `internal/chat/service.go`
- Modify: `internal/store/chat.go` (if helper needed)

**Interfaces:**
- `report.Scope.ChildID int64`; `report.StartParams.ChildID int64`; `report.RunContext.ChildID int64`
- `Coordinator` 用 `store.WithChild` 派生所有运行/收尾上下文；`Scheduler.RunOnce` 遍历所有 `(user, child)`（`store.ListAllChildren`）
- `Toolbox.scopedCtx(ctx)` 注入 `Scope.ChildID`
- MCP 工具的儿童选择按 Task 8 处理（单儿童可省略，多儿童必须显式指定，不再假设默认儿童）；聊天运行上下文沿用请求当前儿童

**Tests:** 多儿童报告数据隔离、调度按儿童执行、report run 订阅跨儿童不可见、工具归属校验（MCP 多儿童选择见 Task 8）。

### Task 5: Web 儿童门禁、选择页与设置页管理

**Files:**
- Modify: `internal/web/middleware.go`, `server.go`, `auth_handlers.go`, `render.go`, `settings_account.go`, `settings_handlers.go`
- Create: `internal/web/child_handlers.go`
- Modify templates: `web/templates/layout.html`, `partials.html`, `settings.html`
- Create: `web/templates/select_child.html`
- Modify: `web/static/input.css`, `web/static/app.css`, `web/static/app.js`

**Interfaces:**
- Routes: `GET/POST /children/select`, `POST /children/switch`, `POST /settings/children`, `POST /settings/children/{id}/rename`, `POST /settings/children/{id}/delete`
- `Base.Children []store.Child`, `Base.ActiveChild *store.Child`, `Base.HideNav bool`
- 中间件：校验会话 `active_child_id` 属于当前账号并注入 `store.WithChild`；缺失时 GET 303 → `/children/select?next=...`，htmx → `HX-Redirect`，`/api/` → 409 JSON `{"status":"child_required"}`；放行 `/children/select`、`/logout`、`/mcp`、公开路径。
- 浏览器：`localStorage["study-words.active-child."+userId]`；选择页脚本发现有效已存儿童自动提交，否则展示卡片；`app.js` 在 `body[data-user-id][data-active-child]` 上同步记录。
- 设置页：当前儿童卡片列表（点击切换并刷新）、新增、重命名、删除（密码+确认，删当前儿童选择保留儿童）、跨账号导入入口；设置页是唯一的日常儿童切换入口。
- 全局导航、业务页面与错误页不显示儿童名称或切换入口；登录后的儿童选择页为强制初始化流程，保持不变。

**Tests:** 新 `internal/web/child_handlers_test.go` 覆盖选择页（单儿童仍显示/预选）、门禁重定向/htmx/API、设置页切换、创建/重命名/删除校验、跨儿童页面 404、业务页面与错误页不出现切换入口；更新 `helpers_test.go` 在 setup 后为测试会话选中默认儿童。

### Task 6: 方案 A 跨账号儿童导入

**Files:**
- Create: `internal/store/child_import.go`
- Create: `internal/web/child_import_handlers.go`
- Create: `web/templates/import_children.html`
- Modify: `internal/web/server.go`, `settings_account.go`, `web/templates/settings.html`

**Interfaces:**
- `ChildImportSelection { SourceChildID int64; Mode string; NewName string }`（Mode: `"merge"`/`"create"`/`""`）
- `ChildImportStats { ChildrenCreated, ChildrenMerged, Notebooks, Words, Groups, Logs, Reports int }`
- `ChildImportPreviewChild { Child; Notebooks, Words, Groups, Logs, Reports int; Conflict bool; TargetChildID int64 }`
- `PreviewChildImport(ctx, targetUserID, sourceUserID) ([]ChildImportPreviewChild, error)`
- `ImportChildren(ctx, targetUserID, sourceUserID int64, selections []ChildImportSelection) (ChildImportStats, error)`
- 路由：`POST /settings/children/import`（校验来源凭据，创建 10 分钟一次性内存 token 并渲染来源儿童列表/冲突/统计），`POST /settings/children/import/confirm`（token + 勾选与冲突选择，事务导入）。
- 内存预览会话 `childImportSessions`（互斥锁，仅存目标用户、来源用户、过期时间，不存密码），confirm 成功后删除；失败保留供修正。
- 来源凭据验证复用登录限流器键 `"child-import:"+ip`；错误文案统一「用户名或密码不对」，不写日志。

**Tests:** store 导入单测（合并/新建改名/同名冲突必选/事务回滚/报告同日期跳过/不导入聊天与 MCP/来源不变/凭据不入库）与 web 集成测试（错误密码限流、页面无密码回显、导入成功统计、跨账号隔离）。

### Task 7: 版本与全量验证

- [x] `.version` 改为 `1.10.0`
- [x] `go test ./...` 全绿；`git diff --check`
- [x] 检查无硬编码版本号、无来源凭据日志

### Task 8: MCP 多儿童接口（方案 A）

**Files:**
- Modify: `internal/toolregistry/registry.go`, `notebooks.go`, `words.go`, `groups.go`, `recall.go`, `internal/mcpserver/server.go`, `types.go`, `README.md`
- Create: `internal/toolregistry/children.go`, `internal/toolregistry/children_test.go`, `internal/mcpserver/children_test.go`

**Interfaces:**
- `ChildSelector { ChildID int64; ChildName string }` 嵌入全部 14 个儿童范围工具输入；`list_children` 返回 `{children:[{id,name}]}`。
- 解析规则：`child_id` 与 `child_name`（去空格、不区分大小写）同时传入须指向同一儿童；显式参数覆盖上下文。未传时若上下文已有当前儿童（聊天/网页）则沿用；否则按账号儿童数处理：唯一儿童自动使用，多儿童返回「需要指定儿童，请传入 child_id 或 child_name」。服务端始终按令牌账号 + 儿童 ID 校验，非法/已删除/跨账号统一返回「儿童不存在或不可用」。
- `list_children` 仅返回令牌所属账号儿童的 `id` 与 `name`；现有工具响应结构保持不变，MCP 令牌仍为账号级；工具描述与 MCP Instructions 注明可选参数与单/多儿童规则。

**Tests:** 单儿童省略儿童参数、多儿童省略报错、显式 `child_id`/`child_name` 及组合校验、儿童重命名后按 ID 仍可用、非法/已删除/跨账号儿童拒绝、`list_children` 账号边界、网页/聊天当前儿童上下文一致性与 Preview 儿童解析。
