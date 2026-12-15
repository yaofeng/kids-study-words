# 菜单与页面整合及全局 AI 英语学习助理 实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 把主导航收敛为「查词、生词本、记录、设置」，让生词本卡片和学习记录卡片整卡可点击，把原始回忆记录变成某日学习记录的下级页面；并在所有登录后的业务页面挂载一个全局卡通机器人，基于现有 Google ADK 与全部 14 个 MCP 工具提供带持久化多会话、写操作确认、服务端话题检查与回忆防泄题的英语学习助理。

**Architecture:** 页面整合直接改现有 `internal/web` handler、`web/templates` 与 `web/static/input.css`。AI 助理分四层：`internal/agentruntime` 抽取现有 ADK 模型构建/工具适配/运行循环/事件映射；`internal/toolregistry` 把 MCP 的 14 个工具定义与处理逻辑收拢成唯一注册表，MCP 与聊天各自适配；`internal/store` 新增聊天会话、消息、运行、运行事件、工具提案五张表，SQLite 为唯一事实来源；`internal/chat` 负责运行编排、SSE 补发、话题检查、回忆阶段判断与确认流程；`internal/web` 只做 Cookie 登录 + CSRF 保护的 JSON/SSE 接口与全局浮窗挂载，`web/static/chat.js` 负责交互与本地会话/草稿记忆。报告 Agent 继续走原有九工具、固定提示词和一次性 ADK 会话。

**Tech Stack:** Go 1.26、net/http、html/template、htmx、原生 JS + EventSource、Tailwind CSS（`make css`）、modernc.org/sqlite（单连接池 `SetMaxOpenConns(1)`）、既有 `google.golang.org/adk/v2`、`github.com/modelcontextprotocol/go-sdk/mcp`。不新增第三方依赖。

**Spec:** `docs/superpowers/specs/2026-12-15-menu-consolidation-and-ai-assistant-design.md`（已确认，commit `01a346a`）。实现时以该设计文档为准；本计划在若干“留给实现者的空间”上做了具体决定，见各任务接口块。

## Global Constraints

- 一人一账号：不增加同账号内的学习者身份切换；聊天历史、工具权限、提案均按账号隔离。
- 聊天历史保存在自托管 SQLite 服务端，同账号换设备可查看并续聊；草稿只存当前浏览器并按键隔离。
- 主导航固定四项、顺序为「查词、生词本、记录、设置」；`/reports` 对应「记录」。
- `GET /recall` 重定向到 `/notebooks`；无日期、日期非法或旧完整列表 `/records...` 重定向到 `/reports`。具体生词本的 `/recall/{id}/...` 流程全部保留。
- 回忆流程页面不高亮已移除的导航项（统一使用 `Active="notebooks"`）。
- 生词本卡片和学习记录卡片整卡可点击，但内部设置、改名、设为默认、删除等控件独立响应且键盘可访问；链接不得包裹按钮或表单。
- AI 助理覆盖所有登录后的业务页面；登录、注册、首次设置页不挂载。无 JS 时原有页面与表单正常，机器人不显示。
- 报告 Agent 的提示词、固定九个工具（`get_learning_overview`、`query_recall_logs`、`list_notebooks`、`list_words`、`list_groups`、`get_group`、`get_recommendation_candidates`、`get_memory_tip_candidates`、`write_report`）、一次性会话、预算与报告 SSE 事件语义保持不变；报告不得获得聊天会话或提案能力。
- 聊天使用全部 14 个 MCP 工具，直接以当前登录用户执行，不创建、记录或返回 MCP 访问令牌；工具定义只有一个注册表。
- 查询工具（`list_notebooks`、`list_words`、`list_groups`、`get_group`、`query_recall_logs`）通过话题与目的检查后直接执行；写工具（`create_notebook`、`rename_notebook`、`add_word`、`remove_word`、`create_group`、`rename_group`、`delete_group`、`add_group_words`、`remove_group_words`）每次必须先确认，确认前数据库没有业务变化。
- 提案默认 10 分钟过期；唯一幂等键保证同一提案最多执行一次；重试、停止、删除或结果未知都不能造成重复写入。确认/取消只对发起账号、发起时的认证会话、聊天会话、未过期提案有效；其他设备只读。
- 回忆答题且尚未揭示释义时：不向模型注册任何工具，提示词与上下文不含当前题释义；输出出现当前题释义即判失败。阶段由服务端回忆轮次状态决定，不信任客户端提交的页面阶段。
- 服务端独立检查输入、每次工具调用目的与输出片段；明确跑题不进入主回答循环、不调用工具；未通过输出检查的片段不得推送；检查服务出错按失败关闭；话题检查复用现有 AI 配置并计入单次运行模型调用预算。
- 同一会话同一时刻最多一个活动运行；发送创建幂等运行；会话 ID、run ID、提案 ID 属于其他账号时一律返回不存在。
- SQLite 只有一条连接：事务内只能用 `tx`，禁止在 `BeginTx` 后调用 `s.db.*`；AI 调用期间不得持有写事务。
- 所有新增写接口（发消息、停止、重试、改名、删除、确认/取消提案）都经过现有 CSRF 中间件；SSE 建立与恢复时重新校验登录状态与资源归属。
- CSP 保持 `default-src 'self'`；聊天脚本用 `textContent` 渲染模型文本，不使用 `innerHTML`；不新增前端依赖。
- 导出/导入格式不因聊天记录调整；AI 助理不能触发每日报告生成或修改报告内容（注册表不含报告工具，聊天接口也不暴露报告运行入口）。
- 每个任务结束必须 `gofmt`、`go vet ./...`、`go test ./...`、`go build ./...` 通过；改动 `web/static/input.css` 后必须运行 `make css` 同步 `web/static/app.css`。

## Review Focus

以下五处是设计隐含、现有测试不会自动覆盖、最容易出错的行为，每条都在对应任务的测试里钉死：

1. **整卡链接与内部控件、键盘访问冲突**：覆盖整卡的伪元素或包裹链接若压住设置/删除按钮，或把 `<button>`/`<form>` 嵌进 `<a>`，鼠标与键盘都会坏。Task 2、Task 3 用服务端渲染后的 HTML 断言链接不包裹内部控件、每张卡只有一个链接，并用 CSS 断言覆盖层与内部控件的 `z-index` 关系。
2. **公共层抽取改变报告 Agent**：把 ADK 抽到 `agentruntime` 时，最容易顺手把报告工具换成 14 个、改成持久会话或改事件语义。Task 5 保留并新增断言：报告工具面仍是九个、提示词 golden 不变、每次运行新建并删除独立 ADK 会话、事件映射保持原样。
3. **跨账号隔离与 SSE 生命周期**：会话、运行、事件、提案或 SSE 重连只要漏一个 `user_id` 条件，就能用 ID 探测或续接别人的对话；退出后旧连接也可能继续收事件。Task 8 对每个 store 查询做跨账号断言；Task 10/11 断言跨账号资源一律 404、未登录 API 返回 401、SSE 每次重连重新校验归属与登录。
4. **确认、停止、重试与跨设备下的重复写入**：重复点确认、确认时刚好过期、停止时提案在等待、另一设备点确认、失败后重试模型再次提出同一写操作、删除活动会话时工具正在等确认——任一竞态都不能让写发生两次或让未知结果被重试。Task 11 用真实 store 计数与可阻塞 fake agent 钉死每种情况，并要求 `executing`/`unknown` 提案拒绝自动重试。
5. **输出片段边界、话题检查失败与回忆泄题**：把模型 delta 直接转发、只在整段结束时检查、按固定小块切分导致释义跨块泄漏、或检查服务报错后仍继续生成，都会绕过设计。Task 12/13 用跨 delta 的隐藏释义、首个片段通过/第二个片段被拒、检查器返回错误、回忆中途切换轮次等用例断言：未通过片段从不到达事件流与数据库，已通过片段保留，检查失败关闭并给出可重试或引导终态。

## 测试策略与验收对照

- **Store 层**：`newTestStore(t)` 临时 SQLite；每个查询/写入都配一个第二账号的拒绝用例。聊天表用真实 SQL 验证唯一索引、级联删除与条件更新。
- **工具注册表层**：用真实 store 和 fake dictionary；14 个工具名单/权限/预览/标签均断言；预览前后比对业务表行数不变。
- **聊天层**：`chat.Agent` 用脚本化 fake，可直接调用 `RunRequest.Tools` 里的工具闭包并控制阻塞点；`TopicChecker` 用 fake 或 `httptest` 假 OpenAI 服务；时间用注入的 `Now` 与很短的 TTL/超时，不 sleep 分钟级。
- **Web 层**：沿用 `newAuthedTestClient` + `httptest`；聊天 API 测试用真实 `chat.Service` + fake agent/topics，SSE 测试读 `id:`/`data:` 行；前端交互用 `chat_ui_test.go` 对渲染出的 HTML 与 `chat.js` 做静态契约断言（仓库没有浏览器测试框架）。
- **ADK 集成**：复用 `adkloop_test.go` 的假 OpenAI HTTP 服务器模式验证流式与工具调用；抽取后的 `agentruntime` 自己带一份等价测试。
- **验收对照**：

| 设计验收项 | 覆盖任务 |
| --- | --- |
| 导航四项、旧地址重定向、通用回忆入口改到生词本 | Task 1 |
| 生词本卡片整卡点击、内部控件不误触、键盘可用 | Task 2 |
| 学习记录标题/空状态/返回文案、删小字、整卡点击 | Task 3 |
| 某日回忆记录无「查看全部」、保留筛选、返回来源报告与 run | Task 4 |
| 报告 Agent 九工具/提示词/一次性会话不变；MCP 与聊天同源 14 工具 | Task 5、Task 6、Task 7 |
| 双账号互不可见；同账号跨设备可见可续聊；SSE 重新鉴权 | Task 8、Task 10 |
| 首次发送才建档、首问命名、分页稳定、刷新换页恢复、切换丢弃迟到事件 | Task 8、Task 9、Task 14 |
| 查询直接执行、所有写操作确认后执行、取消/停止/过期/重复确认/未知结果不重复写 | Task 11 |
| 明确跑题不调工具、混合只答学习部分、输出拦截、检查失败关闭 | Task 12 |
| 回忆未揭示释义无工具、无押题上下文、输出泄题即失败 | Task 13 |
| 桌面浮窗/手机底部面板、流式/停止/重试/多会话/历史/改名/删除、AI 未配置 | Task 14、Task 15 |
| 无 JS 原页面可用、机器人不显示；CSP 与依赖约束 | Task 2、Task 3、Task 14 |

---

### Task 1: 导航收敛与回忆入口重定向

**Files:**
- Modify: `web/templates/partials.html:52-74`（导航）、`:346-348`（空记录文案）
- Delete: `web/templates/recall_select.html`
- Modify: `internal/web/server.go:197`（`GET /recall` 路由）
- Modify: `internal/web/recall_handlers.go:46-52`、`:161`、`:372`
- Modify: `internal/web/recall_scope.go:167`
- Modify: `internal/web/report_handlers.go:545`
- Modify: `web/templates/report.html:43,55`
- Modify: `web/static/input.css`（导航 droplet 槽位）并通过 `make css` 更新 `web/static/app.css`
- Test: `internal/web/recall_handlers_test.go`、`internal/web/report_run_test.go`、`web/styles_test.go`

**Interfaces:**
- Produces: `func (s *Server) handleRecallRedirect(w http.ResponseWriter, r *http.Request)`：`http.Redirect(w, r, "/notebooks", http.StatusSeeOther)`。
- Produces: 导航 `Active` 取值仅 `lookup`、`notebooks`、`reports`、`settings`；回忆流程页面（`/recall/{id}`、`/recall/{id}/start`、`/recall/{id}/summary`）使用 `Active="notebooks"`。
- Consumes: 现有 `pageData`、`recallView` 结构不变。

- [ ] **Step 1: 更新样式测试为四项导航**

```go
// web/styles_test.go
if got := strings.Count(string(partials), `class="nav-icon"`); got != 4 {
    t.Errorf("nav should use 4 inline SVG icons, got %d", got)
}
if strings.Contains(string(partials), `href="/recall"`) || strings.Contains(string(partials), `href="/records"`) {
    t.Error("nav must not link to /recall or /records")
}
// TestNavReportSlot 断言 input.css 含 `[data-active="reports"]` 与 `/ 4`，
// 且没有 `[data-active="recall"]`、`[data-active="records"]`；reports 槽位为 2、settings 为 3。
```

- [ ] **Step 2: 写/改 Web 测试**

```go
func TestRecallSelectRedirectsToNotebooks(t *testing.T) {
    tc := newAuthedTestClient(t)
    resp := tc.get("/recall")
    if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/notebooks" {
        t.Fatalf("code=%d location=%q", resp.Code, resp.Header().Get("Location"))
    }
}

func TestNavHasFourOrderedItems(t *testing.T) {
    tc := newAuthedTestClient(t)
    body := tc.get("/lookup").Body.String()
    order := []string{`href="/lookup"`, `href="/notebooks"`, `href="/reports"`, `href="/settings"`}
    last := -1
    for _, href := range order {
        i := strings.Index(body, href)
        if i < 0 || i <= last { t.Fatalf("nav order broken at %s", href) }
        last = i
    }
    if got := strings.Count(body, `class="nav-link`); got != 4 { t.Fatalf("nav links=%d", got) }
    if strings.Contains(body, `href="/recall"`) || strings.Contains(body, `href="/records"`) {
        t.Fatalf("removed nav item still linked")
    }
}

func TestRecallPagesDoNotHighlightRemovedNav(t *testing.T) {
    tc := newAuthedTestClient(t)
    tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
    body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
    if !strings.Contains(body, `data-active="notebooks"`) {
        t.Fatalf("recall page should mark notebooks nav active: %s", body)
    }
}
```

同时把 `report_run_test.go` 中 `RecallURL`/`href="/recall"` 的断言改为 `"/notebooks"`，并断言不足门槛文案旁链接文案为「去生词本」；把 `report_handlers_test.go` 等剩余断言 `href="/notebooks"`。

- [ ] **Step 3: 运行测试确认失败**

Run: `go test ./internal/web ./web -run 'TestRecallSelectRedirectsToNotebooks|TestNavHasFourOrderedItems|TestRecallPagesDoNotHighlightRemovedNav|TestIconsAreInlineSVG|TestNavReportSlot' -v`
Expected: FAIL（`/recall` 仍返回 200，导航仍 6 项）。

- [ ] **Step 4: 实现**

- `partials.html` `nav` 只保留四个 `<a class="nav-link">`：查词 `/lookup`（lookup）、生词本 `/notebooks`（notebooks）、记录 `/reports`（reports）、设置 `/settings`（settings）。`icon_cards` 模板定义可保留在 `partials.html`，不再放入导航。
- `input.css`：`.nav-droplet` 的 `left` 与 `width` 中 `/ 6` 改为 `/ 4`；删除 `[data-active="recall"]`、`[data-active="records"]` 规则，`reports` 设为 `--droplet-i: 2`，`settings` 设为 `--droplet-i: 3`；`lookup` 0、`notebooks` 1 不变。
- `server.go` 注册 `mux.HandleFunc("GET /recall", s.handleRecallRedirect)`；删除 `handleRecallSelect` 与 `recall_select.html`。
- `recall_handlers.go`、`recall_scope.go` 三处 `pageData(..., "recall")` 改为 `"notebooks"`。
- `partials.html` 空记录文案改为 `还没有回忆记录，去<a class="link" href="/notebooks">生词本</a>开始回忆吧。`
- `report_handlers.go` 不足门槛 JSON 的 `recall_url` 改为 `"/notebooks"`；`report.html` 两处 `href="/recall"` 改为 `/notebooks`，文案「去回忆」改为「去生词本」（保留 `id="report-live-go-recall"`）。

- [ ] **Step 5: 运行测试与构建并提交**

Run: `make css && gofmt -w internal/web && go test ./internal/web ./web && go vet ./... && go build ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: consolidate navigation and recall entry"
```

---

### Task 2: 生词本卡片整卡可点击

**Files:**
- Modify: `web/templates/notebooks.html:21-58`
- Modify: `web/static/input.css`（`.notebook-card` 区域）并通过 `make css` 更新 `web/static/app.css`
- Test: `internal/web/notebook_handlers_test.go`、`web/styles_test.go`

**Interfaces:**
- Produces: 生词本卡片内唯一的详情链接 `<a class="notebook-link" href="/notebooks/{{.ID}}">{{.Name}}</a>`；设置按钮与设置面板保持原来的 `data-settings-toggle`、`aria-controls`、`aria-expanded` 与表单 action。
- Consumes: 无。

- [ ] **Step 1: 写失败测试**

在 `web/styles_test.go` 增加辅助 `func readInputCSS(t *testing.T) string`（读取并返回 `static/input.css`，供 Task 2/3/11 的 CSS 断言复用）。

```go
func TestNotebookCardIsWholeClickableLink(t *testing.T) {
    tc := newAuthedTestClient(t)
    body := tc.get("/notebooks").Body.String()
    link := fmt.Sprintf(`<a class="notebook-link" href="/notebooks/%d">默认生词本</a>`, tc.notebook.ID)
    if !strings.Contains(body, link) { t.Fatalf("missing whole-card link %q: %s", link, body) }
    if strings.Contains(body, ">浏览<") { t.Fatal("the 浏览 button must be removed") }
    if strings.Contains(body, `class="notebook-link"`) && strings.Count(body, `class="notebook-link"`) != 1 {
        t.Fatal("each notebook card must have exactly one detail link")
    }
    for _, want := range []string{
        `data-settings-toggle`, `aria-controls="notebook-settings-`,
        fmt.Sprintf(`action="/notebooks/%d/rename"`, tc.notebook.ID),
        fmt.Sprintf(`action="/notebooks/%d/default"`, tc.notebook.ID),
        fmt.Sprintf(`action="/notebooks/%d/delete"`, tc.notebook.ID),
    } {
        if !strings.Contains(body, want) { t.Fatalf("missing internal control %q", want) }
    }
    // 链接必须在卡片文案内，且任何 <form> 不得出现在该 <a> 内：链接只包住名称文本。
    if strings.Contains(link, "<form") || strings.Contains(link, "<button") {
        t.Fatal("detail link must not wrap forms or buttons")
    }
}
```

```go
// web/styles_test.go
func TestNotebookCardOverlayLayering(t *testing.T) {
    css := readInputCSS(t)
    link := ruleBlock(css, ".notebook-link::after")
    if !strings.Contains(link, "position: absolute") || !strings.Contains(link, "inset: 0") {
        t.Fatal(".notebook-link::after must cover the entire card")
    }
    if !strings.Contains(ruleBlock(css, ".notebook-card .notebook-foot"), "z-index: 2") ||
        !strings.Contains(ruleBlock(css, ".notebook-card .notebook-settings"), "z-index: 2") {
        t.Fatal("internal controls must sit above the overlay link")
    }
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/web ./web -run 'TestNotebookCardIsWholeClickableLink|TestNotebookCardOverlayLayering' -v`
Expected: FAIL（仍存在「浏览」按钮与旧结构）。

- [ ] **Step 3: 实现**

`notebooks.html` 卡片结构：

```html
<li class="card notebook-card">
  <div class="notebook-line">
    <h2 class="notebook-name"><a class="notebook-link" href="/notebooks/{{.ID}}">{{.Name}}</a></h2>
    {{if .IsDefault}}<span class="badge badge-default">默认</span>{{end}}
  </div>
  <p class="notebook-meta">{{.WordCount}} 个单词 · <span class="hidden sm:inline">更新于 </span>{{FormatDate .UpdatedAt}}</p>
  <div class="notebook-foot">
    <button class="btn btn-icon" type="button" data-settings-toggle ...>{{template "icon_settings"}}</button>
  </div>
  <div class="notebook-settings" id="notebook-settings-{{.ID}}" hidden> ... 原四个/三个表单不变 ... </div>
</li>
```

`input.css` 在 `.notebook-card` 区域增加：

```css
.notebook-link { color: inherit; text-decoration: none; }
.notebook-link::after { content: ""; position: absolute; inset: 0; z-index: 1; border-radius: inherit; }
.notebook-card .notebook-foot,
.notebook-card .notebook-settings { position: relative; z-index: 2; }
.notebook-card { transition: transform .15s ease, box-shadow .15s ease; }
.notebook-card:has(.notebook-link:hover) { transform: translateY(-1px); }
.notebook-card:has(.notebook-link:active) { transform: scale(.995); }
.notebook-link:focus-visible { outline: none; }
.notebook-link:focus-visible::after { outline: 3px solid #1F73D6; outline-offset: 2px; }
@media (prefers-reduced-motion: reduce) {
  .notebook-card { transition: none; }
  .notebook-card:has(.notebook-link:hover), .notebook-card:has(.notebook-link:active) { transform: none; }
}
```

- [ ] **Step 4: 运行测试并提交**

Run: `make css && go test ./internal/web ./web && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: make notebook cards fully clickable"
```

---

### Task 3: 学习记录主页

**Files:**
- Modify: `web/templates/reports.html`
- Modify: `web/templates/report.html:3,13`
- Modify: `internal/web/report_handlers.go:102-133`（`reportDetailData` 增加 `RecordsURL`）、`:168`、`:479`、`:273-398`
- Modify: `web/static/input.css`（`.report-list-link`）并通过 `make css` 更新 `app.css`
- Test: `internal/web/report_handlers_test.go`、`web/styles_test.go`、内部 `report_run_test.go`

**Interfaces:**
- Produces: `reportDetailData.RecordsURL string`：默认 `"/records?date="+dateStr`；当请求带 `?run=<runID>` 且该 run 经 `loadReportRun` 校验属于当前用户与日期时，为 `"/records?date="+dateStr+"&run="+url.QueryEscape(run.RunID)`。
- Produces: `/reports` 与报告详情页 `pageData` 标题均为 `"学习记录"`。
- Consumes: 现有 `loadReportRun`、`renderReportDetail`。

- [ ] **Step 1: 写/改测试**

```go
func TestReportsPageTitleCopyAndWholeCardLinks(t *testing.T) {
    tc := newAuthedTestClient(t)
    saveTestReport(t, tc, "2026-12-11", 86, 4, 1, []byte(`{}`), nil)
    body := tc.get("/reports").Body.String()
    for _, want := range []string{
        `<h1 class="page-title">学习记录</h1>`,
        `<a class="report-list-link" href="/reports/2026-12-11">`,
    } { if !strings.Contains(body, want) { t.Fatalf("missing %q: %s", want, body) } }
    for _, forbidden := range []string{
        "每天 23:00 汇总当天的练习", `class="report-list-date"`, "学习报告</h1>",
    } { if strings.Contains(body, forbidden) { t.Fatalf("should not contain %q", forbidden) } }
    if got := strings.Count(body, `href="/reports/2026-12-11"`); got != 1 {
        t.Fatalf("each report card should expose exactly one link, got %d", got)
    }
}

func TestReportsEmptyCopyAndOlderLink(t *testing.T) {
    tc := newAuthedTestClient(t)
    if body := tc.get("/reports").Body.String(); !strings.Contains(body, "还没有学习记录") {
        t.Fatalf("empty copy missing: %s", body)
    }
    // 插入 31 份报告触发分页链接（可循环 saveTestReport 不同日期）
    // 断言 body 含 "更早的记录" 且不含 "更早的报告"
}

func TestReportDetailBackLinkCarriesRecordsURLAndRun(t *testing.T) {
    tc := newRunnerClient(t, &fakeReportRunner{})
    saveTestReport(t, tc, "2026-12-11", 86, 4, 1, []byte(`{}`), nil)
    createTestRun(t, tc.store, tc.user.ID, "run-1", "2026-12-11", time.Now().UTC())
    body := tc.get("/reports/2026-12-11").Body.String()
    if !strings.Contains(body, `← 学习记录`) || !strings.Contains(body, `/records?date=2026-12-11"`) {
        t.Fatalf("default records URL/back link wrong: %s", body)
    }
    withRun := tc.get("/reports/2026-12-11?run=run-1").Body.String()
    if !strings.Contains(withRun, `/records?date=2026-12-11&amp;run=run-1`) {
        t.Fatalf("run version missing from records URL: %s", withRun)
    }
}
```

```go
// web/styles_test.go
if !strings.Contains(ruleBlock(readInputCSS(t), ".report-list-link"), "display: block") {
    t.Fatal(".report-list-link must fill the card")
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/web ./web -run 'TestReportsPageTitleCopyAndWholeCardLinks|TestReportsEmptyCopyAndOlderLink|TestReportDetailBackLinkCarriesRecordsURLAndRun' -v`
Expected: FAIL。

- [ ] **Step 3: 实现**

- `reports.html`：标题 `<h1 class="page-title">学习记录</h1>`，删除 `<p class="page-subtitle">…</p>`；保留 AI 未配置提示（文案「学习报告需要配置 AI 后才能启用。」不变，属于报告术语）；列表项：

```html
<li class="card report-list-item">
  <a class="report-list-link" href="/reports/{{.Date}}">
    <span class="report-list-date">{{.Date}} · {{.Weekday}}</span>
    {{/* 原状态/得分段落原样搬入，不改文案 */}}
  </a>
</li>
```

  分页链接文案「更早的记录」；空状态「还没有学习记录。」。
- `report.html`：返回链接 `← 学习记录`；菜单链接改为 `href="{{.RecordsURL}}"`（文案「查看当天的回忆记录」保留）。
- `report_handlers.go`：`handleReportsList` 与 `renderReportDetail` 的 `pageData(..., "学习记录", "reports")`；`buildReportDetail` 计算 `RecordsURL`（仅当 `r.URL.Query().Get("run") != "" && hasRun` 时带 `&run=`，使用 `url.QueryEscape`）。
- `input.css` 增加：

```css
.report-list-link { display: block; color: inherit; text-decoration: none; border-radius: inherit; }
.report-list-link:hover { text-decoration: underline; }
.report-list-link:focus-visible { outline: 3px solid #1F73D6; outline-offset: 4px; }
```

- [ ] **Step 4: 运行测试并提交**

Run: `make css && go test ./internal/web ./web && go vet ./...`
Expected: PASS（旧测试中只有标题/文案相关断言需随本任务更新）。

```bash
git add -A && git commit -m "feat: turn reports into the unified learning records page"
```

---

### Task 4: 某日回忆记录页与返回路径

**Files:**
- Modify: `internal/web/records_handlers.go`（整体重写日期视图）
- Modify: `web/templates/records.html`
- Modify: `web/templates/partials.html:351-366`（删除 `records_more_body`/`records_more`/`records_fragment`）
- Test: `internal/web/records_handlers_test.go`

**Interfaces:**
- Produces: `GET /records?date=YYYY-MM-DD[&notebook=ID][&run=RUN_ID]` 只渲染该日回忆记录；缺 `date` 或日期非规范 `2006-01-02` 时 `303` 到 `/reports`。
- Produces: `recordsData{Base; Groups []DayGroup; Filter, Date, RunID, BackURL string}`。`RunID` 仅在 `run` 参数经 `store.ReportRunByRunID(ctx, userID, runID)` 找到且 `run.ReportDate == date` 时非空；`BackURL = "/reports/"+date` 或 `"/reports/"+date+"?run="+url.QueryEscape(runID)`。任意其他查询参数不参与返回链接。
- Consumes: `store.QueryRecallLogs`、`store.ReportRunByRunID`、`GroupLogs`。

- [ ] **Step 1: 写/改测试**

```go
func TestRecordsRedirectsWithoutValidDate(t *testing.T) {
    tc := newAuthedTestClient(t)
    for _, path := range []string{"/records", "/records?date=", "/records?date=2026-13-01", "/records?date=2026-02-30&notebook=1"} {
        resp := tc.get(path)
        if resp.Code != http.StatusSeeOther || resp.Header().Get("Location") != "/reports" {
            t.Fatalf("%s: code=%d loc=%q", path, resp.Code, resp.Header().Get("Location"))
        }
    }
}

func TestRecordsDateViewShowsOnlyThatDay(t *testing.T) {
    tc := newAuthedTestClient(t)
    apple := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
    grape := tc.seedWord(tc.notebook.ID, "grape", "n. 葡萄")
    ctx := context.Background()
    tc.store.AnswerWord(ctx, tc.notebook.ID, apple.ID, true, time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC))
    tc.store.AnswerWord(ctx, tc.notebook.ID, grape.ID, true, time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
    body := tc.get("/records?date=2026-12-11").Body.String()
    if !strings.Contains(body, "apple") || strings.Contains(body, "grape") { t.Fatalf("date filter failed: %s", body) }
    for _, want := range []string{
        `href="/reports/2026-12-11"`, "返回学习记录详情",
        `<input type="hidden" name="date" value="2026-12-11">`,
    } { if !strings.Contains(body, want) { t.Fatalf("missing %q", want) } }
    for _, forbidden := range []string{"查看全部", "加载更早", `hx-get="/records`, `id="load-more"`} {
        if strings.Contains(body, forbidden) { t.Fatalf("date view must not contain %q", forbidden) }
    }
}

func TestRecordsBackLinkValidatesRunOwnershipAndDate(t *testing.T) {
    tc := newAuthedTestClient(t)
    createTestRun(t, tc.store, tc.user.ID, "run-1", "2026-12-11", time.Now().UTC())
    ok := tc.get("/records?date=2026-12-11&run=run-1").Body.String()
    if !strings.Contains(ok, `href="/reports/2026-12-11?run=run-1"`) ||
        !strings.Contains(ok, `<input type="hidden" name="run" value="run-1">`) { t.Fatalf("valid run not preserved: %s", ok) }
    wrongDate := tc.get("/records?date=2026-12-10&run=run-1").Body.String()
    if strings.Contains(wrongDate, "run-1") { t.Fatal("run for another date must be ignored") }
    other, _, err := tc.store.CreateUser(context.Background(), "child", "hash", "孩子的本")
    if err != nil { t.Fatal(err) }
    createTestRun(t, tc.store, other.ID, "foreign", "2026-12-11", time.Now().UTC())
    evil := tc.get("/records?date=2026-12-11&run=foreign&next=https://evil.example").Body.String()
    if strings.Contains(evil, "evil.example") || strings.Contains(evil, "foreign") { t.Fatal("untrusted return URL leaked") }
}
```

原 `TestRecordsFilterByNotebook`、`TestRecordsPageShowsDayGroupsAndCounts`、`TestRecordsEmpty`、`TestRecordsIgnoresForeignNotebookFilter` 都改走 `/records?date=2026-12-11` 并把作答时间固定到该日；`TestRecordsCursorPagination` 替换为 `TestRecordsDateViewHasNoLoadMore`；`TestRecordsDateFilter` 改为断言无「查看全部」、有返回按钮和隐藏 `date`，筛选提交仍停留日期。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/web -run 'TestRecords' -v`
Expected: FAIL（`/records` 无日期仍返回 200，日期页仍有「查看全部」）。

- [ ] **Step 3: 实现**

`handleRecords`：

1. 取 `date := r.URL.Query().Get("date")`；用 `time.ParseInLocation("2006-01-02", date, s.loc)` 校验 `err == nil && day.Format("2006-01-02") == date`，否则 `http.Redirect(w, r, "/reports", http.StatusSeeOther); return`。
2. 解析 `notebook` 过滤（保持原逻辑，非法/他人 ID 静默回落到全部）。
3. `runID := strings.TrimSpace(r.URL.Query().Get("run"))`；非空时查 `s.store.ReportRunByRunID(r.Context(), userID, runID)`：`ErrNotFound` 或其他账号/日期不符则 `runID=""`；其他存储错误 `s.fail`。
4. 查询当天记录 `QueryRecallLogs`（`From`/`To` 按 `s.loc`，`NotebookID`，`Limit: recordsDateLimit`，删除 `ListRecallLogs` 与无限滚动相关代码）。
5. 组装 `recordsData{Filter, Date: date, RunID: runID, BackURL: ...}`，`pageData(w, r, "回忆记录", "records")`，始终整页渲染 `records`；删除 `isHtmx` 分支。

`records.html`：

```html
<header class="page-head">
  <a class="btn" href="{{.BackURL}}">← 返回学习记录详情</a>
  <h1 class="page-title">回忆记录</h1>
  <p class="page-subtitle">按天看看认识了多少、卡住了哪些。</p>
</header>
<form class="card filter-row" method="get" action="/records">
  <input type="hidden" name="date" value="{{.Date}}">
  {{if .RunID}}<input type="hidden" name="run" value="{{.RunID}}">{{end}}
  <!-- 原 notebook select 不变 -->
</form>
<div id="records-list">{{template "records_days" .}}</div>
```

- [ ] **Step 4: 运行测试并提交**

Run: `go test ./internal/web && go vet ./... && go build ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: scope raw recall records to a report day"
```

---

### Task 5: 抽取共享 ADK 运行层并保持报告 Agent 不变

**Files:**
- Create: `internal/agentruntime/engine.go`、`internal/agentruntime/tools.go`、`internal/agentruntime/events.go`、`internal/agentruntime/budget.go`
- Create: `internal/agentruntime/engine_test.go`、`internal/agentruntime/events_test.go`
- Modify: `internal/report/adkloop/model.go`、`internal/report/adkloop/adkloop.go`
- Delete: `internal/report/adkloop/events.go`
- Modify: `internal/report/adkloop/adkloop_test.go`（把 mapper 单测迁往 `agentruntime/events_test.go`，保留 loop 集成/预算/配置测试）
- Modify: `go.mod` / `go.sum`（`github.com/google/jsonschema-go` 由间接依赖变为直接依赖，运行 `go mod tidy`，不引入新模块）

**Interfaces:**
- Produces（`internal/agentruntime`）：

```go
type Config struct { BaseURL, APIKey, Model string; MaxLLMCalls int; AppName string }
func New(cfg Config) (*Engine, error) // 校验 model/baseURL/APIKey，构造 openaimodel（APIChatCompletions），不联网

type ToolSpec struct {
    Name, Description string
    InputSchema *jsonschema.Schema
    Invoke func(ctx context.Context, args map[string]any) (any, error)
}
type Message struct { Role, Text string } // Role: "user" | "model"
type RunRequest struct {
    UserID, SessionID, Instruction string
    History []Message
    Prompt string
    Tools []ToolSpec
    MaxLLMCalls int // 0 用 Engine 默认（24）
    Budget *CallBudget
}
type EventKind string
const (
    EventTextDelta EventKind = "text_delta"
    EventToolCall  EventKind = "tool_call"
    EventToolResult EventKind = "tool_result"
)
type Event struct {
    Kind EventKind; Text, ToolName, CallID, ArgsSummary, ResultSummary string
    OK bool; ElapsedMS int64
}
var ErrBudgetExceeded = errors.New("agentruntime: model call budget exceeded")
func (e *Engine) Run(ctx context.Context, req RunRequest) iter.Seq2[Event, error]
```

```go
// budget.go
type CallBudget struct { /* mutex + remaining int */ }
func NewCallBudget(maxCalls int) *CallBudget
func (b *CallBudget) Take() bool // 剩余 >0 时减一并返回 true；budget 为 nil 时不限制
func (b *CallBudget) Remaining() int
```

- Produces（事件映射，供 `agentruntime` 与测试直接使用）：

```go
type EventMapper struct { /* 同现有 adkloop.eventMapper 行为 */ }
func NewEventMapper(summaries map[string]func(map[string]any) string) *EventMapper
func (m *EventMapper) MapEvent(ev *session.Event) []Event
```

- Consumes：现有 `report.AgentTool`、`report.ToolSpecs`、`report.AgentInstruction`、`report.RunContext`、`report.Toolbox`、`report.LoopEvent`。

- [ ] **Step 1: 写 `agentruntime` 测试（含迁移的 mapper 测试）**

`engine_test.go` 至少包含：

```go
func TestNewValidatesConfig(t *testing.T) // model/baseURL/APIKey 任一为空返回错误
func TestNewDoesNotReachNetwork(t *testing.T) // 指向不可达地址 New 仍成功
func TestRunStreamsTextAndSeedsHistory(t *testing.T)
// httptest 假 OpenAI SSE：断言系统指令、History 中 user/model 顺序、Prompt 最后一条 user
// 响应流式输出 "你"、"好" 与聚合后的 "你好"，事件序列只有两条 text_delta 且拼接为 "你好"
func TestRunBudgetExceeded(t *testing.T) // MaxLLMCalls=1，假服务持续请求工具，返回 agentruntime.ErrBudgetExceeded
func TestRunHonorsSharedCallBudget(t *testing.T)
// NewCallBudget(1) 先 Take() 一次，Engine.Run 携带该 Budget 时在首次模型调用前返回 ErrBudgetExceeded
func TestRunCancelReturnsContextError(t *testing.T) // 取消 ctx，迭代返回 context.Canceled
```

`events_test.go` 迁移自 `adkloop_test.go` 的 `TestLoopHidesThoughtAndAggregatedText`、`TestEventMapperToolLifecycle`，把 `report.ToolSpecs` 换成 `map[string]func(map[string]any) string{"list_words": ...}`，并把断言类型改为 `agentruntime.Event`；额外断言未知工具摘要为空、原始 payload 不出现在 `ResultSummary`。

- [ ] **Step 2: 运行新测试确认失败**

Run: `go test ./internal/agentruntime -v`
Expected: FAIL（包不存在）。

- [ ] **Step 3: 实现 `internal/agentruntime`**

- `engine.go`：把 `adkloop/model.go` 的模型构造与配置校验移入 `New`；`Engine` 持有 `model.LLM`、`session.Service`（`session.InMemoryService()`）、`appName`、`maxLLMCalls`。`Run` 内：`SessionID` 为空报错；创建 ADK 会话；用 `session.AppendEvent(ctx, sess, &session.Event{Author: author, Content: genai.NewContentFromText(msg.Text, role)})` 写入 `History`（user → role `user`/Author `user`，model → role `model`/Author `"chat_agent"` 或 `agentName`）；用 `functiontool.New[map[string]any, map[string]any](functiontool.Config{Name, Description, InputSchema: spec.InputSchema}, handler)` 包装工具（handler 把 `args` marshal 成 JSON 调用 `spec.Invoke`，再把结果转成 `map[string]any`；非对象输出包在 `{"result": ...}` 下，规则同现有 `toolResultObject`）；`llmagent.New` + `runner.New`；`RunConfig{StreamingMode: StreamingModeSSE, MaxLLMCalls: maxCalls}`；若 `req.Budget != nil`，用包装的 `model.LLM` 在每次 `GenerateContent`/`GenerateContentStream` 前调用 `budget.Take()`，失败返回 `ErrBudgetExceeded`；遍历事件用 `EventMapper` 映射并 yield；ADK 预算错误 `errors.Is(err, adkagent.ErrLLMCallsLimitExceeded)` 包装为 `ErrBudgetExceeded`，ctx 取消返回 `ctx.Err()`；`defer sessions.Delete`。
- `events.go`：搬移并导出现有 `eventMapper` 逻辑，保留所有细节（跳过 `Thought`、只处理 model turn 文本、`Partial` 流式与聚合去重、工具调用只在非 Partial 事件产生、FunctionResponse `error`/`summary` 映射、elapsed ms、`callKey` 逻辑）。
- `budget.go`：如上接口；`Take` 用 mutex 保护，`maxCalls <= 0` 视为不限制（或正数校验由调用方保证）。
- `tools.go`：工具包装与 `toolResultObject` 搬迁。

- [ ] **Step 4: 改造报告适配器保持行为不变**

`internal/report/adkloop/model.go`：`Config` 与 `New` 签名不变，`New` 内部调用 `agentruntime.New(agentruntime.Config{..., AppName: "kids-study-words"})` 并保存 `*agentruntime.Engine`；删除 `session.InMemoryService` 与 `openaimodel` 直接构建。`adkloop.go`：`Loop.Run` 把 `report.ToolSpecs(tb)` 转成 `[]agentruntime.ToolSpec`（`Invoke` 保持 `spec.Invoke(ctx, raw)` 行为：`args` marshal 为 `json.RawMessage`），`Instruction: report.AgentInstruction(rc)`、`Prompt: userPrompt`、`SessionID: sessionIDFor(rc.RunID)`、`MaxLLMCalls: l.maxLLMCalls`（或让 engine 使用 Default，但保持原 24 常量语义），再把 `agentruntime.Event` 转回 `report.LoopEvent`。删除 `adkloop/events.go`。`adkloop_test.go`：删除 mapper 单测（已迁走），保留 `TestLoopWithFakeOpenAIServer`、`TestLoopBudgetExceeded`、`TestNewDoesNotReachNetwork`、`TestNewValidatesConfig`，并新增：

```go
func TestReportToolSurfaceUnchanged(t *testing.T) {
    specs := report.ToolSpecs(report.NewToolbox(nil, report.Scope{}))
    want := []string{"get_learning_overview", "query_recall_logs", "list_notebooks", "list_words",
        "list_groups", "get_group", "get_recommendation_candidates", "get_memory_tip_candidates", "write_report"}
    // 断言 len==9 且名称、顺序完全一致
}
```

- [ ] **Step 5: 运行全部测试并提交**

Run: `go mod tidy && gofmt -w internal/agentruntime internal/report/adkloop && go test ./internal/agentruntime ./internal/report/... && go test ./... && go vet ./... && go build ./...`
Expected: PASS。

```bash
git add -A && git commit -m "refactor: extract shared ADK agent runtime"
```

---

### Task 6: 内部工具注册表与 MCP 适配器

**Files:**
- Create: `internal/toolregistry/registry.go`、`notebooks.go`、`words.go`、`groups.go`、`recall.go`
- Create: `internal/toolregistry/registry_test.go`、`internal/toolregistry/tools_test.go`
- Modify: `internal/mcpserver/server.go`、`internal/mcpserver/types.go`
- Delete: `internal/mcpserver/tools_notebooks.go`、`tools_words.go`、`tools_groups.go`、`tools_recall.go`
- Create: `internal/mcpserver/adapter.go`
- Modify: `internal/mcpserver/server_test.go`（新增工具名单断言）；其余 `tools_*_test.go` 保持不改并继续通过
- Modify: `internal/web/server.go`（`Options.Tools *toolregistry.Set`、`New` 构造共享注册表并传入 `mcpserver.Config`）——本任务先加字段与接线，Task 15 由 `main` 注入共享实例

**Interfaces:**
- Produces（`internal/toolregistry`）：

```go
type Access string
const (
    AccessRead  Access = "read"
    AccessWrite Access = "write"
)

type Dictionary interface {
    Lookup(ctx context.Context, word string) (dict.Entry, error)
    Examples(ctx context.Context, word, exchange string, limit int) ([]dict.Sentence, error)
}

type Preview struct {
    Subject string `json:"subject"` // 例如：生词本「动物」
    Change  string `json:"change"`  // 例如：加入单词「apple」
    Impact  int    `json:"impact"`  // 受影响对象数量
}

type Tool struct {
    Name, Description string
    Access            Access
    InputSchema       *jsonschema.Schema
    Decode            func(raw json.RawMessage) (any, error)
    Invoke            func(ctx context.Context, userID int64, input any) (any, error)
    Preview           func(ctx context.Context, userID int64, input any) (Preview, error) // 读工具为 nil；写工具 Task 7 实现
    ProgressLabel     string // 例如「正在查看单词」「正在处理」
    ResultLabel       func(output any) string // 例如「已查看单词」「已加入生词本」
}

type Config struct {
    Store    *store.Store
    Dict     Dictionary
    Location *time.Location
    Now      func() time.Time
}
func New(cfg Config) *Set
func (s *Set) All() []Tool
func (s *Set) Get(name string) (Tool, bool)
func (s *Set) Names() []string // 固定注册顺序
```

- 注册的 14 个工具（名称、权限、输入 DTO 与现有 MCP 一致，DTO 字段及 `jsonschema` 标签原样迁移）：

| 名称 | Access |
| --- | --- |
| `list_notebooks`、`list_words`、`list_groups`、`get_group`、`query_recall_logs` | `AccessRead` |
| `create_notebook`、`rename_notebook`、`add_word`、`remove_word`、`create_group`、`rename_group`、`delete_group`、`add_group_words`、`remove_group_words` | `AccessWrite` |

- 标签（`ProgressLabel` / `ResultLabel` 返回值，测试逐字断言）：

| 工具 | ProgressLabel | ResultLabel |
| --- | --- | --- |
| `list_notebooks` | 正在查看生词本 | 已查看生词本 |
| `list_words` | 正在查看单词 | 已查看单词 |
| `list_groups` | 正在查看分组 | 已查看分组 |
| `get_group` | 正在查看分组 | 已查看分组 |
| `query_recall_logs` | 正在查看学习记录 | 已查看学习记录 |
| 9 个写工具 | 正在处理 | 分别是：已创建生词本 / 已重命名生词本 / 已加入生词本 / 已移出单词 / 已创建分组 / 已重命名分组 / 已删除分组 / 已加入分组 / 已移出分组 |

- Produces（MCP）：`mcpserver.Config` 增加 `Tools *toolregistry.Set`；为 nil 时 `NewHandler` 用 `toolregistry.New` 自建。`newServer` 使用 `cfg.tools.All()` 通过 `s.AddTool(&mcp.Tool{Name, Description, InputSchema}, rawHandler)` 注册；`newServer` 不再调用四个 `register*`。
- 兼容别名：`internal/mcpserver/types.go` 保留 `NotebookInfo`、`GroupInfo`、`ExampleInfo`、`WordInfo` 及所有原有导出 DTO 的 type alias（如 `type ListNotebooksOutput = toolregistry.ListNotebooksOutput`、`QueryRecallLogsOutput`、`ListWordsInput` 等），保证现有 `internal/mcpserver/*_test.go` 不改也能编译。
- Consumes：`store.NotebookByID`、`WordByID`、`WordGroupByID`、`ListWords`、`CreateNotebook`、`RenameNotebook`、`AddWord`、`DeleteWord`、`CreateWordGroup`、`RenameWordGroup`、`DeleteWordGroup`、`SetGroupWords`、`GroupWordIDs`、`QueryRecallLogs`、`CachedExamples`、`report.NewToolbox`、`report.ErrNotebookNotFound` 等（行为与现有 MCP 工具逐项一致，错误文案不变）。

- [ ] **Step 1: 写注册表与 MCP 名单测试**

```go
func TestRegistryExposesAllFourteenTools(t *testing.T) {
    set := toolregistry.New(toolregistry.Config{Store: st, Dict: d, Location: time.UTC})
    want := []string{
        "list_notebooks", "create_notebook", "rename_notebook",
        "list_words", "add_word", "remove_word",
        "list_groups", "get_group", "create_group", "rename_group", "delete_group",
        "add_group_words", "remove_group_words", "query_recall_logs",
    }
    if got := set.Names(); !slices.Equal(got, want) { t.Fatalf("names=%v", got) }
    for _, name := range want {
        tool, ok := set.Get(name)
        if !ok || tool.Description == "" || tool.InputSchema == nil || tool.Decode == nil ||
            tool.Invoke == nil || tool.ProgressLabel == "" || tool.ResultLabel == nil {
            t.Fatalf("%s incomplete: %+v", name, tool)
        }
        if tool.Access == toolregistry.AccessWrite && tool.ProgressLabel != "正在处理" {
            t.Fatalf("%s progress=%q", name, tool.ProgressLabel)
        }
        if tool.Access == toolregistry.AccessRead && tool.Preview != nil {
            t.Fatalf("%s read tool must not have Preview", name)
        }
    }
}
```

```go
// internal/mcpserver/server_test.go
func TestMCPExposesAllRegistryTools(t *testing.T) {
    env := newTestEnv(t)
    res, err := env.Session.ListTools(context.Background(), nil)
    if err != nil { t.Fatal(err) }
    var names []string
    for _, tool := range res.Tools { names = append(names, tool.Name) }
    slices.Sort(names)
    want := append([]string(nil), toolregistry.New(toolregistry.Config{Store: env.Store, Dict: env.Dict}).Names()...)
    slices.Sort(want)
    if !slices.Equal(names, want) || len(names) != 14 { t.Fatalf("mcp tools=%v registry=%v", names, want) }
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/toolregistry ./internal/mcpserver -run 'TestRegistryExposesAllFourteenTools|TestMCPExposesAllRegistryTools' -v`
Expected: FAIL（包不存在）。

- [ ] **Step 3: 实现注册表与 MCP 适配器**

- 泛型构造辅助（`registry.go`）：

```go
type typedSpec[In, Out any] struct {
    Name, Description string
    Access Access
    Run func(ctx context.Context, userID int64, in In) (Out, error)
    ProgressLabel string
    ResultLabel string
}
func newTypedTool[In, Out any](spec typedSpec[In, Out]) Tool
// InputSchema 用 jsonschema.For[In](nil) 生成并断言根类型为 object；
// Decode: raw 为空视为 "{}"，json.Unmarshal 到 In（不执行任何业务写入）；
// Invoke: 断言 input 类型为 In，调用 spec.Run；ResultLabel 返回固定 spec.ResultLabel。
```

- 把四个 `tools_*.go` 的 DTO、校验函数（`validNotebookName`、`validGroupName`、`normalizeGroupWordNames`、`resolveGroupWords`、`loadMCPNotebook`、`loadMCPGroup`、`parseTimeBound`、`applyRecallBounds`、`clampRecallLimit`、`clampRecallOffset` 等）与处理体原样迁入 `toolregistry` 对应文件；`toolError` 同义辅助保留（错误文案 `"操作失败，请稍后重试"`）。`report.NewToolbox(...).ListNotebooks/ListWords/...` 用法保持不变。
- `mcpserver/adapter.go`：

```go
func registerRegistryTools(s *mcp.Server, set *toolregistry.Set, userID int64) {
    for _, t := range set.All() {
        t := t
        s.AddTool(&mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema},
            func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
                input, err := t.Decode(req.Params.Arguments)
                if err != nil { return toolErrorResult(err), nil }
                out, err := t.Invoke(ctx, userID, input)
                if err != nil { return toolErrorResult(err), nil }
                raw, err := json.Marshal(out)
                if err != nil { return toolErrorResult(err), nil }
                return &mcp.CallToolResult{
                    StructuredContent: out,
                    Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
                }, nil
            })
    }
}

func toolErrorResult(err error) *mcp.CallToolResult {
    return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}
```

- `mcpserver/types.go` 保留旧导出别名；删除旧工具文件；`newServer` 改为 `registerRegistryTools(s, cfg.tools, userID)`。
- `web.New`（`internal/web/server.go`）：`tools := opts.Tools`；为 nil 时用当前 `opts.Store`/`opts.Dict`/`opts.Location`/`opts.Now` 构造 `toolregistry.New(...)`；再传入 `mcpserver.Config{Tools: tools}`。`web.Options` 增加 `Tools *toolregistry.Set`。

- [ ] **Step 4: 运行 MCP 与注册表测试**

Run: `gofmt -w internal/toolregistry internal/mcpserver && go test ./internal/toolregistry ./internal/mcpserver -v`
Expected: PASS（原有 20 个 MCP 行为测试全部不改仍通过）。

- [ ] **Step 5: 提交**

```bash
git add -A && git commit -m "feat: share one tool registry between MCP and chat"
```

---

### Task 7: 写操作自然语言预览与影响数量

**Files:**
- Modify: `internal/toolregistry/registry.go`（`typedSpec` 增加 `Preview`）、`notebooks.go`、`words.go`、`groups.go`
- Test: `internal/toolregistry/preview_test.go`

**Interfaces:**
- Produces: 9 个写工具的 `Tool.Preview(ctx, userID, input)`；必须完整校验参数与目标对象属于当前账号，且**不执行任何业务写入**。`Impact` 含义与 `Subject`/`Change` 格式（测试断言包含这些关键片段/数量）：

| 工具 | Subject | Change | Impact |
| --- | --- | --- | --- |
| `create_notebook` | `生词本` | `新建生词本「{name}」` | 1 |
| `rename_notebook` | `生词本「{旧名}」` | `重命名为「{新名}」` | 1 |
| `add_word` | `生词本「{nb}」` | `加入单词「{word}」` | 1（词典无该词或已在生词本中直接返回对应错误，不生成预览） |
| `remove_word` | `生词本「{nb}」` | `移除单词「{word}」` | 1（单词不在生词本中返回 `生词本里没有「word」`） |
| `create_group` | `生词本「{nb}」` | `新建分组「{name}」` | 1 |
| `rename_group` | `分组「{旧名}」` | `重命名为「{新名}」` | 1 |
| `delete_group` | `分组「{name}」` | `删除分组（单词保留在生词本中）` | 分组内单词数 `len(GroupWordIDs)` |
| `add_group_words` | `分组「{g}」` | `加入 {len(Added)} 个单词（{len(AlreadyPresent)} 个已存在，{len(NotFound)} 个不在生词本中）` | `len(Added)` |
| `remove_group_words` | `分组「{g}」` | `移出 {len(Removed)} 个单词（{len(NotPresent)} 个不在分组中，{len(NotFound)} 个不在生词本中）` | `len(Removed)` |

  系统分组只读校验、目标不存在/属于他人时返回与执行工具完全相同的短中文错误（如 `分组不存在`、`生词本不存在`、`「推荐单词」是系统推荐分组，不能手动修改。`）。

- Consumes: 现有 store 方法；`add_word` 预览可读 `CachedExamples`/`Dict.Lookup`（只读）；`add_group_words`/`remove_group_words` 复用 `resolveGroupWords` 的读逻辑但不得调用 `SetGroupWords`。

- [ ] **Step 1: 写失败测试**

`preview_test.go` 的 fixture：用 `store.Open` 建临时库，`CreateFirstUser("parent","hash","默认生词本")` 建用户 A 与默认生词本，`AddWord("apple", Translation:"苹果")` 与 `AddWord("pear", Translation:"梨")`，`CreateWordGroup(notebook.ID,"动物")` 后 `SetGroupWords` 只含 apple；`fakeDict` 提供 `apple`、`pear`、`grape` 词条（不含 `zzz`）。`env.snapshotCounts()` 返回 `notebooks/words/word_groups/word_group_members` 四张表的 `COUNT(*)`；第二用户 B 用 `CreateUser` + 自己的生词本/单词/分组。

```go
func TestWritePreviewsDescribeChangeWithoutWriting(t *testing.T) {
    env := newRegistryFixture(t) // 用户 A：默认生词本、word apple、分组 动物（含 apple）
    cases := []struct{ name string; args map[string]any; subject, change string; impact int }{
        {"create_notebook", map[string]any{"name": "学校"}, "生词本", "新建生词本「学校」", 1},
        {"rename_notebook", map[string]any{"notebook_id": env.Notebook.ID, "name": "我的本"}, "生词本「默认生词本」", "重命名为「我的本」", 1},
        {"add_word", map[string]any{"notebook_id": env.Notebook.ID, "word": "pear"}, "生词本「默认生词本」", "加入单词「pear」", 1},
        {"remove_word", map[string]any{"notebook_id": env.Notebook.ID, "word": "apple"}, "生词本「默认生词本」", "移除单词「apple」", 1},
        {"create_group", map[string]any{"notebook_id": env.Notebook.ID, "name": "水果"}, "生词本「默认生词本」", "新建分组「水果」", 1},
        {"rename_group", map[string]any{"group_id": env.Group.ID, "name": "动物们"}, "分组「动物」", "重命名为「动物们」", 1},
        {"delete_group", map[string]any{"group_id": env.Group.ID}, "分组「动物」", "删除分组（单词保留在生词本中）", 1},
        {"add_group_words", map[string]any{"group_id": env.Group.ID, "words": []any{"apple", "pear", "zzz"}},
            "分组「动物」", "加入 1 个单词（1 个已存在，1 个不在生词本中）", 1},
        {"remove_group_words", map[string]any{"group_id": env.Group.ID, "words": []any{"apple", "grape"}},
            "分组「动物」", "移出 1 个单词（0 个不在分组中，1 个不在生词本中）", 1},
    }
    before := env.snapshotCounts()
    for _, tc := range cases {
        set := toolregistry.New(env.cfg)
        tool, _ := set.Get(tc.name)
        in, err := tool.Decode(mustJSON(t, tc.args))
        if err != nil { t.Fatalf("%s decode: %v", tc.name, err) }
        p, err := tool.Preview(context.Background(), env.User.ID, in)
        if err != nil { t.Fatalf("%s preview: %v", tc.name, err) }
        if p.Subject != tc.subject || p.Change != tc.change || p.Impact != tc.impact {
            t.Fatalf("%s preview=%+v", tc.name, p)
        }
    }
    if after := env.snapshotCounts(); after != before { t.Fatalf("preview wrote data: before=%v after=%v", before, after) }
}

func TestPreviewRejectsForeignTargetsAndSystemGroups(t *testing.T)
// 用户 B 的 notebook/group/word 对 A 的 Preview 返回「生词本不存在」「分组不存在」；
// 对系统分组 rename/delete/add_group_words/remove_group_words 返回系统分组只读文案，且不写入。
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/toolregistry -run 'TestWritePreviews|TestPreviewRejects' -v`
Expected: FAIL（`Preview` 未实现，nil）。

- [ ] **Step 3: 实现每个写工具的预览**

在 `typedSpec[In, Out]` 增加 `Preview func(ctx context.Context, userID int64, in In) (Preview, error)`，`newTypedTool` 在 `Preview != nil` 时把 type-erased 版本挂到 `Tool.Preview`。各文件按上表写预览函数；只调用 store 的读方法/`Dict.Lookup`/`Dict.Examples` 或 `CachedExamples`，不得调用任何写 store 方法。`add_word` 预览复用现有词条查询与重复检查逻辑；`add_group_words`/`remove_group_words` 复用 `resolveGroupWords` 的结果（不改 `current`）计算 Added/Removed/AlreadyPresent/NotPresent/NotFound。

- [ ] **Step 4: 运行测试并提交**

Run: `gofmt -w internal/toolregistry && go test ./internal/toolregistry ./internal/mcpserver && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: add write previews with impact counts to the tool registry"
```

---

### Task 8: 聊天持久化模型与存储

**Files:**
- Modify: `internal/store/schema.sql`（追加 5 张表与索引）
- Create: `internal/store/chat.go`
- Modify: `internal/store/words.go`（`UserWordByID`）
- Test: `internal/store/chat_test.go`

**Interfaces:**
- 状态与角色常量：

```go
const (
    ChatRoleUser      = "user"
    ChatRoleAssistant = "assistant"

    ChatMessageStatusDone     = "done"
    ChatMessageStatusError    = "error"
    ChatMessageStatusCanceled = "canceled"

    ChatRunStatusRunning  = "running"
    ChatRunStatusDone     = "done"
    ChatRunStatusCanceled = "canceled"
    ChatRunStatusFailed   = "failed"

    ChatProposalStatusPending     = "pending"
    ChatProposalStatusConfirmed   = "confirmed"
    ChatProposalStatusExecuting   = "executing"
    ChatProposalStatusExecuted    = "executed"
    ChatProposalStatusFailed      = "failed"
    ChatProposalStatusCanceled    = "canceled"
    ChatProposalStatusExpired     = "expired"
    ChatProposalStatusInvalidated = "invalidated"
    ChatProposalStatusUnknown     = "unknown"
)

var (
    ErrChatRunActive             = errors.New("store: a chat run is already active")
    ErrChatRunNotRunning         = errors.New("store: chat run is not running")
    ErrChatProposalWrongDevice   = errors.New("store: proposal belongs to another login session")
    ErrChatProposalExpired       = errors.New("store: chat proposal expired")
    ErrChatProposalConflict      = errors.New("store: chat proposal is not pending")
)
```

- 实体（`internal/store/chat.go`）：

```go
type ChatSession struct { ID string; UserID int64; Title string; CreatedAt, UpdatedAt time.Time }
type ChatMessage struct { ID int64; SessionID string; Seq int64; Role string; Blocks []byte; Status string; CreatedAt time.Time }
type ChatRun struct {
    ID int64; RunID, SessionID string; UserID, UserMessageID int64
    IdempotencyKey, AuthSessionHash, RetryOfRunID, Status, Model, ErrorCode string
    StartedAt time.Time; FinishedAt *time.Time
}
type ChatRunEvent struct { RunID string; Seq int64; Payload []byte; CreatedAt time.Time }
type ChatProposal struct {
    ID string; UserID int64; SessionID, RunID, AuthSessionHash, ToolName string
    ArgsJSON []byte; ArgsDigest string; SummaryJSON []byte
    Status, IdempotencyKey string; ExpiresAt time.Time
    ResultJSON []byte; CreatedAt time.Time; DecidedAt *time.Time
}
type ChatSessionPage struct { Sessions []ChatSession; NextCursor string }
type ChatMessagePage struct { Messages []ChatMessage; HasMore bool; NextBefore int64 }
```

- Store 方法（全部同时带 `user_id` 条件；跨账号/不存在统一返回 `ErrNotFound`）：

```go
type StartChatRunParams struct {
    UserID int64
    SessionID string   // 空串 = 新建会话
    SessionTitle string // SessionID 为空时使用
    UserMessageID int64 // >0 复用已有 user 消息（重试）；此时忽略 UserBlocks
    UserBlocks []byte
    IdempotencyKey, AuthSessionHash, RetryOfRunID, Model string
    Now time.Time
    StaleAfter time.Duration
}
type StartChatRunResult struct { Session ChatSession; UserMessage ChatMessage; Run ChatRun; Duplicate bool }
func (s *Store) StartChatRun(ctx context.Context, p StartChatRunParams) (StartChatRunResult, error)
func (s *Store) ChatSessionByID(ctx context.Context, userID int64, sessionID string) (ChatSession, error)
func (s *Store) ListChatSessions(ctx context.Context, userID int64, cursor string, limit int) (ChatSessionPage, error)
func (s *Store) RenameChatSession(ctx context.Context, userID int64, sessionID, title string, now time.Time) error
func (s *Store) DeleteChatSession(ctx context.Context, userID int64, sessionID string, now time.Time) error
func (s *Store) ListChatMessages(ctx context.Context, userID int64, sessionID string, beforeSeq int64, limit int) (ChatMessagePage, error)

type FinishChatRunParams struct {
    UserID int64; RunID, Status, ErrorCode string
    AssistantBlocks []byte; AssistantStatus string
    Now time.Time
}
func (s *Store) FinishChatRun(ctx context.Context, p FinishChatRunParams) (ChatMessage, error)
func (s *Store) ChatRunByRunID(ctx context.Context, userID int64, runID string) (ChatRun, error)
func (s *Store) ActiveChatRun(ctx context.Context, userID int64, sessionID string) (ChatRun, error)
func (s *Store) MarkInterruptedChatRuns(ctx context.Context, now time.Time) (int64, error)

func (s *Store) AppendChatRunEvent(ctx context.Context, userID int64, runID string, seq int64, payload []byte, now time.Time) error
func (s *Store) ListChatRunEvents(ctx context.Context, userID int64, runID string, afterSeq int64) ([]ChatRunEvent, error)

type CreateChatProposalParams struct {
    UserID int64; SessionID, RunID, AuthSessionHash, ToolName string
    ArgsJSON []byte; ArgsDigest string; SummaryJSON []byte
    ExpiresAt, Now time.Time
}
func (s *Store) CreateChatProposal(ctx context.Context, p CreateChatProposalParams) (ChatProposal, bool /*reused*/, error)
func (s *Store) ChatProposalByID(ctx context.Context, userID int64, proposalID string) (ChatProposal, error)
func (s *Store) ListChatProposalsByRun(ctx context.Context, userID int64, runID string) ([]ChatProposal, error)
func (s *Store) ConfirmChatProposal(ctx context.Context, userID int64, proposalID, authSessionHash string, now time.Time) (ChatProposal, error)
func (s *Store) CancelChatProposal(ctx context.Context, userID int64, proposalID, authSessionHash string, now time.Time) (ChatProposal, error)
func (s *Store) ExpireChatProposal(ctx context.Context, userID int64, proposalID string, now time.Time) (ChatProposal, error)
func (s *Store) ClaimChatProposal(ctx context.Context, userID int64, proposalID string, now time.Time) (ChatProposal, error)
func (s *Store) FinishChatProposal(ctx context.Context, userID int64, proposalID, status string, resultJSON []byte, now time.Time) error
func (s *Store) InvalidateChatProposals(ctx context.Context, userID int64, runID string, now time.Time) error

func (s *Store) UserWordByID(ctx context.Context, userID, wordID int64) (Word, Notebook, error)
```

- 表结构（逐字追加到 `schema.sql`；`CREATE TABLE IF NOT EXISTS` 每次 `store.Open` 都会执行，旧库自动得到新表）：

```sql
CREATE TABLE IF NOT EXISTS chat_sessions (
  id         TEXT PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title      TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS chat_sessions_user_activity
  ON chat_sessions(user_id, updated_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS chat_messages (
  id          INTEGER PRIMARY KEY,
  session_id  TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
  seq         INTEGER NOT NULL,
  role        TEXT NOT NULL,
  blocks_json TEXT NOT NULL DEFAULT '[]',
  status      TEXT NOT NULL,
  created_at  TEXT NOT NULL,
  UNIQUE (session_id, seq)
);

CREATE TABLE IF NOT EXISTS chat_runs (
  id                INTEGER PRIMARY KEY,
  run_id            TEXT NOT NULL UNIQUE,
  session_id        TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
  user_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_message_id   INTEGER NOT NULL REFERENCES chat_messages(id) ON DELETE CASCADE,
  idempotency_key   TEXT NOT NULL,
  auth_session_hash TEXT NOT NULL,
  retry_of_run_id   TEXT NOT NULL DEFAULT '',
  status            TEXT NOT NULL,
  model             TEXT NOT NULL DEFAULT '',
  error_code        TEXT NOT NULL DEFAULT '',
  started_at        TEXT NOT NULL,
  finished_at       TEXT,
  UNIQUE (session_id, idempotency_key)
);
CREATE UNIQUE INDEX IF NOT EXISTS chat_runs_active
  ON chat_runs(session_id) WHERE status = 'running';
CREATE INDEX IF NOT EXISTS chat_runs_session_started
  ON chat_runs(session_id, started_at DESC);

CREATE TABLE IF NOT EXISTS chat_run_events (
  run_id       TEXT NOT NULL REFERENCES chat_runs(run_id) ON DELETE CASCADE,
  seq          INTEGER NOT NULL,
  payload_json TEXT NOT NULL,
  created_at   TEXT NOT NULL,
  PRIMARY KEY (run_id, seq)
);

CREATE TABLE IF NOT EXISTS chat_proposals (
  id                TEXT PRIMARY KEY,
  user_id           INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  session_id        TEXT NOT NULL REFERENCES chat_sessions(id) ON DELETE CASCADE,
  run_id            TEXT NOT NULL REFERENCES chat_runs(run_id) ON DELETE CASCADE,
  auth_session_hash TEXT NOT NULL,
  tool_name         TEXT NOT NULL,
  args_json         TEXT NOT NULL,
  args_digest       TEXT NOT NULL,
  summary_json      TEXT NOT NULL,
  status            TEXT NOT NULL,
  idempotency_key   TEXT NOT NULL UNIQUE,
  expires_at        TEXT NOT NULL,
  result_json       TEXT NOT NULL DEFAULT '',
  created_at        TEXT NOT NULL,
  decided_at        TEXT
);
CREATE INDEX IF NOT EXISTS chat_proposals_run ON chat_proposals(run_id, created_at);
CREATE INDEX IF NOT EXISTS chat_proposals_session ON chat_proposals(session_id);
```

- [ ] **Step 1: 写 Store 测试**

```go
func TestStartChatRunIsIdempotentAndCreatesSessionOnFirstSend(t *testing.T) {
    st := newTestStore(t)
    ctx := context.Background()
    u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
    if err != nil { t.Fatal(err) }
    chatNow := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
    p := store.StartChatRunParams{UserID: u1.ID, SessionTitle: "apple 怎么用", UserBlocks: []byte(`[{"type":"text","text":"apple 怎么用"}]`),
        IdempotencyKey: "k1", AuthSessionHash: "auth-a", Model: "m", Now: chatNow, StaleAfter: 10 * time.Minute}
    first, err := st.StartChatRun(context.Background(), p)
    if err != nil { t.Fatal(err) }
    again, err := st.StartChatRun(context.Background(), p)
    if err != nil || !again.Duplicate || again.Run.RunID != first.Run.RunID || again.Session.ID != first.Session.ID {
        t.Fatalf("duplicate=%+v err=%v", again, err)
    }
    if first.Session.Title != "apple 怎么用" || first.Run.Status != store.ChatRunStatusRunning { t.Fatalf("%+v", first) }
    page, err := st.ListChatMessages(context.Background(), u1.ID, first.Session.ID, 0, 50)
    if err != nil || len(page.Messages) != 1 || page.Messages[0].Role != store.ChatRoleUser { t.Fatalf("messages=%+v err=%v", page, err) }
}

func TestStartChatRunRejectsActiveAndTakesOverStale(t *testing.T)
// 同一会话第二次不同幂等键 → ErrChatRunActive；
// 把 runs.started_at 设为过去时间后再次 Start，旧 run 变 failed/interrupted，新 run running。

func TestChatDataIsIsolatedPerAccount(t *testing.T)
// 用户 B 调 ChatSessionByID/ListChatMessages/ListChatSessions/Rename/Delete/
// ChatRunByRunID/ListChatRunEvents/ChatProposalByID/Confirm/Cancel/FinishChatRun/AppendChatRunEvent
// 全部返回 ErrNotFound，且 A 的数据未变。

func TestChatPaginationIsStable(t *testing.T)
// 会话：3 个不同 updated_at，limit=2 拿 2 个 + NextCursor，下一页拿剩余 1 个；
// 消息：seq 1..5，limit=2 返回最新两条（升序）与 NextBefore，继续翻到底 has_more=false。

func TestFinishChatRunFinalizesMessageAndInvalidatesProposals(t *testing.T)
// 建 run + pending/confirmed/executing 三个提案；FinishChatRun(done) 后：
// 插入 assistant 消息（seq 紧随 user）状态 done；pending/confirmed→invalidated，executing→unknown；会话 updated_at 更新。

func TestChatProposalTransitionsAreSingleWinner(t *testing.T)
// CreateChatProposal 同 run+tool+digest 第二次复用同一个 proposal；
// 错误 auth hash Confirm → ErrChatProposalWrongDevice 且仍 pending；
// 过期后 Confirm → ErrChatProposalExpired 且状态 expired；
// 正常 Confirm → confirmed；Claim 两次只有第一次成功；
// FinishChatProposal(executed) 后再次 Claim/Confirm 冲突；Cancel 已执行提案冲突。

func TestMarkInterruptedChatRunsAndDeleteCascade(t *testing.T)
// MarkInterruptedChatRuns 将 running→failed/interrupted、executing→unknown、pending→invalidated；
// DeleteChatSession 移除会话及其消息/运行/事件/提案；UserWordByID 对外账号/不存在返回 ErrNotFound。
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/store -run 'TestStartChatRun|TestChatDataIsIsolated|TestChatPagination|TestFinishChatRun|TestChatProposal|TestMarkInterruptedChatRuns' -v`
Expected: FAIL（类型/方法不存在）。

- [ ] **Step 3: 实现 `chat.go`**

关键事务语义（实现者按此写，不能简化）：

- `StartChatRun`：单事务内：新建会话（`newChatID()` 生成 32 位 hex 会话 ID）或按 `id+user_id` 读取；先查 `(session_id, idempotency_key)` 命中即返回 `Duplicate:true`（不插入新消息/运行）；`UserMessageID==0` 时取 `COALESCE(MAX(seq),0)+1` 插入 user 消息并更新 `sessions.updated_at`；否则校验该消息属于当前会话且 `role='user'`（否则 `ErrNotFound`），更新会话活动时间；查该会话 `status='running'` 的 run：若存在且 `started_at > now-staleAfter` 返回 `ErrChatRunActive`，否则将其标为 `failed/interrupted` 并把其 `pending/confirmed→invalidated`、`executing→unknown`；最后插入 running run（`run_id` 新随机 32 hex；`retry_of_run_id` 可空串；唯一索引冲突映射为 `ErrChatRunActive`）。所有 `tx` 操作；事务内不调用 `s.db.*`。
- `FinishChatRun`：单事务内：`UPDATE chat_runs SET status=?, error_code=?, finished_at=? WHERE run_id=? AND user_id=? AND status='running'`，RowsAffected==0 返回 `ErrChatRunNotRunning`；将该 run 的 `pending/confirmed` 提案→`invalidated`、`executing`→`unknown`；取 assistant 下一个 seq 插入 `chat_messages`（`AssistantBlocks` 原样、`AssistantStatus`）；更新 `sessions.updated_at=now`；返回插入的消息。
- `ListChatMessages`：先校验会话归属；`beforeSeq>0` 时取 `seq < beforeSeq`，按 `seq DESC LIMIT limit+1` 取，多取一条则 `HasMore=true` 并丢弃多出的；结果反转为 `seq ASC`；`NextBefore` = 返回消息中最小的 seq（无消息为 0）。limit<=0 默认 50，>100 截断 100。
- `ListChatSessions`：`ORDER BY updated_at DESC, id DESC`；cursor 为不透明值（例如 base64url(`updated_at + "|" + id`)）；用 `(updated_at, id) < (cursor 时间, cursor id)` 取下一页 `limit+1`；`NextCursor` 为最后一条的编码，没有更多时为空；limit<=0 默认 30，>100 截断 100。cursor 非法返回 `ErrNotFound` 或忽略？统一：非法/属于他人的 cursor 按第一页处理（不泄露 ID），只对 `user_id` 自身数据分页。
- `CreateChatProposal`：事务内校验 run 属于 user 且 `session_id` 匹配；查同 run 同 `tool_name` 同 `args_digest` 且状态在 `pending, confirmed, executing, executed` 的提案，存在则返回 `(existing, true, nil)`（不插入新行）；否则生成 32 hex 提案 ID，`idempotency_key` 同提案 ID，插入 `pending`；不写任何业务表。
- `ConfirmChatProposal`：事务内读取 `WHERE id=? AND user_id=?`；`AuthSessionHash` 不匹配返回 `ErrChatProposalWrongDevice`；状态非 `pending` 返回 `ErrChatProposalConflict`；`expires_at <= now` 时更新 `status='expired', decided_at=now` 并返回 `ErrChatProposalExpired`；否则条件更新 `status='confirmed', decided_at=now WHERE id=? AND status='pending'`，冲突则 `ErrChatProposalConflict`。
- `CancelChatProposal`：同样校验归属与 auth hash；仅 `pending` 可转 `canceled`，否则 `ErrChatProposalConflict`（过期也先转 expired 再报 expired）。
- `ExpireChatProposal`：仅 `pending` 转 `expired`，否则 `ErrChatProposalConflict`。
- `ClaimChatProposal`：`confirmed→executing` 条件更新（`WHERE id=? AND user_id=? AND status='confirmed'`），否则 `ErrChatProposalConflict`。
- `FinishChatProposal`：`executing→status`（只允许 `executed` 或 `failed`），写入 `result_json`，否则 `ErrChatProposalConflict`。
- `InvalidateChatProposals`：该 run 的 `pending/confirmed→invalidated`、`executing→unknown`。
- `MarkInterruptedChatRuns`：全局事务：所有 `running` run→`failed/interrupted`、`finished_at=now`；其提案 `pending/confirmed→invalidated`、`executing→unknown`；返回 run 数。
- `DeleteChatSession`：事务内校验归属；先把该会话所有 run 中 `pending/confirmed/executing` 的提案按规则标掉（随后级联删除）；再 `DELETE FROM chat_sessions WHERE id=? AND user_id=?`（消息/运行/事件/提案 `ON DELETE CASCADE`）。
- `AppendChatRunEvent`/`ListChatRunEvents`：先按 `chat_runs.user_id` 校验归属；`List` 返回 `seq > afterSeq` 升序。
- `UserWordByID`：`SELECT w..., n... FROM words w JOIN notebooks n ON n.id=w.notebook_id WHERE w.id=? AND n.user_id=?`，无行 `ErrNotFound`。

- [ ] **Step 4: 运行 Store 全部测试并提交**

Run: `gofmt -w internal/store && go test ./internal/store && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: persist chat sessions, messages, runs, events, and proposals"
```

---

### Task 9: 聊天运行基础、提示词与只读服务

**Files:**
- Create: `internal/chat/errors.go`、`internal/chat/prompt.go`、`internal/chat/events.go`、`internal/chat/stream.go`、`internal/chat/service.go`、`internal/chat/run.go`
- Create: `internal/chat/prompt_test.go`、`internal/chat/service_test.go`
- Modify: `internal/store/words.go`（仅当 Task 8 未加 `UserWordByID` 时补；接口以 Task 8 为准）
- Modify: `internal/toolregistry/registry.go`（若 Task 6 未导出 `ToolsByAccess`，用 `All()` 过滤即可，无需改）

**Interfaces:**
- Produces（`internal/chat`）：

```go
type Agent interface {
    Run(ctx context.Context, req agentruntime.RunRequest) iter.Seq2[agentruntime.Event, error]
} // *agentruntime.Engine 实现

type Options struct {
    Store *store.Store
    Agent Agent         // nil = AI 未配置
    Topics TopicChecker // nil 时本任务暂不检查；Task 12 接线
    Tools *toolregistry.Set
    Recall *recall.Manager // 可空；web.New 通过 AttachRecall 注入共享实例
    Location *time.Location
    Now func() time.Time
    Model string
    Timeout time.Duration        // <=0 默认 10m
    RunStaleAfter time.Duration  // <=0 默认 max(15m, Timeout+5m)
    ProposalTTL time.Duration    // <=0 默认 10m
    MaxModelCalls int            // <=0 默认 32
}
func New(opts Options) *Service
func (s *Service) AttachRecall(m *recall.Manager)
func (s *Service) Enabled() bool // s.agent != nil

type ContextRef struct { Kind string `json:"kind"`; ID int64 `json:"id"` } // kind: "notebook" | "word"
type SendParams struct {
    UserID int64
    AuthSessionHash, SessionID, Text string
    Context *ContextRef
    IdempotencyKey string
}
type SendResult struct { SessionID, Title, RunID, EventsURL string; Reused bool }
type RetryParams struct { UserID int64; AuthSessionHash, SessionID, RunID, IdempotencyKey string }

type SessionView struct {
    Session store.ChatSession
    Messages store.ChatMessagePage
    ActiveRun *RunRef
    AIEnabled bool
}
type RunRef struct { RunID string; StartedAt time.Time; EventsURL string }

func (s *Service) Send(ctx context.Context, p SendParams) (SendResult, error)
func (s *Service) Retry(ctx context.Context, p RetryParams) (SendResult, error)
func (s *Service) Subscribe(ctx context.Context, userID int64, sessionID, runID string, after int64) ([]Event, <-chan Event, func(), error)
func (s *Service) Cancel(ctx context.Context, userID int64, sessionID, runID string) error
func (s *Service) Sessions(ctx context.Context, userID int64, cursor string, limit int) (store.ChatSessionPage, error)
func (s *Service) SessionView(ctx context.Context, userID int64, sessionID string, limit int) (SessionView, error)
func (s *Service) Messages(ctx context.Context, userID int64, sessionID string, beforeSeq int64, limit int) (store.ChatMessagePage, error)
func (s *Service) RenameSession(ctx context.Context, userID int64, sessionID, title string) error
func (s *Service) DeleteSession(ctx context.Context, userID int64, sessionID string) error
func (s *Service) Run(ctx context.Context, userID int64, sessionID, runID string) (store.ChatRun, error)
func (s *Service) RunStaleAfter() time.Duration
func (s *Service) phaseFor(ctx context.Context, userID int64) Phase // Task 13 完整实现；本任务先返回零值
```

- Produces（错误，`errors.go`）：

```go
var (
    ErrAIDisabled      = errors.New("chat: AI is not configured")
    ErrBusy            = errors.New("chat: session already has an active run")
    ErrInvalidInput    = errors.New("chat: invalid input")
    ErrInvalidContext  = errors.New("chat: invalid context")
    ErrWriteResultUnknown = errors.New("chat: previous write result is unknown") // Task 11 使用
)
```

- Produces（事件与内容块，`events.go`）：

```go
const (
    EventTextDelta  = "text_delta"
    EventToolStatus = "tool_status"
    EventProposal   = "proposal"
    EventDone       = "done"
    EventCanceled   = "canceled"
    EventError      = "error"
)

type Event struct {
    Seq            int64  `json:"seq"`
    Type           string `json:"type"`
    Time           string `json:"time"`
    Text           string `json:"text,omitempty"`
    Tool           string `json:"tool,omitempty"`
    Label          string `json:"label,omitempty"`
    State          string `json:"state,omitempty"` // running | done | failed
    OK             *bool  `json:"ok,omitempty"`
    ProposalID     string `json:"proposal_id,omitempty"`
    Subject        string `json:"subject,omitempty"`
    Change         string `json:"change,omitempty"`
    Impact         int    `json:"impact,omitempty"`
    ProposalStatus string `json:"proposal_status,omitempty"`
    Result         string `json:"result,omitempty"`
    ExpiresAt      string `json:"expires_at,omitempty"`
    MessageID      int64  `json:"message_id,omitempty"`
    Code           string `json:"code,omitempty"`
    Message        string `json:"message,omitempty"`
    Retryable      bool   `json:"retryable,omitempty"`
}

type Block struct {
    Type       string `json:"type"` // text | tool | proposal | context
    Text       string `json:"text,omitempty"`
    Label      string `json:"label,omitempty"`
    OK         *bool  `json:"ok,omitempty"`
    ProposalID string `json:"proposal_id,omitempty"`
    Tool       string `json:"tool,omitempty"`
    Subject    string `json:"subject,omitempty"`
    Change     string `json:"change,omitempty"`
    Impact     int    `json:"impact,omitempty"`
    Status     string `json:"status,omitempty"`
    Result     string `json:"result,omitempty"`
    Kind       string `json:"kind,omitempty"`
    ID         int64  `json:"id,omitempty"`
}
```

- Produces（提示词，`prompt.go`）：

```go
type Phase struct {
    RecallUnrevealed bool
    NotebookName     string
    Word             *RecallWord // Translation 仅服务端使用
}
type RecallWord struct { NotebookID, WordID int64; Word, Translation string }

type PromptParams struct {
    Phase       Phase
    Context     *ResolvedContext // nil 可空
    ClarifyOnly bool             // 意图不清：只问一个澄清问题并禁用工具
    History     []agentruntime.Message
    UserText    string
}
type ResolvedContext struct { Kind, Label string; ID int64; NotebookID int64 }

func SystemInstruction(p PromptParams) string
func UserPrompt(p PromptParams) string
```

  提示词必须包含（测试用 `strings.Contains` 钉住）：面向 8–12 岁、简短鼓励性中文 + 英文例句、每次最多引导一个练习问题、不羞辱不过度奖励、只聊英语学习（单词/音标/释义/例句/语法/翻译/发音/阅读/写作/情景练习、生词本/分组/单词/学习记录查询整理、英语练习追问）、写操作必须等工具返回成功后才能说成功、用户取消或拒绝时不得声称成功；`Phase.RecallUnrevealed` 时额外包含「不能调用任何工具」「不能说出这个词的中文意思、释义或答案」「只能根据页面上已经可见的英文单词和生词本给提示」，并且当 `Phase.Word != nil` 时 `SystemInstruction`/`UserPrompt` 输出中不得出现 `Word.Translation` 的任何一行，只出现英文单词与生词本名。

- Consumes：`agentruntime.NewCallBudget`、`store.StartChatRun` 等 Task 8 方法、`toolregistry.Set`、`recall.Manager`（Task 13 前可先不调用）。

- [ ] **Step 1: 写提示词与只读服务测试**

`prompt_test.go`：断言上述规则短语；`RecallUnrevealed` 且 `Word{Word:"apple", Translation:"苹果\n一种水果"}` 时，`SystemInstruction` 与 `UserPrompt` 不含 `"苹果"`/`"一种水果"`，含 `"apple"`；`Context` notebook/word 只包含标签与 ID/英文词，不含任何释义。

`service_test.go` 使用脚本化 fake agent（实现 `Agent`；记录 `req`，按脚本 yield `agentruntime.Event` 或调用 `req.Tools`）：

```go
type scriptedAgent struct {
    mu sync.Mutex
    reqs []agentruntime.RunRequest
    run func(ctx context.Context, req agentruntime.RunRequest, yield func(agentruntime.Event, error) bool) error
}
func (a *scriptedAgent) Run(ctx context.Context, req agentruntime.RunRequest) iter.Seq2[agentruntime.Event, error] {
    // 追加 req 副本，调用 a.run；若 run 为 nil 则 yield text_delta "好的" 后返回 nil
}
```

必须覆盖：

- `TestSendCreatesSessionAndStreamsReadOnlyTool`：fake agent 调用 `req.Tools` 中 `list_words`（参数取默认生词本 ID），再输出文本；断言：发送前无 session；发送后标题取首问（超过 20 字截断加 `…`）、run 为 running；SSE 订阅事件依次含 `tool_status`（Label「正在查看单词」/「已查看单词」，不含 `notebook_id` 或原始 JSON）、`text_delta`、`done`；结束后 assistant 消息 blocks 含 tool 与 text；`store.MCPTokenByUser` 返回 `ErrNotFound`（聊天不建 MCP 令牌）。
- `TestSendIdempotentAndBusy`：同幂等键二次 Send 返回同一 RunID、`Reused=true`、消息只有一条；不同幂等键在运行中返回 `ErrBusy`。
- `TestSendAIDisabledDoesNotCreateSession`：`Agent=nil` 时 Send 返回 `ErrAIDisabled` 且 `ListChatSessions` 为空；历史会话仍可 `Sessions`/`SessionView`/`Messages`/`RenameSession`/`DeleteSession`。
- `TestSendValidatesAndResolvesContext`：空文本/超 2000 字 → `ErrInvalidInput`；不存在的 notebook/word 或他人资源 → `ErrInvalidContext`；合法 notebook 上下文写入 user 消息 `context` block（仅 kind/id/label）且系统指令含 `notebook_id` 与该标签；`word` 上下文只含英文单词标签，不含释义。
- `TestSessionLifecyclePaginationAndIsolation`：两账号；A 建会话/消息，B 的 `SessionView`/`Messages`/`RenameSession`/`DeleteSession`/`Retry`/`Subscribe`/`Cancel` 全部 `store.ErrNotFound`；A 的列表按最近活动排序与游标翻页稳定；改名 1–40 字校验；删除后级联清空。
- `TestCancelStopsRunAndKeepsPartial`：fake agent 输出一段文本后阻塞等待 `ctx.Done()`；Cancel 后 run 状态 canceled、事件 `canceled`、assistant 消息状态 canceled 且保留已输出文本；之后 Cancel 再调用返回错误。
- `TestRetryReusesUserMessageAndHistory`：fake agent 第一次返回 error（run failed，assistant 消息 error）；Retry 创建新 run（`RetryOfRunID` 指向旧 run、无新 user 消息、新 run 的 `req.History` 只含该 user 消息之前的历史、`req.Prompt` 为原消息文本）；重复 Retry 同幂等键返回同一 run；旧 run 仍为 failed。
- `TestDeleteActiveSessionStopsAndLeavesNoMessages`：fake agent 阻塞；DeleteSession 取消并等待 run 退出后删除；之后无 assistant 消息、无事件可查、无迟到写入。
- `TestSubscribeReplaysFromPersistedEventsAndChecksOwnership`：完成后 Subscribe(after=1) 从 DB 补发剩余事件；`after` 为末事件序号时返回空；跨账号/跨会话 runID 返回 `ErrNotFound`。
- `TestMessageBlocksAndEventsNeverContainRawToolPayload`：断言事件 JSON 与 assistant blocks 不含 `notebook_id`、`"logs"` 等工具参数/返回字段。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/chat -run 'Test' -v`
Expected: FAIL（包不存在）。

- [ ] **Step 3: 实现提示词、流与运行编排**

- `prompt.go`：按上述契约生成 `SystemInstruction`/`UserPrompt`。`UserPrompt` 在 `ClarifyOnly` 时加澄清指令；混合请求的 `LearningPart` 作为 `UserText` 即可。`Phase.RecallUnrevealed` 的上下文只拼英文单词/生词本名。
- `stream.go`：实现 `Hub`，行为参考 `internal/report/hub.go`（`Create(runID)`；`Publish(runID string, ev Event)` 使用调用方已赋的 `Seq` 保留并广播给订阅者，缓冲 256，慢订阅者断开；`Subscribe(runID, after)` 在同一把锁内取 replay 并注册；`Close(remove)` 关闭所有订阅 channel）。额外在 `Publish` 时保留 `seq` 不重新编号。
- `run.go`：`activeRun` 结构：

```go
type activeRun struct {
    userID int64
    sessionID, runID string
    sessionTitle string
    authSessionHash string
    userMessageID int64
    cancel context.CancelFunc
    done chan struct{}
    mu sync.Mutex
    seq int64
    emitErr error
    failCode, failMessage string
    failRetryable bool
    proposalWaiters map[string]chan proposalDecision // Task 11 使用，本任务初始化
}
func (r *activeRun) emit(ctx context.Context, ev Event)
```

  `emit`：加锁取下一个 seq、赋 UTC RFC3339 `Time`、marshal、`store.AppendChatRunEvent` 持久化、`hub.Publish` 广播；DB 写失败记 `emitErr` 并取消 run；不直接写原始参数。`Service.runs map[string]*activeRun` 由 `Service.mu sync.Mutex` 保护，`Send` 登记、`execute` 退出时删除、`Subscribe`/`Cancel`/`DeleteSession` 查询都要加锁。
- `service.go`：
  - `New` 填默认值（`Timeout=10m`、`RunStaleAfter=max(15m, Timeout+5m)`、`ProposalTTL=10m`、`MaxModelCalls=32`；`loc` 默认 `time.Local`，`now` 默认 `time.Now`）。
  - `Send`：`Agent==nil` → `ErrAIDisabled`；trim 文本，空或 >2000 rune → `ErrInvalidInput`；`IdempotencyKey` 为空 → `ErrInvalidInput`；若 `SessionID!=""` 先 `ChatSessionByID` 校验归属（`ErrNotFound` 原样）；再校验 context（notebook: `NotebookByID`；word: `UserWordByID`；非法返回 `ErrInvalidContext`；Task 13 起回忆未揭示时拒绝 word 上下文）；`sessionTitle(text)` 取首行/合并空白后最多 20 rune，超出加 `…`；user blocks = `[{"type":"text","text":...}]` + 可选 `{"type":"context","kind":...,"id":...,"label":...}`；调用 `store.StartChatRun`；`Duplicate` 时返回已有 run 的 `SendResult{..., Reused:true}`（不启动新 goroutine）；否则创建 `activeRun`、`hub.Create(runID)`、登记到 `s.runs`、`context.WithTimeout(context.WithoutCancel(ctx), s.timeout)` 派生 `runCtx`，启动 `go s.execute(runCtx, ar)`；返回 `SendResult{EventsURL: "/api/chat/sessions/"+sid+"/runs/"+rid+"/events"}`。
  - `execute`：`defer` 从 `s.runs` 删除、`hub.Close(runID)`、关闭 `done`；读取 run/session/最新 user 消息（`ChatRunByRunID` + 历史：取该 user 消息 seq 之前的最新 40 条终态消息，按角色与 text block 转成 `agentruntime.Message`）；`phase := s.phaseFor(runCtx, userID)`（本任务零值）；`budget := agentruntime.NewCallBudget(s.maxModelCalls)`；构建工具列表：当 `phase.RecallUnrevealed` 时为空，否则只取 `Access==AccessRead` 的工具（本任务；Task 11 加入写工具）；每个工具的 `agentruntime.ToolSpec` 填 `Name`、`Description`、`InputSchema: t.InputSchema` 与 `Invoke` 包装：先把 `args` marshal 成 JSON，`tool.Decode`，`tool.ProgressLabel` emit `tool_status running`，调用 `tool.Invoke`，成功 emit `tool_status done`（`Label=tool.ResultLabel(out)`，`OK=true`），失败 emit `tool_status failed` 并返回中文错误给模型（`agentruntime` 将工具错误作为模型可读结果，不终止 run）；不输出参数/返回 JSON。调用 `s.agent.Run(runCtx, agentruntime.RunRequest{UserID: strconv.FormatInt(userID,10), SessionID: "chat-"+run.RunID, Instruction: SystemInstruction(p), History: hist, Prompt: UserPrompt(p), Tools: toolSpecs, MaxLLMCalls: s.maxModelCalls, Budget: budget})`；遍历事件：`EventTextDelta` 直接 emit `text_delta`（Task 12 加入输出门禁）、忽略其他（工具状态已由闭包发出，或把 EventToolCall/Result 仅用于内部不转发）；根据 run 结束原因与 `ar.failCode`/`ctx.Err()`/`errors.Is(err, agentruntime.ErrBudgetExceeded)` 决定终态：
    - 已取消（`Cancel` 标记或 `ctx.Err()==context.Canceled` 且不是超时）→ run `canceled`，emit `canceled`，assistant status canceled；
    - 超时 → run `failed` code `timeout`，错误文案「回答超时了，请重试。」retryable true；
    - `ErrBudgetExceeded` → code `agent_budget_exceeded`，「这次回答步骤太多了，请换个简短的问题再试试。」retryable true；
    - 其他错误 → code `model_error`，「AI 暂时没有响应，请稍后重试。」retryable true；
    - 正常 → run `done`，emit `done`（携带 `MessageID`）；
    用后台 context（`context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)`）调用 `store.FinishChatRun` 落终态与 assistant blocks（blocks 由累计的 text、tool、proposal 状态组装），再 emit 终态并持久化；`done` 先落库再 emit（`MessageID` 来自 Finish），若 Finish 失败按失败处理并尽量 emit error。
  - `Subscribe`：校验 run 归属且 `run.SessionID == sessionID`；若 `s.runs[runID]` 存在 → `hub.Subscribe(runID, after)` 返回 replay+channel（channel 可能 nil 如果已 close）；否则 `store.ListChatRunEvents(userID, runID, after)` 反序列化为 `[]Event`，返回 `(events, nil, func(){}, nil)`。
  - `Cancel`：校验 run 归属与所属 session；查 activeRun，若存在调用 `cancel()` 返回 nil；否则查 DB run 状态，非 running 返回 `store.ErrChatRunNotRunning`，running 但无 active（异常残留）返回 `store.ErrChatRunNotRunning`。
  - `Retry`：校验会话与旧 run 归属、`oldRun.SessionID == sessionID`；旧 run 必须为 `failed` 或 `canceled`（否则 `ErrInvalidInput` 或 `store.ErrChatRunNotRunning`）；收集 old run 的 proposals（Task 11 补充 unknown/executed 处理；本任务若发现 pending/confirmed 调 `InvalidateChatProposals`）；调用 `store.StartChatRun` 复用 `oldRun.UserMessageID`、`RetryOfRunID: oldRun.RunID`、新幂等键；其余同 Send 启动 run；返回 `SendResult`；`Duplicate` 返回已有 run。`RenameSession` 校验 1–40 rune；`DeleteSession` 校验归属，若 active run 存在则调用 Cancel 并 select `done` 等待最多 5 秒（超时返回 `ErrBusy`），然后 `store.DeleteChatSession`；`SessionView` 取 session、最新一页消息（limit=50）、若 active run 在 `s.runs` 中则返回 `ActiveRun` 与 URL；`Messages` 先校验会话归属后 `store.ListChatMessages`；`Run` 校验 run 归属与 session 匹配。

- [ ] **Step 4: 运行测试并提交**

Run: `gofmt -w internal/chat && go test ./internal/chat ./internal/store && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: add chat run orchestration with persistent sessions and read-only tools"
```

---

### Task 10: 聊天 HTTP 与 SSE 接口

**Files:**
- Modify: `internal/web/server.go`（`Options` 增加 `Chat *chat.Service`、`Tools *toolregistry.Set`；`Server.chat`；`New` 中 `s.chat = opts.Chat`，非空时调用 `opts.Chat.AttachRecall(s.recall)`；注册路由）；`internal/web/middleware.go`（未登录 `/api/` 返回 401 JSON）
- Create: `internal/web/chat_handlers.go`
- Test: `internal/web/chat_handlers_test.go`

**Interfaces:**
- 路由（全部仅登录后可用，写方法自动经过 CSRF 中间件）：

```
GET  /api/chat/sessions
POST /api/chat/messages
GET  /api/chat/sessions/{session_id}
GET  /api/chat/sessions/{session_id}/messages
POST /api/chat/sessions/{session_id}/rename
POST /api/chat/sessions/{session_id}/delete
POST /api/chat/sessions/{session_id}/runs/{run_id}/retry
GET  /api/chat/sessions/{session_id}/runs/{run_id}/events
POST /api/chat/sessions/{session_id}/runs/{run_id}/cancel
```

（提案确认/取消两条路由在 Task 11 增加。）

- `middleware.go`：`sessionMiddleware` 中未登录分支增加：路径前缀 `/api/` 时写 `401` + JSON `{"status":"unauthenticated","message":"请先登录。"}`（`Content-Type: application/json; charset=utf-8`），不重定向；其余路径保持原行为。
- JSON 响应（`chat_handlers.go`）：
  - `writeChatJSON(w, status, payload)`：`Content-Type: application/json; charset=utf-8`、`Cache-Control: no-store`、`json.NewEncoder`。
  - `POST /api/chat/messages` 请求 `{session_id?, text, context?:{kind,id}, idempotency_key}`；成功 `202`（`Reused` 时为 `200`）`{session_id,title,run_id,events_url,reused}`；错误映射：`chat.ErrAIDisabled`→503 `{status:"disabled",message:"需要在设置中配置 AI 才能使用 AI 助理。"}`；`chat.ErrBusy`→409 `{status:"busy",message:"正在回复上一条消息，请稍候。"}`；`chat.ErrInvalidInput`→400 `{status:"invalid",message: err.Error()}`（服务层文案用中文，如「请输入问题。」「问题太长了，请缩短一些。」「对话内容格式不对。」）；`chat.ErrInvalidContext`→400 `{status:"invalid_context",message:"页面上下文已失效，请刷新后再试。"}`；`store.ErrNotFound`→404 `{status:"not_found",message:"对话不存在。"}`；`s.chat == nil`→503 `{status:"disabled",message:"AI 助理未启用。"}`。
  - `GET /api/chat/sessions`：`cursor`、`limit`（默认 30，上限 100）→ `{sessions:[{id,title,created_at,updated_at}], next_cursor}`。
  - `GET /api/chat/sessions/{session_id}`：`{session:{...}, messages:[...], has_more, next_before, active_run?:{run_id,events_url,started_at}, ai_enabled}`；消息返回 `{id,seq,role,blocks,status,created_at}`，`blocks` 原样 JSON 数组。
  - `GET /api/chat/sessions/{session_id}/messages?before=&limit=`：`{messages:[...], has_more, next_before}`。
  - `POST .../rename` 请求 `{title}` → `200 {session:{...}}`；`POST .../delete` → `204`（`chat.ErrBusy`→409 `{status:"busy",message:"正在停止，请稍后再删除。"}`）。
  - `POST .../runs/{run_id}/retry` 请求 `{idempotency_key}` → `202`（`Reused` 200）`{run_id,events_url,reused}`；`chat.ErrWriteResultUnknown`→409 `{status:"write_result_unknown",message:"上一次的操作结果还不确定，暂时不能重试。请刷新确认后再试。"}`；其他同上；run 不属于 session → 404。
  - `GET .../events`：先校验 session/run 归属（`s.chat.Subscribe(ctx, userID, sessionID, runID, after)`），`after` 取 `?after=` 或 `Last-Event-ID`；404 不区分跨账号/不存在。响应 `Content-Type: text/event-stream; charset=utf-8`、`Cache-Control: no-store`、`X-Accel-Buffering: no`；每条 `id: <seq>\ndata: <json>\n\n` 并 Flush；心跳 `: ping\n\n`（复用 `s.heartbeatInterval`）；终态 `done`/`canceled`/`error` 后关闭响应；DB 回放（channel 为 nil）写完即关。
  - `POST .../cancel` → `204`；`store.ErrChatRunNotRunning`→409 `{status:"not_running",message:"这条回复已经结束了。"}`；404 同前。
  - 请求体 JSON 大小上限 `http.MaxBytesReader` 1 MiB；非法 JSON → 400 `{status:"invalid",message:"请求格式不对。"}`。

- [ ] **Step 1: 写 Web 测试**

```go
func TestChatSendStreamsAndPersists(t *testing.T) {
    tc := newChatTestClient(t, newScriptedAgent("好的，apple 是苹果。"))
    resp := tc.postChatJSON("/api/chat/messages", map[string]any{
        "text": "apple 是什么意思", "idempotency_key": "k1",
    })
    if resp.Code != http.StatusAccepted { t.Fatalf("code=%d body=%s", resp.Code, resp.Body) }
    var sent struct { SessionID, RunID, EventsURL string }
    // json.Unmarshal(resp.Body.Bytes(), &sent)
    stream := tc.get(sent.EventsURL)
    if stream.Code != http.StatusOK || !strings.Contains(stream.Header().Get("Content-Type"), "text/event-stream") {
        t.Fatalf("stream code=%d", stream.Code)
    }
    body := stream.Body.String()
    if !strings.Contains(body, `"type":"text_delta"`) || !strings.Contains(body, `"text":"好的，apple 是苹果。"`) ||
        !strings.Contains(body, `"type":"done"`) { t.Fatalf("stream=%s", body) }
    view := tc.get("/api/chat/sessions/"+sent.SessionID).Body.String()
    if !strings.Contains(view, "apple 是什么意思") || !strings.Contains(view, "apple 是苹果") { t.Fatalf("view=%s", view) }
}
```

其余必需测试：

- `TestChatAPIRequiresLoginAndCSRF`：无 cookie `GET /api/chat/sessions` → 401 JSON；登录后不带 `X-CSRF-Token` POST `/api/chat/messages` → 403；带 token 通过。
- `TestChatSendIdempotentAndBusy`：同幂等键两次 → 同一 run、200 第二次；并行第二不同幂等键 → 409 busy。
- `TestChatAIDisabledStillListsAndDeletesHistory`：用 fake agent 先建历史，再换 `Agent=nil` 的 Service 指向同一 store（或直接用同一 server 重建）→ `POST /api/chat/messages` 503 文案「需要在设置中配置 AI 才能使用 AI 助理。」且会话数不变；`GET /api/chat/sessions`、`GET /session`、`POST /delete` 正常。
- `TestChatCrossDeviceSameAccount`：同账号第二次登录得新 cookie/csrf 的 client；能看到 A 的会话与消息、在同一会话发新消息；两账号隔离测试：B 对 A 的 session/messages/rename/delete/retry/events/cancel 全部 404，B 的列表为空。
- `TestChatSSEReplayAfterAndOwnership`：fake agent 输出多段事件后完成；完成后用 `?after=1` 重放只剩后续事件；`Last-Event-ID: 2` 等价；跨账号/错误 session 的 run URL → 404；会话删除后 events → 404。
- `TestChatCancelAndRetryEndpoints`：阻塞 agent，POST cancel → 204，SSE 收到 `canceled`；对失败 run POST retry → 202 新 run，user 消息数不变；重复幂等键返回同一 run。
- `TestChatRenameDeleteValidation`：改名空白/超过 40 rune → 400；删除当前会话后 GET session → 404。
- `TestChatSSEHeartbeat`：把 `tc.srv.heartbeatInterval = 5 * time.Millisecond`，阻塞 agent，读流在 100ms 内看到 `: ping`。
- `TestChatNilServiceReturns503`：不配置 `Options.Chat` 时 `/api/chat/sessions` → 503 JSON。

测试 helper：`newChatTestClient(t, agent)` 在 `newAuthedTestClientWithOptions` 的 mutate 中用 `opts.Store`、`time.UTC`、`opts.Now` 构建 `chat.New(chat.Options{Store: opts.Store, Agent: agent, Tools: toolregistry.New(toolregistry.Config{Store: opts.Store, Location: time.UTC, Now: opts.Now}), Location: time.UTC, Now: opts.Now, Model: "test"})` 并赋给 `opts.Chat`；`newScriptedAgent(text)` 构造一个立即 yield `text_delta(text)` 与 `done`（由 service 收尾）的 `scriptedAgent`；`postChatJSON` 设置 `Content-Type: application/json` 与 `X-CSRF-Token`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/web -run 'TestChat' -v`
Expected: FAIL（路由/字段不存在）。

- [ ] **Step 3: 实现 handlers 与路由**

按接口块实现 `chat_handlers.go`、`server.go` 路由与字段、`middleware.go` API 401 分支。所有 handler 用 `currentUser(r)`；认证会话标识用 `currentSession(r).TokenHash`（`/api/chat/messages` 与 retry 传给 service 作为 `AuthSessionHash`）。SSE handler 参考 `handleReportRunEvents` 的写法，但事件 JSON 直接来自 `chat.Event`，并注意在重放列表里遇到终态事件立即返回。

- [ ] **Step 4: 运行测试并提交**

Run: `gofmt -w internal/web && go test ./internal/web && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: expose chat JSON and SSE API"
```

---

### Task 11: 写操作确认流程

**Files:**
- Modify: `internal/chat/service.go`、`internal/chat/run.go`、`internal/chat/errors.go`
- Create: `internal/chat/proposal.go`
- Modify: `internal/web/chat_handlers.go`（增加提案确认/取消 handler）、`internal/web/server.go`（两条路由）
- Test: `internal/chat/proposal_test.go`、`internal/web/chat_handlers_test.go`（追加）

**Interfaces:**
- Store 方法沿用 Task 8：`CreateChatProposal`、`ConfirmChatProposal`、`CancelChatProposal`、`ExpireChatProposal`、`ClaimChatProposal`、`FinishChatProposal`、`InvalidateChatProposals`、`ListChatProposalsByRun`。
- Service 新方法：

```go
type ProposalResult struct {
    ProposalID, Status, Subject, Change string
    Impact int
    Result string
}
func (s *Service) ConfirmProposal(ctx context.Context, userID int64, authSessionHash, proposalID string) (ProposalResult, error)
func (s *Service) CancelProposal(ctx context.Context, userID int64, authSessionHash, proposalID string) (ProposalResult, error)
func (s *Service) Proposal(ctx context.Context, userID int64, proposalID string) (store.ChatProposal, error)
```

  错误映射：`store.ErrNotFound`（不存在或跨账号）；`store.ErrChatProposalWrongDevice`→web 403 `{status:"wrong_device",message:"请在发起这次对话的设备上确认操作。"}`；`store.ErrChatProposalExpired`→409 `{status:"expired",message:"这个操作已经过期，请重新发起。"}`；`store.ErrChatProposalConflict`→409 `{status:"conflict",message:"这个操作已经处理过了。"}`。成功响应 `200 {proposal_id,status,subject,change,impact,result}`。

- Web 路由：

```
POST /api/chat/proposals/{proposal_id}/confirm
POST /api/chat/proposals/{proposal_id}/cancel
```

- 写工具进入聊天工具列表：`execute` 中当 `!phase.RecallUnrevealed` 时注册全部 14 个工具（Task 9 已写读工具包装；本任务为 `AccessWrite` 走确认闭包）。
- 事件：提案待确认 emit `proposal`（`ProposalID, Tool, Subject, Change, Impact, ProposalStatus:"pending", ExpiresAt`）；状态变化 emit `proposal`（`ProposalID, ProposalStatus` + 可选 `Result`）；完成时 assistant blocks 含 `{type:"proposal", proposal_id, tool, subject, change, impact, status, result}`。
- 重试安全：`execute` 启动时若 `run.RetryOfRunID != ""`，沿 `RetryOfRunID` 链收集祖先 run 的提案：`executing`/`unknown` → 不该到这里（Retry 已拒绝），但若出现按 `ErrWriteResultUnknown` 拒绝运行；`executed` → 建立 `map[string]store.ChatProposal`（key = `toolName + "\x00" + argsDigest`）供写工具闭包直接复用结果。`Retry` 在创建新 run 前遍历祖先链提案：发现 `executing` 或 `unknown` 返回 `ErrWriteResultUnknown`（不建 run）；发现 `pending`/`confirmed` 调 `InvalidateChatProposals`（不执行）。

- [ ] **Step 1: 写 Store 计数与 Service 测试**

`proposal_test.go` 使用真实 `toolregistry` + 真实 store + 可控 fake agent（与 Task 9 相同的 `scriptedAgent`，支持在调用工具前阻塞/观察）：

```go
func TestWriteOperationRequiresConfirmation(t *testing.T) {
    env := newChatFixture(t) // store + user + notebook + registry + service with long TTL
    // fake agent：调用 req.Tools 中的 add_word {notebook_id, word:"apple"}，收到结果后 yield "已经加入生词本。"
    // 启动 Send；等待 SSE 出现 proposal pending 事件；
    // 此时 DB words 表没有 apple；调用 service.ConfirmProposal(user, authHash, proposalID)；
    // 等待 done；DB 有 apple；事件含 proposal executed；assistant blocks 含 proposal status executed；
    // fake agent 收到的工具结果是成功结果（WordInfo），最终文本到达。
}

func TestWriteCancelDoesNotWriteAndNoSuccessClaim(t *testing.T)
// 等待 pending；service.CancelProposal；fake agent 收到的工具错误含「用户取消了操作」；
// DB 无 apple；proposal canceled；事件与 blocks 标记 canceled；不执行第二次。

func TestDoubleConfirmExecutesOnce(t *testing.T)
// 并发/顺序调用两次 ConfirmProposal；仅一次 nil，另一次 ErrChatProposalConflict；
// DB 只有一条 apple（Store.AddWord 对重复会报错，若执行两次工具结果会失败——断言工具调用计数=1）。

func TestConfirmRequiresInitiatingAuthSession(t *testing.T)
// ConfirmProposal(user, "other-session-hash", id) → ErrChatProposalWrongDevice；DB 无变化；
// 原 authHash 再确认成功。

func TestProposalExpiresAndDoesNotWrite(t *testing.T)
// Service Options.ProposalTTL = 30*time.Millisecond；等待 pending 后不确认；
// 收到 proposal expired 与后续 done（fake agent 收到过期错误后输出「操作没有执行，我们再试一次吧。」）；
// DB 无变化；之后 ConfirmProposal → ErrChatProposalExpired 或 ErrChatProposalConflict。

func TestStopInvalidatesPendingProposal(t *testing.T)
// 等待 pending；service.Cancel(run)；事件 canceled；proposal invalidated；DB 无变化；之后 ConfirmProposal 冲突。

func TestStopAfterExecutedWriteKeepsResult(t *testing.T)
// 确认后工具执行成功，fake agent 输出一段文本再阻塞；Cancel；
// DB 中 apple 保留；blocks 中 proposal status executed、tool done；run canceled。

func TestRetryAfterExecutedWriteReusesResult(t *testing.T)
// 第一次：写工具执行成功后 fake agent 返回 error（run failed，proposal executed）；
// Retry：fake agent 再次调用同一写工具；断言没有新建 proposal、words 仍只有一条、工具闭包返回的是已存结果；
// 最终 run done。

func TestRetryRefusesUnknownWriteResult(t *testing.T)
// 用 store 直接构造 failed run + proposal status executing 或 unknown（同 user/session）；
// service.Retry 返回 ErrWriteResultUnknown，且没有新 run。

func TestDeleteSessionWhileProposalPendingDoesNotWrite(t *testing.T)
// 等待 pending；service.DeleteSession；工具未执行、DB 无 apple、会话及其 run/events/proposals 不存在、
// 无迟到 assistant 消息；ConfirmProposal 返回 ErrNotFound/冲突。

func TestWriteToolPurposeAndPreviewErrorsDoNotCreateProposal(t *testing.T)
// 工具参数目标是他人 notebook 或 add_word 词典未命中：fake agent 调用工具得到错误，
// 没有 proposal 行、没有 DB 变更；run 继续并 done。
```

Web 追加：

```go
func TestChatProposalConfirmAndCancelEndpoints(t *testing.T)
// 用带 fake dictionary（apple 可查）的 registry/helper 构造 chat test client；
// fake agent 调用 add_word；发消息后读 SSE 拿到 proposal_id；
// 不带 CSRF POST confirm → 403；同账号另一登录会话的 client POST confirm → 403 wrong_device；
// 发起 client POST confirm → 200 status confirmed；再次 confirm → 409 conflict；
// 另起一轮 POST cancel → 200 status canceled；跨账号 client → 404。
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/chat ./internal/web -run 'TestWrite|TestDoubleConfirm|TestConfirmRequires|TestProposalExpires|TestStop|TestRetryAfter|TestDeleteSessionWhile|TestChatProposal' -v`
Expected: FAIL。

- [ ] **Step 3: 实现提案流程**

`proposal.go` / `service.go` / `run.go`：

- `activeRun` 增加 `proposalWaiters map[string]chan proposalDecision`（在 `execute` 开始时初始化；`proposalDecision string` 取值 `"confirmed"` / `"canceled"`）。
- 写工具闭包 `writeToolSpec(tool toolregistry.Tool)`：

```go
decode raw args -> input, err := tool.Decode(rawJSON) ; err -> return tool error
preview, err := tool.Preview(ctx, userID, input) ; err -> return tool error (no proposal)
canonical, _ := json.Marshal(input) ; digest := sha256Hex(canonical)
proposal, reused, err := store.CreateChatProposal(ctx, CreateChatProposalParams{
    UserID: userID, SessionID: run.SessionID, RunID: run.RunID,
    AuthSessionHash: run.AuthSessionHash, ToolName: tool.Name,
    ArgsJSON: canonical, ArgsDigest: digest, SummaryJSON: jsonOf(preview),
    ExpiresAt: now.Add(s.proposalTTL), Now: now,
})
if err != nil -> return tool error
if reused {
    switch proposal.Status {
    case executed: return storedResult(proposal) // 不再执行，也不新建确认
    default: return error "这个操作已经在处理或等待确认中。"
    }
}
if ancestor, ok := retryResults[tool.Name+"\x00"+digest]; ok {
    emit proposal event with ancestor fields, ProposalStatus "executed", Result summary
    emit tool_status done label tool.ResultLabel(decoded ancestor.ResultJSON)
    return json.Unmarshal(ancestor.ResultJSON) // 直接复用结果，不新建提案也不调用工具
}
waiter := make(chan proposalDecision, 1)
register waiter under ar.mu
emit proposal pending event
timer := time.NewTimer(time.Until(proposal.ExpiresAt))
select {
case decision := <-waiter:
    if decision == "canceled" {
        emit proposal canceled event; return error "用户已取消了操作，操作没有执行。"
    }
    claimed, err := store.ClaimChatProposal(bgCtx, userID, proposal.ID, time.Now())
    if err != nil { emit proposal conflict; return tool error "这个操作已经处理过了。" }
    emit tool_status running label "正在处理" ; emit proposal executing? （可选：只发 executing 的 proposal 状态）
    execCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
    out, execErr := tool.Invoke(execCtx, userID, input); cancel()
    if execErr != nil {
        store.FinishChatProposal(bgCtx, userID, proposal.ID, failed, errJSON(execErr), now)
        emit proposal failed + tool_status failed; return tool error (中文)
    }
    resultJSON, _ := json.Marshal(out)
    store.FinishChatProposal(bgCtx, userID, proposal.ID, executed, resultJSON, now)
    emit proposal executed + tool_status done label tool.ResultLabel(out); return out (map)
case <-timer.C:
    p2, expireErr := store.ExpireChatProposal(bgCtx, userID, proposal.ID, time.Now())
    if errors.Is(expireErr, store.ErrChatProposalConflict) {
        // 可能刚好被确认：重新读取，若 confirmed 则走确认执行路径，否则返回对应错误
        // 实现可提取 confirmAndExecute(proposal) 复用
    }
    emit proposal expired; return error "这个操作确认超时了，没有执行。"
case <-ctx.Done():
    return ctx.Err() // 清理阶段 FinishChatRun 将 pending→invalidated 并 emit terminal/更新 blocks
}
```

- `ConfirmProposal`：`p, err := store.ConfirmChatProposal(ctx, userID, proposalID, authSessionHash, s.now())`；成功后查 `s.runs[p.RunID]` 与 `waiter := ar.waiter(p.ID)`；若 waiter 存在则非阻塞发送 `"confirmed"`；返回 `ProposalResult`（字段取自 p 的 summary/result）。若 waiter 不存在（run 已结束/正在结束），返回 `ProposalResult`/`ErrChatProposalConflict`（由 store 状态保证；FinishChatRun 会把 confirmed 提案置 invalidated）。
- `CancelProposal`：`p, err := store.CancelChatProposal(...)`；成功后向 waiter 发送 `"canceled"`；返回。
- 运行结束清理：在 `execute` 的最终化之前，若存在 pending/confirmed 提案，调用 `InvalidateChatProposals(bgCtx, userID, runID, now)`（`FinishChatRun` 也会做），并从当前事件/状态生成 blocks 中提案最终状态：`invalidated`/`expired`/`canceled`/`executed`/`failed`/`unknown`。对每个 pending 提案 emit 一次 `proposal` 状态更新事件（在终态事件之前），确保流内看到。
- 重试：
  - `Service.Retry`：先 `proposals := s.chainProposals(ctx, userID, oldRun)`（沿 `RetryOfRunID`，每层 `ListChatProposalsByRun`）；若任一 `executing` 或 `unknown` → `ErrWriteResultUnknown`；若任一 `pending`/`confirmed` → `InvalidateChatProposals`（对各自 run）；再 `store.StartChatRun`（同 user message、`RetryOfRunID: oldRun.RunID`）。
  - `execute`：构建 `retryResults map[string]store.ChatProposal` 从祖先链 `executed` 提案，key `ToolName+"\x00"+ArgsDigest`；写工具闭包在创建新提案前查表：命中则不解码执行？需要先 decode/digest 才能查；命中后 emit `proposal`（原状态字段+`ProposalStatus:"executed"`, `Result` 摘要）与 `tool_status done`，返回 `json.Unmarshal(proposal.ResultJSON)` 的 map 给模型，不创建新提案、不调用工具。
  - `Retry` 若旧 run 有未知结果拒绝；跨设备重试也走同一检查。
- Web handlers：`handleChatProposalConfirm` / `handleChatProposalCancel`：

```go
func (s *Server) handleChatProposalConfirm(w http.ResponseWriter, r *http.Request) {
    if s.chat == nil { writeChatJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "disabled"}); return }
    res, err := s.chat.ConfirmProposal(r.Context(), currentUser(r).ID, currentSession(r).TokenHash, r.PathValue("proposal_id"))
    if err != nil { s.writeChatError(w, err); return }
    writeChatJSON(w, http.StatusOK, res)
}
// cancel 同理
```

`writeChatError` 统一映射 Task 10/11 的错误到状态码与 JSON（供所有 chat handler 复用）；`errors.Is` 检查 `ErrChatProposalWrongDevice`/`ErrChatProposalExpired`/`ErrChatProposalConflict`/`ErrWriteResultUnknown`/`ErrAIDisabled`/`ErrBusy`/`ErrInvalidInput`/`ErrInvalidContext`/`store.ErrNotFound`/`store.ErrChatRunNotRunning`。

- [ ] **Step 4: 运行测试并提交**

Run: `gofmt -w internal/chat internal/web && go test ./internal/chat ./internal/web && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: require confirmation for chat write tools"
```

---

### Task 12: 服务端话题检查（输入、工具目的、输出）

**Files:**
- Create: `internal/chat/topic.go`（TopicChecker 接口、Classifier 实现、提示词）
- Create: `internal/chat/output.go`（输出片段缓冲与门禁）
- Create: `internal/chat/topic_test.go`、`internal/chat/output_test.go`
- Modify: `internal/chat/service.go`、`internal/chat/run.go`

**Interfaces:**
- Produces：

```go
type InputVerdict string
const (
    InputRelevant InputVerdict = "relevant"
    InputUnclear  InputVerdict = "unclear"
    InputMixed    InputVerdict = "mixed"
    InputOffTopic InputVerdict = "off_topic"
)
type InputDecision struct {
    Verdict      InputVerdict
    LearningPart string // mixed 时必填：只处理这一部分；为空按 off_topic
    Guidance     string // off_topic 时给孩子的简短引导
}

type TopicChecker interface {
    CheckInput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input string) (InputDecision, error)
    CheckTool(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, input, toolName, argsJSON string) (bool, error)
    CheckOutput(ctx context.Context, budget *agentruntime.CallBudget, conversation []agentruntime.Message, recentAndSegment string, phase Phase) (bool, error)
}

type ModelCompleter interface {
    Complete(ctx context.Context, system, userPrompt string, temperature float64) (string, error)
} // *ai.Client 实现

func NewClassifier(ai ModelCompleter) *Classifier // 实现 TopicChecker
```

- `Classifier` 行为：
  - 每次调用前 `if budget != nil && !budget.Take() { return ..., agentruntime.ErrBudgetExceeded }`。
  - `CheckInput`：系统提示规定允许范围（照抄设计「允许范围」四项）并要求只输出 JSON `{"verdict":"relevant|unclear|mixed|off_topic","learning_part":"","guidance":""}`；附最近对话（截断到合理长度，模型输出文本，不含工具原始 payload）和本轮输入；`temperature 0`。解析严格：未知 verdict、JSON 解析失败、空响应视为服务错误返回 error（不是默认放行）。`mixed` 且 `learning_part` 去空白为空时按 `off_topic` 处理（由 service 处理）。
  - `CheckTool`：提示包含本轮用户请求、工具名、参数 JSON（仅发送给现有 AI 配置服务；不上屏/不入库），输出 `{"allow":true|false}`；解析失败/模型错误返回 error（fail closed）。
  - `CheckOutput`：提示包含对话摘要、`recentAndSegment`、当前回忆阶段（`RecallUnrevealed` 时附「当前题隐藏释义：<Translation>」，并要求任何直接或变相透露该释义、当前题答案都判 false；否则不附释义），输出 `{"allow":true|false}`；解析失败/模型错误返回 error。
- 输出门禁（`output.go`）：

```go
type OutputGate struct {
    // maxSegmentRunes 例如 60；保留 emittedTail（规范化后最多 L-1 个 rune）与隐藏释义行
}
func NewOutputGate(maxSegmentRunes int) *OutputGate
func (g *OutputGate) SetHiddenAnswer(lines []string) // 回忆未揭示时设置规范化后的秘密行，L = 最大行 rune 数
func (g *OutputGate) Push(delta string) []string     // 返回已到达检查边界的候选片段
func (g *OutputGate) Flush() []string                // 返回结束时的尾段
func (g *OutputGate) CheckLocal(candidate string) bool // 规范化(已发出文本最后 L-1 个 rune + candidate) 是否包含任一秘密行；无秘密时恒 true
func (g *OutputGate) MarkEmitted(segment string)       // 追加已发出文本的规范化内容并保留最后 64 个 rune
```

  行为：按句末标点（`。！？!?.\n`）或累计 ≥60 rune 切分候选片段；`Push` 返回可检查的完整片段，剩余留在缓冲；结束调用 `Flush` 检查尾段。规范化 = 去掉空白与标点并转小写。服务层每次 emit 片段后都调用 `MarkEmitted`；在回忆未揭示阶段（`phase := s.phaseFor(...)` 且 `Phase.Word != nil`）每次检查前调用 `SetHiddenAnswer(translationLines)`，对候选片段先 `CheckLocal(candidate)`（窗口 = 已发文本最后 `L-1` 个规范化 rune + candidate），命中则直接判失败且不发送该片段；否则再调用 `CheckOutput`（传入 `emittedTail+candidate` 检查窗口）。通过后 emit 候选片段并 `MarkEmitted`。

- Service 集成（`service.go`/`run.go`）：
  - `execute` 开始时若 `s.topics != nil`：构造 conversation（历史 + 本轮 input）；`decision, err := s.topics.CheckInput(runCtx, budget, conv, effectiveInput)`；
    - `err != nil`：若 `errors.Is(err, agentruntime.ErrBudgetExceeded)` → 终态 `agent_budget_exceeded`；否则 `topic_check_failed`（message「检查暂时不可用，请稍后重试。」，`Retryable: true`），不调用主模型、不调用工具；落 assistant 消息 error（无文本或仅错误提示块）并 emit `error`。
    - `Verdict == InputOffTopic` 或 (`InputMixed` 且 `strings.TrimSpace(LearningPart)==""`)：不进入主循环、不调用工具；引导文本 = `strings.TrimSpace(decision.Guidance)`，为空用固定文案「我们先一起来练英语吧，比如单词、例句或语法都可以。」；emit `text_delta` 引导文本，落 assistant done（blocks text），emit `done`。
    - `InputUnclear`：运行主模型但 `Tools` 为空，`PromptParams.ClarifyOnly=true`，`UserText` 为原输入；输出仍走门禁检查。
    - `InputMixed`：`UserText = decision.LearningPart`（不把跑题部分送给主模型）；`PromptParams` 可附「只处理这个英语学习请求」。
    - `InputRelevant`：`UserText` 原输入。
  - 工具列表构建后，每个工具闭包调用前（读与写都在 `Decode`/`Preview` 之前）若 `s.topics != nil`：构造 `argsJSON`（marshal args），调用 `CheckTool(runCtx, budget, conv, effectiveInput, tool.Name, argsJSON)`；`err != nil`：设置 `ar.failCode="topic_check_failed"`、`ar.failMessage="检查暂时不可用，请稍后重试。"`、`ar.failRetryable=true`，取消 run context，返回 error（不执行工具）；`!allow`：不执行工具、不建提案，返回工具错误 `"这个操作和英语学习无关，不能执行。"`（模型继续生成，输出仍受检查）。
  - 文本流：用 `OutputGate` 替换直接 emit；每得到一个候选片段，若 `phase := s.phaseFor(runCtx, userID)` 为未揭示先做本地泄题检查，再（若 `s.topics != nil`）调用 `CheckOutput`；检查失败：丢弃当前与缓冲片段（已发送的保留），设置 `ar.failCode="output_blocked"`、`ar.failMessage`（若回忆未揭示用「先自己想一想这个词的意思吧，等你想好我们再一起看答案。」，否则用「我们只聊英语学习相关内容哦，回到单词和练习上吧。」）、`ar.failRetryable=false`，取消 run context；检查服务出错：`ar.failCode="topic_check_failed"`、`Retryable=true` 并取消；正常通过则 emit `text_delta` 并记录到累计文本/blocks。运行结束前 `Flush` 检查尾段；若终态为 `output_blocked` 或 `topic_check_failed`，emit `error`（code/message/retryable），assistant 消息状态 error（已通过片段保留在 blocks 文本中）。
  - 提示词中无需再塞话题分类结果；`PromptParams` 增加 `ClarifyOnly`。

- [ ] **Step 1: 写分类器与门禁测试**

`topic_test.go`（用 fake completer 捕获 prompt 并返回预设 JSON）：

```go
func TestClassifierInputVerdicts(t *testing.T)
// relevant / unclear / mixed(learning_part="讲讲 apple 的用法") / off_topic(guidance="想练习用英语问这个问题吗？")
// 每种解析正确；断言 prompt 含允许范围与「只输出 JSON」。
func TestClassifierInputRejectsMalformedOrUnknown(t *testing.T)
// "not json"、{"verdict":"maybe"}、模型 error → 都返回 error，绝不当作 relevant。
func TestClassifierFailureClosedOnBudgetExhaustion(t *testing.T)
// NewCallBudget(1)；第一次调用消耗后，第二次 CheckInput 返回 agentruntime.ErrBudgetExceeded 且 completer 调用次数仍为 1。
func TestClassifierToolPurposeAndOutput(t *testing.T)
// CheckTool allow true/false、参数 JSON 传给模型、无作用；CheckOutput 在 RecallUnrevealed 时 prompt 含隐藏释义，
// 正常阶段不含隐藏释义；allow=false 返回 false；解析失败返回 error。
```

`output_test.go`：

```go
func TestOutputGateBuffersUntilBoundary(t *testing.T)
// Push("苹") → 无完整片段；Push("果。") → 返回 ["苹果。"]；Flush 返回剩余。
func TestOutputGateSplitsLongSegments(t *testing.T)
// 连续 70 个无标点 rune → 返回一个 60 rune 片段，剩 10 留在缓冲，Flush 返回。
func TestOutputGateRecallLocalSecretOverlap(t *testing.T)
// g := NewOutputGate(60); g.SetHiddenAnswer([]string{"苹果"})（L=2）;
// 片段 "苹。"：CheckLocal 通过 → MarkEmitted("苹。")，已发出文本规范化尾部为 "苹"；
// 下一片段 "果"：CheckLocal 用最后 L-1=1 个 rune 拼出窗口 "苹果" → 返回 false。
```

Service 层测试（加到 `topic_test.go` 或 `service_topic_test.go`）：

- `TestOffTopicSkipsModelAndTools`：fake topics 返回 off_topic + guidance；fake agent 若被调用则 `t.Fatal`；流事件为 `text_delta(guidance)` + `done`；无 tool_status/proposal；assistant 文本为 guidance。
- `TestMixedEmptyLearningPartTreatedAsOffTopic`。
- `TestMixedOnlySendsLearningPartToModel`：fake agent 记录 `req.Prompt` 等于 `LearningPart`，不含跑题部分。
- `TestUnclearRunsModelWithNoTools`：fake agent 断言 `len(req.Tools)==0` 且 Instruction 含澄清要求；工具列表为空。
- `TestToolPurposeDeniedDoesNotExecute`：fake topics `CheckTool=false`；fake agent 调用 `add_word` 工具；断言没有 proposal、words 表未变、工具结果为错误且含「无关」；fake agent 随后输出正常文本 → run done。
- `TestToolPurposeCheckErrorFailsClosed`：`CheckTool` 返回 error；fake agent 调用 `list_words`；run 终态 error code `topic_check_failed`、retryable true；没有工具结果/数据变更；SSE 有 error 事件。
- `TestOutputBlockedStopsRunAndKeepsCheckedPrefix`：fake topics CheckOutput 对含「危险」的片段返回 false；fake agent 输出 `"先说单词。"`、`"危险内容。"`、`"后续内容。"`；事件只有 `"先说单词。"` 的 text_delta，后两段不出现（事件与 DB 都不含）；终态 error code `output_blocked`、retryable false，带引导文案；fake agent ctx 被取消。
- `TestOutputCheckErrorFailsClosed`：CheckOutput 返回 error → error code `topic_check_failed`、retryable true；不继续输出。
- `TestOutputLocalGuardBlocksRecallSecret`：见 Task 13 的完整集成，这里可先用 fake topics nil 验证本地检查路径（依赖 phaseFor 在 Task 13 实现；可放到 Task 13 测试中，本任务先覆盖 non-recall 门禁）。
- `TestTopicCheckCallsShareRunBudget`：`Options.MaxModelCalls=1`；fake topics 在 CheckInput 调 `budget.Take()` 成功；fake agent Run 中调用 `req.Budget.Take()` 并因 false 返回 `agentruntime.ErrBudgetExceeded`；终态 `agent_budget_exceeded`，不生成回答文本。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/chat -run 'TestClassifier|TestOutputGate|TestOffTopic|TestMixed|TestUnclear|TestToolPurpose|TestOutputBlocked|TestOutputCheckError|TestTopicCheckCalls' -v`
Expected: FAIL。

- [ ] **Step 3: 实现 `topic.go`、`output.go` 与服务集成**

按接口块实现。分类器提示词里的示例可自行措辞但必须覆盖设计示例语义：允许英语学习范围；「恐龙为什么灭绝」应判 off_topic 并给出「想练习用英语问这个问题吗？」式引导；混合请求输出 `learning_part`；输出检查在回忆未揭示时要求隐藏释义；所有响应严格 JSON，解析失败返回错误而不是放行。所有模型调用经 `budget.Take()`。

- [ ] **Step 4: 运行测试并提交**

Run: `gofmt -w internal/chat && go test ./internal/chat && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: enforce server-side English-learning topic checks"
```

---

### Task 13: 回忆阶段判断与防泄题

**Files:**
- Modify: `internal/recall/manager.go`
- Modify: `internal/web/recall_handlers.go`（`handleRecallReveal`、`handleRecallAnswer` 等接入阶段）
- Create: `internal/chat/phase.go`
- Test: `internal/chat/phase_test.go`、`internal/chat/service_recall_test.go`、`internal/web/recall_handlers_test.go`、`internal/recall/manager_test.go`

**Interfaces:**
- `recall.State` 增加 `Revealed bool`；Manager 新方法：

```go
func (m *Manager) Reveal(userID, notebookID, wordID int64) bool
// 仅当该用户存在轮次、NotebookID==notebookID、LastWordID==wordID 且未 Revealed 时置 Revealed=true 并返回 true
```

  行为：`Start`/`Begin`/新轮次 `Revealed=false`；`SetLastWord` 重置 `Revealed=false`（新题/下一题）；`Answer`：模式 1（先答后看）置 `Revealed=true`，模式 2（先看后答）不改（`handleRecallReveal` 已在显示释义时置 true，答题后立即进入下一题/小结）；`Reset` 清除（小结/结束）。`Snapshot` 返回含 `Revealed`。

- Web：`handleRecallReveal` 在加载单词后调用 `s.recall.Reveal(currentUser(r).ID, nb.ID, wordID)` 再渲染 `recall_reveal`（`recall_reveal` 渲染的正是释义已显示的页面，服务端状态与页面一致）；`handleRecallAnswer` 不变（依赖 Manager 内部状态）；`handleRecallSummary`/`handleRecallEnd`/`handleRecallRestart` 已调 Reset/Start。客户端无法通过查询参数或提交字段改变阶段。

- `internal/chat/phase.go`：

```go
func (s *Service) phaseFor(ctx context.Context, userID int64) Phase {
    if s.recall == nil { return Phase{} }
    snap := s.recall.Snapshot(userID)
    if snap.NotebookID == 0 || snap.LastWordID == 0 { return Phase{} }
    phase := Phase{RecallUnrevealed: !snap.Revealed, NotebookName: ""}
    if nb, err := s.store.NotebookByID(ctx, userID, snap.NotebookID); err == nil {
        phase.NotebookName = nb.Name
        if w, err := s.store.WordByID(ctx, nb.ID, snap.LastWordID); err == nil {
            phase.Word = &RecallWord{NotebookID: nb.ID, WordID: w.ID, Word: w.Word, Translation: w.Translation}
        }
    }
    // 轮次存在但单词/生词本已消失：保持 RecallUnrevealed，不提供词，也不开放工具。
    return phase
}
```

- Service 行为：
  - 工具列表：`if phase.RecallUnrevealed { 不注册任何工具 }`；每次工具闭包执行前重新 `s.phaseFor(...)`，若当前阶段未揭示则拒绝返回 `"回忆时先自己想一想，等揭示答案后我再帮你。"`，不执行、不建提案。
  - 提示词：传 `PromptParams.Phase`；`RecallUnrevealed` 时指令禁止工具/释义；`UserPrompt`/指令只出现英文单词与生词本名，不出现 `Word.Translation`。
  - 输出门禁：每个候选片段检查前重新 `phase := s.phaseFor(runCtx, userID)`；若 `RecallUnrevealed` 且 `phase.Word != nil`，先做本地规范化释义重叠检查（见 Task 12），命中即 `output_blocked` 并停止；否则 `CheckOutput(..., Phase)` 也带隐藏释义。若运行开始时已揭示、中途用户开始新的未揭示题目，后续片段会被本地检查拦截。
  - 客户端上下文：`Send`/`Retry` 中若当前 `phaseFor` 为 `RecallUnrevealed` 且 `p.Context != nil && p.Context.Kind == "word"` → `ErrInvalidContext`；notebook 上下文允许。即使允许，上下文解析只包含生词本名，不含释义。
- [ ] **Step 1: 写阶段与防泄题测试**

```go
// internal/recall/manager_test.go
func TestRecallRevealPhaseTransitions(t *testing.T) {
    m := recall.NewManager()
    st := m.Start(7, 3, store.RecallScope{Kind: store.ScopeAll}, 0, 1)
    m.SetLastWord(7, 42)
    if m.Snapshot(7).Revealed { t.Fatal("new card must start hidden") }
    if m.Reveal(7, 99, 42) { t.Fatal("wrong notebook must not reveal") }
    if !m.Reveal(7, 3, 42) || !m.Snapshot(7).Revealed { t.Fatal("reveal failed") }
    m.SetLastWord(7, 43)
    if m.Snapshot(7).Revealed { t.Fatal("next card must hide again") }
    if _, err := m.Answer(7, 3, 43, true); err != nil { t.Fatal(err) }
    if !m.Snapshot(7).Revealed { t.Fatal("mode 1 answer page shows meaning") }
    // mode 2：Reveal 后 Answer 不额外保持；下一题/Reset 清空
    st2 := m.Start(8, 3, store.RecallScope{Kind: store.ScopeAll}, 0, 2)
    _ = st2
    m.SetLastWord(8, 50)
    if m.Reveal(8, 3, 50) != true { t.Fatal("mode2 reveal failed") }
    m.SetLastWord(8, 51)
    if m.Snapshot(8).Revealed { t.Fatal("mode2 answer must not mark answered card revealed") }
    m.Reset(7)
    if m.Snapshot(7).NotebookID != 0 || m.Snapshot(7).Revealed { t.Fatal("reset failed") }
}
```

```go
// internal/web/recall_handlers_test.go
func TestRecallRevealMarksServerPhase(t *testing.T) {
    tc := newChatTestClient(t, newScriptedAgent("")) // Task 10 的 helper，Chat 已由 web.New 接入共享 recall.Manager
    w, err := tc.store.AddWord(context.Background(), tc.notebook.ID, store.Word{Word: "apple", Translation: "n. 苹果"})
    if err != nil { t.Fatal(err) }
    tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "mode": {"2"}, "csrf_token": {tc.csrf}})
    tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID))
    if snap := tc.srv.recall.Snapshot(tc.user.ID); snap.Revealed || snap.LastWordID != w.ID {
        t.Fatalf("new card must start unrevealed: %+v", snap)
    }
    reveal := tc.postForm(fmt.Sprintf("/recall/%d/reveal", tc.notebook.ID), url.Values{
        "word_id": {fmt.Sprint(w.ID)}, "csrf_token": {tc.csrf},
    })
    if reveal.Code != http.StatusOK || !tc.srv.recall.Snapshot(tc.user.ID).Revealed {
        t.Fatalf("reveal must mark the server phase: code=%d body=%s", reveal.Code, reveal.Body)
    }
    // 换题后重新隐藏
    tc.postForm(fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{"csrf_token": {tc.csrf}})
    if tc.srv.recall.Snapshot(tc.user.ID).Revealed { t.Fatal("next card must hide again") }
}
```

`service_recall_test.go`：

- `TestRecallUnrevealedProvidesNoToolsAndHidesTranslation`：Manager `Start` + `SetLastWord` 指向 apple（Translation "苹果\n一种水果"）；fake agent 断言 `len(req.Tools)==0`、`req.Instruction`/`req.Prompt` 含 `apple` 但不含 `苹果`/`一种水果`；fake agent 尝试输出 `"apple 的意思是苹果。"` → 本地检查命中，事件与 assistant blocks 均不含 `苹果`；终态 error `output_blocked`，guide 文案含回忆提示。
- `TestRecallUnrevealedChunkSplitStopsBeforeSecret`：fake agent 先 yield `"苹。"`、再 yield `"果"`、再 `"继续"`；断言事件中不出现 `苹果`（允许出现 `苹。` 或完全不出现均可，但不得出现完整释义/答案）；最终 `output_blocked`，`"继续"` 不出现。
- `TestRecallUnrevealedBlocksToolEvenIfPhaseChangesMidRun`：先在已揭示状态（`Reveal`）启动 run，fake agent 记录到工具存在；fake agent 在调用工具前触发 `manager.SetLastWord(userID, newWordID)` 模拟新题未揭示，再调用 `list_words`；断言工具被拒绝、未读（或未写）数据、返回错误含回忆提示；随后输出提及新题释义被拦截。
- `TestRecallRevealedAllowsToolsAndExplanation`：`Reveal` 后 run：`req.Tools` 含 14 个工具；`req.Instruction`/`Prompt` 含当前词与释义（可见）；fake agent 调用 `list_words` 成功、输出含 `"苹果"` 正常 emit 并 `done`。
- `TestNoRecallRoundBehavesNormally`：Manager 无状态（或 `Reset` 后）→ 工具全部可用、上下文无当前题；输出含任意中文正常通过（只受话题检查约束）。
- `TestRecallWordContextRejectedWhenUnrevealed`：`Send` 带 `Context{Kind:"word", ID:word.ID}` 且当前未揭示 → `ErrInvalidContext`；notebook 上下文允许。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/recall ./internal/chat ./internal/web -run 'TestRecallRevealPhase|TestRecallRevealMarks|TestRecallUnrevealed|TestRecallRevealed|TestNoRecallRound|TestRecallWordContext' -v`
Expected: FAIL。

- [ ] **Step 3: 实现**

按接口块实现 Manager 字段/方法、`recall_handlers.go` 的 `handleRecallReveal` 调用 `Reveal`、`chat/phase.go`、Service 的工具门禁与输出本地检查。注意 `handleRecallPage`/`nextWord`/`handleRecallRestart` 已有 `SetLastWord`/`Start`/`Reset` 调用，按 Manager 新语义自动重置 `Revealed`；不要额外让客户端提交字段影响阶段。

- [ ] **Step 4: 运行测试并提交**

Run: `gofmt -w internal/recall internal/chat internal/web && go test ./internal/recall ./internal/chat ./internal/web && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: protect the active recall card from AI answer leaks"
```

---

### Task 14: 全局机器人与对话浮窗界面

**Files:**
- Modify: `internal/web/render.go`（`Base` 增加 `ChatAIEnabled bool`、`ChatSuggestions []string`、`ChatContext *ChatContextView`）
- Create: `internal/web/chat_context.go`（`ChatContextView{Kind string; ID int64; Label string}` 与建议问题常量）
- Modify: `internal/web/lookup_handlers.go:82-106`（查词页建议）
- Modify: `internal/web/word_handlers.go:70-109`（生词本详情上下文与建议）、`:142-157`（单词编辑页单词上下文）
- Modify: `internal/web/report_handlers.go`（列表与详情页建议）
- Modify: `web/templates/layout.html`（`body` 增加 `data-user="{{.User.Username}}"`，加载 `chat.js`，`{{if .User.ID}}{{template "chat_mount" .}}{{end}}`）
- Modify: `web/templates/partials.html`（`chat_mount`、`icon_bot`）
- Create: `web/static/chat.js`
- Modify: `web/static/input.css`（聊天样式）并通过 `make css` 更新 `app.css`
- Modify: `internal/web/server.go:136-148`（`staticVersion` 指纹加入 `chat.js`）
- Test: `internal/web/chat_ui_test.go`、`internal/web/templates_test.go`（若需更新静态资源列表）

**Interfaces:**
- `Base` 新字段；`baseData` 统一设置 `ChatAIEnabled = s.chat != nil && s.chat.Enabled()`（AI 未配置时仍渲染机器人，用于查看/删除历史），各页面 handler 只填充 `ChatSuggestions`/`ChatContext`：
  - `/lookup`：`ChatSuggestions = []string{"用这个词造句", "考考我"}`；无上下文。
  - 生词本详情：`ChatContext = &ChatContextView{Kind:"notebook", ID: nb.ID, Label: "生词本「"+nb.Name+"」"}`；`ChatSuggestions = []string{"考考我", "帮我看看这个生词本里哪些词不熟", "用这个生词本里的词造句"}`。
  - 单词编辑页：`ChatContext = &ChatContextView{Kind:"word", ID: word.ID, Label: "单词「"+word.Word+"」"}`；`ChatSuggestions = []string{"用这个词造句", "考考我", "这个词怎么记？"}`。
  - `/reports` 与报告详情：`ChatSuggestions = []string{"帮我看看最近哪些词不熟", "分析一下我最近的学习情况"}`（无上下文）。
  - 其余页面（生词本列表、回忆流程、设置等）无上下文、无建议，仍挂机器人。
- `chat_mount` 挂载标记（`hidden` 直到 JS 初始化；无 JS 时不显示）：

```html
{{define "chat_mount"}}
<div id="chat-assistant" class="chat-assistant" hidden
     data-chat-user="{{.User.Username}}"
     data-chat-enabled="{{if .ChatAIEnabled}}1{{else}}0{{end}}"
     data-chat-list-url="/api/chat/sessions"
     data-chat-send-url="/api/chat/messages">
  <button class="chat-bot" type="button" data-chat-toggle aria-expanded="false" aria-controls="chat-panel" aria-label="打开 AI 英语学习助理">
    {{template "icon_bot"}}
  </button>
  <section id="chat-panel" class="chat-panel" hidden aria-label="AI 英语学习助理">
    <header class="chat-head">
      <h2 class="chat-title" data-chat-title>新对话</h2>
      <button class="btn btn-small" type="button" data-chat-new>新对话</button>
      <button class="btn btn-small" type="button" data-chat-history-toggle aria-expanded="false" aria-controls="chat-history">历史</button>
      <button class="btn btn-icon" type="button" data-chat-close aria-label="收起 AI 助理">×</button>
    </header>
    <div id="chat-history" class="chat-history" data-chat-history hidden>
      <ul class="chat-history-list" data-chat-history-list></ul>
      <button class="btn btn-small" type="button" data-chat-history-more hidden>更早的对话</button>
    </div>
    <div class="chat-messages" data-chat-messages></div>
    <p class="sr-only" data-chat-status aria-live="polite"></p>
    <div class="chat-suggestions" data-chat-suggestions>
      {{range .ChatSuggestions}}<button class="btn btn-small" type="button" data-chat-suggestion>{{.}}</button>{{end}}
    </div>
    {{if .ChatContext}}
    <div class="chat-context" data-chat-context data-kind="{{.ChatContext.Kind}}" data-id="{{.ChatContext.ID}}">
      <span>{{.ChatContext.Label}}</span>
      <button type="button" data-chat-context-remove aria-label="移除上下文">×</button>
    </div>
    {{end}}
    <form class="chat-form" data-chat-form>
      <label class="sr-only" for="chat-input">输入你的问题</label>
      <textarea id="chat-input" class="input chat-input" data-chat-input rows="1" maxlength="2000" placeholder="问一个英语学习问题…"></textarea>
      <button class="btn btn-primary" type="submit" data-chat-send>发送</button>
      <button class="btn" type="button" data-chat-stop hidden>停止</button>
    </form>
    <p class="chat-disabled" data-chat-disabled{{if .ChatAIEnabled}} hidden{{end}}>需要在设置中配置 AI 才能使用 AI 助理。</p>
  </section>
</div>
{{end}}
```

- `chat.js` 行为契约（全部用原生 DOM/`textContent`，不使用 `innerHTML`）：
  - 初始化：若页面无 `#chat-assistant`（登录/注册/设置页或退出后），删除所有 `localStorage` 中以 `studywords.chat.v1.` 开头的键；否则 `root.hidden = false`，清理 `studywords.chat.v1.` 中不属于当前 `data-chat-user` 的键。
  - 本地状态键：`studywords.chat.v1.<user>.current`（当前会话 ID）、`studywords.chat.v1.<user>.draft.<session|new>`（草稿）。切换账号后旧账号键被清理；草稿只在本浏览器。
  - 面板：点击机器人切换 `aria-expanded`；桌面右下角浮窗，手机底部面板；Esc 关闭并把焦点还给机器人；打开时焦点进入输入框；按钮有可见焦点与足够点击区域；`visualViewport` 变化时设置面板高度/位置，保证软键盘弹出时输入框与发送按钮可见。
  - 会话恢复：启动时读当前会话 ID → `GET /api/chat/sessions/{id}`；404 时清除指针并显示新对话；响应含 `active_run` 时从事件流 0 补放并重建流式内容；否则渲染历史消息（blocks：text/tool/proposal/context）。
  - 新对话：中止并关闭当前 EventSource、递增 `generation`、清空消息、标题「新对话」、清除 current 指针、恢复 `new` 草稿；不调用服务器建会话。
  - 发送：无文本不发送；`data-chat-enabled="0"` 时显示「需要在设置中配置 AI 才能使用 AI 助理。」且不发请求；否则立即把用户消息（含上下文标签）渲染到消息区并清空输入框/草稿，生成幂等键（`crypto.randomUUID()`，不可用时降级为时间+随机数），POST `/api/chat/messages` 带 `X-CSRF-Token`（从 `document.body` 的 `hx-headers` 解析）与 `{session_id, text, context:{kind,id}? , idempotency_key}`；失败时保留用户消息并恢复文本到输入区，显示错误与重试。
  - SSE：用 `EventSource`；事件按 `seq` 去重；`generation`/`activeSessionId` 不匹配或账号已变时丢弃（迟到事件不显示到新会话）；`text_delta` 追加到一个 assistant 气泡的文本（`textContent`），不逐字更新 `aria-live`（只在状态区播报「正在回答」「回答完成」）；`tool_status` 显示 `label`（running/done/failed 样式，不展示原始参数）；`proposal` 按 `proposal_id` 插入/更新确认卡（显示 `subject`、`change`、`影响 N`、状态；`pending` 时按钮「确认」「取消」，点击 POST `/api/chat/proposals/{id}/confirm|cancel` 带 CSRF；403/409/过期显示对应可读状态）；`done` 关闭流、结束忙碌态、重新拉取最新一页消息以固化记录；`canceled` 保留已输出文本并标记「已停止」；`error` 关闭流、显示 `message`，`retryable` 时显示「重试」按钮（POST `/retry` 带新幂等键，成功后跟随新事件流；`write_result_unknown` 显示服务端文案）；`onerror` 显示「连接中断，正在重连…」交给 EventSource 自动带 `Last-Event-ID` 重连。
  - 停止：POST `.../runs/{run_id}/cancel` 带 CSRF；成功后关闭流、标记已停止、恢复发送按钮。
  - 多会话：历史按钮展开列表（`GET /api/chat/sessions`，`cursor` 加载更早）；点击切换会话（中止旧流、递增 generation、加载 `GET /api/chat/sessions/{id}`、记住 current）；改名按钮 `window.prompt` → POST `/rename`；删除按钮 `window.confirm('删除这个对话？')` → POST `/delete`，若删除当前会话则回到新对话；删除后刷新列表。
  - 消息分页：消息区向上滚动接近顶部且 `has_more` 时 `GET /messages?before=<next_before>` 并前插（保持滚动位置），或在顶部提供「更早的消息」按钮。
  - 建议问题：点击只把文本填入输入框并聚焦，不自动发送。
  - 上下文标记：显示 `data-chat-context` 标签；移除按钮隐藏标记并清空上下文；发送时只在存在时带 `{kind, id}`。
  - AI 未配置：仍可打开历史、切换、改名、删除既有会话；发送区禁用并显示提示；不创建空运行。
- CSS（`input.css` 追加，`make css` 生成 `app.css`）：`.chat-assistant`/`.chat-bot` 固定悬浮并在手机避开底部导航（`bottom: calc(6.5rem + env(safe-area-inset-bottom))`，`md` 及以上 `right: 1.5rem; bottom: 1.5rem`）；`.chat-panel` 桌面右下角浮窗 `width: min(380px, calc(100vw - 2rem)); height: min(560px, calc(100vh - 8rem))`，`@media (max-width: 767px)` 改为底部面板 `inset-inline: 0; bottom: 0; max-height: 85dvh; border-radius` 顶部圆角并 `padding-bottom: env(safe-area-inset-bottom)`；内部 flex 列，消息区 `overflow-y: auto`，输入行固定在底部；`@media (prefers-reduced-motion: reduce)` 取消动画；`.chat-bot` 点击区 ≥44px，使用现有玻璃变量；机器人图标为本地 inline SVG（`icon_bot`，不使用 emoji）。

- [ ] **Step 1: 写界面与静态契约测试**

```go
func TestChatMountOnLoggedInPagesOnly(t *testing.T) {
    tc := newChatTestClient(t, newScriptedAgent(""))
    body := tc.get("/lookup").Body.String()
    for _, want := range []string{`id="chat-assistant"`, `data-chat-user="parent"`, `data-chat-enabled="1"`, `data-chat-suggestion`, "用这个词造句", "考考我"} {
        if !strings.Contains(body, want) { t.Fatalf("missing %q", want) }
    }
    // 未登录的 /login 页面不得渲染挂载点（同一 server 上不带 cookie 请求）
    req := httptest.NewRequest(http.MethodGet, "/login", nil)
    rec := httptest.NewRecorder()
    tc.srv.Handler().ServeHTTP(rec, req)
    if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `id="chat-assistant"`) {
        t.Fatalf("login page must not mount the assistant: code=%d", rec.Code)
    }
}

func TestChatMountHiddenWithoutJSAndPageContexts(t *testing.T) {
    tc := newChatTestClient(t, newScriptedAgent(""))
    lookup := tc.get("/lookup").Body.String()
    if !strings.Contains(lookup, `id="chat-assistant" class="chat-assistant" hidden`) {
        t.Fatal("mount must start hidden until JS boots")
    }
    nb := tc.get(fmt.Sprintf("/notebooks/%d", tc.notebook.ID)).Body.String()
    for _, want := range []string{`data-chat-context`, `data-kind="notebook"`, fmt.Sprintf(`data-id="%d"`, tc.notebook.ID), `生词本「默认生词本」`} {
        if !strings.Contains(nb, want) { t.Fatalf("notebook page missing %q", want) }
    }
    reports := tc.get("/reports").Body.String()
    if !strings.Contains(reports, "帮我看看最近哪些词不熟") { t.Fatal("report suggestions missing") }
}

func TestChatAIDisabledMountShowsNoticeState(t *testing.T) {
    tc := newAuthedTestClientWithOptions(t, func(o *Options) {
        o.Chat = chat.New(chat.Options{Store: o.Store, Location: time.UTC, Now: o.Now}) // Agent/Topics 为 nil
    })
    body := tc.get("/lookup").Body.String()
    if !strings.Contains(body, `data-chat-enabled="0"`) { t.Fatal("disabled state not marked") }
    if !strings.Contains(body, `data-chat-disabled>需要在设置中配置 AI 才能使用 AI 助理。`) {
        t.Fatal("disabled notice must be visible without the hidden attribute")
    }
}

func TestChatJSStaticContract(t *testing.T) {
    js, _ := os.ReadFile("../../web/static/chat.js")
    src := string(js)
    for _, want := range []string{
        "EventSource", "es.close()", "visualViewport", "studywords.chat.v1.",
        "crypto.randomUUID", "data-chat-proposal", "Last-Event-ID", "confirm(",
        "textContent", "generation", "data-chat-context", "data-chat-stop",
        "write_result_unknown",
    } { if !strings.Contains(src, want) { t.Fatalf("chat.js missing %q", want) } }
    if strings.Contains(src, "innerHTML") { t.Fatal("chat.js must render with textContent/createElement, not innerHTML") }
}

func TestChatCSSContract(t *testing.T) {
    css := readInputCSS(t)
    for _, want := range []string{
        ".chat-assistant", ".chat-panel", ".chat-bot", "env(safe-area-inset-bottom)",
        "prefers-reduced-motion", "max-height: 85dvh", "min-height: 44px",
    } { if !strings.Contains(css, want) { t.Fatalf("input.css missing %q", want) } }
}
```

`TestLayoutVersionsStaticAssets` 增加 `chat.js?v=` 断言。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/web -run 'TestChatMount|TestChatAIDisabled|TestChatJSStatic|TestChatCSS|TestLayoutVersions' -v`
Expected: FAIL。

- [ ] **Step 3: 实现模板、样式、handler 数据与 `chat.js`**

按接口块实现。`chat.js` 建议按职责拆成若干顶层函数（`initChat`、`openSession`、`sendMessage`、`followRun`、`renderMessage`、`renderProposal`、`loadHistory`、`loadOlderMessages`、`saveDraft`、`bootstrap`），注意：
- 任何来自服务端或模型文本只用 `textContent` 写入；用户输入也不进 `innerHTML`。
- `generation` 在切换会话、新对话、换号（检测 `data-chat-user` 变化）时递增；SSE `onmessage` 第一行比较事件所属 `run_id`/generation，过期直接 return。
- 流式状态只在 `[data-chat-status]` 播报状态变化，消息气泡不在 `aria-live` 区域。
- 发送 POST 与提案确认/取消 POST 都带 `X-CSRF-Token`；事件流 URL 来自响应 `events_url`，重试同理，不自行拼接旧 run。
- 手机面板在输入框 `focus` 与 `visualViewport` `resize` 时调整高度/滚动到输入框。

- [ ] **Step 4: 运行测试并提交**

Run: `make css && gofmt -w internal/web && go test ./internal/web ./web && go vet ./...`
Expected: PASS。

```bash
git add -A && git commit -m "feat: add the global AI assistant bot and chat panel UI"
```

---

### Task 15: 生产接线、配置与启动恢复

**Files:**
- Modify: `internal/config/config.go`（`ChatAgentMaxLLMCalls int`、`ChatAgentTimeout time.Duration`，env `CHAT_AGENT_MAX_LLM_CALLS` 默认 32、`CHAT_AGENT_TIMEOUT` 默认 10m；沿用 `positiveIntOr`/`durationOr` 与启动错误语义）
- Modify: `internal/config/config_test.go`
- Modify: `cmd/server/main.go`（构造共享 `toolregistry.Set`、`chat.Service`，启动标记中断运行，`buildWebOptions` 传递 `Chat`/`Tools`，报告 Agent 保持原样）
- Create: `cmd/server/chat_wiring_test.go`
- Modify: `cmd/server/report_wiring_test.go`（适配 `buildWebOptions` 新签名，保留原断言）
- Modify: `internal/web/server.go`（`Options.Tools` 传入 `mcpserver.Config`；`New` 中共享注册表）

**Interfaces:**
- Config 新增字段与默认值；`Load` 对非法值返回 `invalid CHAT_AGENT_MAX_LLM_CALLS` / `invalid CHAT_AGENT_TIMEOUT`。
- `main.go`：

```go
func newToolRegistry(cfg config.Config, st *store.Store, d toolregistry.Dictionary, now func() time.Time) *toolregistry.Set

func newChatService(cfg config.Config, st *store.Store, d toolregistry.Dictionary,
    tools *toolregistry.Set, now func() time.Time) (*chat.Service, error)
// 始终返回非 nil：AI 三项配置不全时 Agent/Topics 为 nil（历史可查可删、发送 503）；
// 配置完整时：
//   engine, err := agentruntime.New(agentruntime.Config{BaseURL: cfg.AIBaseURL, APIKey: cfg.AIAPIKey,
//       Model: cfg.AIModel, MaxLLMCalls: cfg.ChatAgentMaxLLMCalls, AppName: "kids-study-words"})
//   classifier := chat.NewClassifier(ai.New(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, 15*time.Second))
//   timeout := cfg.ChatAgentTimeout; staleAfter := max(15*time.Minute, timeout+5*time.Minute)
//   return chat.New(chat.Options{Store: st, Agent: engine, Topics: classifier, Tools: tools,
//       Location: cfg.Location, Now: now, Model: cfg.AIModel,
//       Timeout: timeout, RunStaleAfter: staleAfter, ProposalTTL: 10*time.Minute,
//       MaxModelCalls: cfg.ChatAgentMaxLLMCalls}), nil
```

- `buildWebOptions(cfg, st, d, version, exampleAI, reportAgent, roundSummary, chatService, tools)`（顺序固定；现有调用与测试同步更新）。
- `serve()`：`store.Open` 后立即调用 `recoverInterruptedRuns(ctx, st, time.Now())`（内部调用 `MarkInterruptedReportRuns` 与 `MarkInterruptedChatRuns`，错误只记录日志，不阻止启动）；构造 `tools := newToolRegistry(...)` 传入 `web.Options.Tools`（`web.New` 再传给 `mcpserver.Config{Tools: opts.Tools}`）与 `chat.Service`；`reportAgent` 保持原流程。
- `web.New`：`Options.Tools` 非 nil 时用于 `mcpserver.Config.Tools`；`s.chat = opts.Chat`；`s.chat != nil` 时调用 `s.chat.AttachRecall(s.recall)`；`s.chatAIEnabled()` 辅助方法放 `chat_handlers.go`（`s.chat != nil && s.chat.Enabled()`）。

- [ ] **Step 1: 写接线与配置测试**

```go
// internal/config/config_test.go
func TestChatAgentDefaultsAndValidation(t *testing.T) {
    cfg, err := config.Load(func(string) string { return "" })
    if err != nil || cfg.ChatAgentMaxLLMCalls != 32 || cfg.ChatAgentTimeout != 10*time.Minute {
        t.Fatalf("cfg=%+v err=%v", cfg, err)
    }
    for _, env := range []map[string]string{
        {"CHAT_AGENT_MAX_LLM_CALLS": "0"},
        {"CHAT_AGENT_MAX_LLM_CALLS": "abc"},
        {"CHAT_AGENT_TIMEOUT": "-1s"},
        {"CHAT_AGENT_TIMEOUT": "soon"},
    } {
        if _, err := config.Load(func(k string) string { return env[k] }); err == nil {
            t.Fatalf("expected error for %v", env)
        }
    }
}
```

```go
// cmd/server/chat_wiring_test.go
func TestNewChatServiceDisabledWithoutAI(t *testing.T)
// AI 配置缺任一项：service 非 nil、Enabled()==false；Send 返回 chat.ErrAIDisabled。
func TestNewChatServiceEnabledWithAI(t *testing.T)
// AI 三项齐全 + ChatAgentTimeout=2m + ChatAgentMaxLLMCalls=16：service 非 nil、Enabled()==true，
// 构造不联网（指向不可达地址也能返回）；RunStaleAfter() 返回 max(15m, 2m+5m)=15m；
// Timeout=20m 时 RunStaleAfter() 返回 25m。
func TestBuildWebOptionsCarriesChatAndTools(t *testing.T)
// buildWebOptions 传入 chat service 与 tools 后，opts.Chat/opts.Tools 非 nil。
func TestRecoverInterruptedRunsMarksChatRuns(t *testing.T)
// 用 store 直接造一个 running chat run；调用 recoverInterruptedRuns(ctx, st, now)；
// 断言 run 变 failed/interrupted（serve 调用同一 helper）。
```

同时更新 `report_wiring_test.go` 的 `buildWebOptions` 调用参数；保留全部报告接线断言。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/config ./cmd/server -run 'TestChat|TestBuildWebOptions|TestMainWiring' -v`
Expected: FAIL。

- [ ] **Step 3: 实现配置、main 与 web 接线**

- `config.go`：新增字段与解析；保持注释说明聊天与报告使用不同预算（聊天默认 32 次 / 10m，提案固定 10m）。
- `main.go`：新增 `newToolRegistry`、`newChatService`、`recoverInterruptedRuns`；`serve()` 构造 `tools` 在 `newReportAgent` 前后均可（用同一 `st/d/loc`）；`buildWebOptions` 新签名；`web.Options` 加 `Chat`、`Tools`。
- `server.go`：`Options` 定义、`New` 将 `opts.Tools` 传入 `mcpserver.Config`；若 `opts.Tools == nil` 保持 `mcpserver` 自建（现有 `mcpserver` 测试与未传 Tools 的 web 测试不受影响）。
- 确保 `go test ./...` 全绿，特别是 `cmd/server` 接线测试与 `internal/web` 全部既有测试。

- [ ] **Step 4: 全量验证并提交**

Run: `gofmt -w internal/config cmd/server internal/web && go vet ./... && go test ./... && go build ./...`
Expected: 全部 PASS。

```bash
git add -A && git commit -m "chore: wire chat service, shared tools, and startup recovery"
```

---

## 收尾检查

- 逐条对照设计文档「验收标准」四组（页面整合、会话与隔离、工具与话题、交互与恢复），确认每个条目都能在对应任务测试中找到断言。
- 确认 `git status` 工作区干净、计划文件位于 `docs/superpowers/plans/2026-12-15-menu-consolidation-and-ai-assistant.md`，并把文件作为评论附件交付给 Athena。