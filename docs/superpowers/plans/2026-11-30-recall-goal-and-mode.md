# 回忆目标数量与双模式 实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 回忆一轮增加数量目标（20/40/60，到达自动进总结页）与两种作答模式（模式一·先选后看 = 现状；模式二·先看后选 = 先看词义再答题，答题即出下一词）。

**Architecture:** 扩展现有内存状态机 `recall.Manager`（State 增 Goal/Mode），选择项由 `/recall/{id}/start` 表单录入；`/answer`、`/next` 变为目标感知（到达即 Reset + 跳转现有 summary）；模式二新增 `/reveal` 接口下发词义、answer 记分后直接返回下一张卡。全部沿用服务端渲染 + htmx（`#recall-card` outerHTML 交换）。

**Tech Stack:** Go net/http + html/template + htmx；测试 `httptest`（`newAuthedTestClient` 风格）；版本号在仓库根 `.version` 文件。

**Spec:** docs/superpowers/specs/2026-11-30-recall-goal-and-mode-design.md

## Global Constraints

- 模式文案逐字使用：「模式一 · 先选后看」「模式二 · 先看后选」。
- goal 白名单 `{20, 40, 60}`，非法/空 → 默认 20；URL 参数额外允许 `0`（= 不限制，Begin 兜底轮次）。
- mode 白名单 `{1, 2}`，非法/空 → 默认 1。
- 数量按**已回答数**计：`Known + Unknown`（`State.Total()`）。
- 总结页模板、scope 选择逻辑、weight.go 权重算法不改。
- 反目标 1：模式二点击「显示词义」前，词义不得出现在任何响应体（源码/DOM）中。
- 反目标 2：模式一答完最后一个词必须仍显示词义结果页。
- 「结束本轮」按钮保留；现有测试全部保持通过。

## Review Focus

按最可能咬人的顺序（每条都在所属任务的测试中钉死）：

1. 表单 goal 被篡改（55 / -1 / abc）→ 静默回退默认 20，不报错不崩（Task 2/3 测试钉）。
2. 模式二卡片响应体在 reveal 前泄漏词义 → Task 4 断言 body 不含翻译。
3. 同一词重复 answer（双击/重放）→ 仍 409 且计数不重复（Task 4 测试钉）。
4. 无轮次直访 `GET /recall/{id}` → Begin 兜底轮次 Goal=0 不限、模式一，页面正常（Task 3 测试钉）。
5. HX-Redirect 跳总结页后旧轮必须已 Reset，不会带着旧计数继续（Task 3/4 各自断言）。

---

### Task 1: Manager 状态扩展（Goal / Mode / GoalReached）

**Files:**
- Modify: `internal/recall/manager.go`
- Modify: `internal/web/recall_scope.go`（仅 `handleRecallStartPost` 的 `Start` 调用点临时补 `0, 0` 两参，保证本任务结束时全仓可编译；Task 2 换成解析值）
- Test: `internal/recall/manager_test.go`

**Interfaces:**
- Produces（后续任务依赖的精确签名）:
  - `State` 新增字段 `Goal int`、`Mode int`
  - `func (m *Manager) Start(userID, notebookID int64, scope store.RecallScope, goal, mode int) State`（替换旧三参 Start）
  - `func (s State) GoalReached() bool` — `Goal > 0 && Total() >= Goal`
  - `func (s State) RevealMode() bool` — `Mode == 2`
  - `Begin` 兜底轮次保持 `Goal=0, Mode=0`（0 即不限/模式一语义）

- [ ] **Step 1: 写失败测试**（`manager_test.go` 追加）

```go
func TestManagerStoresGoalAndMode(t *testing.T) {
	m := NewManager()
	st := m.Start(1, 10, store.RecallScope{Kind: store.ScopeAll}, 40, 2)
	if st.Goal != 40 || st.Mode != 2 {
		t.Fatalf("state=%+v", st)
	}
}

func TestManagerGoalReached(t *testing.T) {
	m := NewManager()
	m.Start(1, 10, store.RecallScope{Kind: store.ScopeAll}, 2, 1)
	if _, err := m.Answer(1, 10, 1, true); err != nil {
		t.Fatal(err)
	}
	if st := m.Snapshot(1); st.GoalReached() {
		t.Fatalf("reached too early: %+v", st)
	}
	if _, err := m.Answer(1, 10, 2, false); err != nil {
		t.Fatal(err)
	}
	if st := m.Snapshot(1); !st.GoalReached() || st.RevealMode() {
		t.Fatalf("state=%+v", st)
	}
}

func TestManagerBeginHasNoGoal(t *testing.T) {
	m := NewManager()
	st := m.Begin(1, 10)
	if st.Goal != 0 || st.GoalReached() {
		t.Fatalf("state=%+v", st)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/recall/ -run 'TestManagerStoresGoalAndMode|TestManagerGoalReached|TestManagerBeginHasNoGoal' -v`
Expected: FAIL（编译错误：Start 参数不匹配 / 字段不存在）；同时旧的 `Start` 调用处（`manager_test.go` 其余用例如有）编译报错属预期。

- [ ] **Step 3: 实现** — `manager.go`：State 加 `Goal int`、`Mode int` 字段；`Start` 加两参并写入 State；新增 `GoalReached()`、`RevealMode()`（签名见上，单行实现）。`Begin` 不设值。`recall_scope.go` 的 `handleRecallStartPost` 中调用点改为 `s.recall.Start(currentUser(r).ID, nb.ID, scope, 0, 0)`（临时等价调用，Task 2 替换）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go build ./... && go test ./internal/recall/ -v`
Expected: PASS（全仓编译通过 = 调用点已同步；recall 包全绿）

- [ ] **Step 5: Commit**

```bash
git add internal/recall/ internal/web/recall_scope.go
git commit -m "feat: recall round goal and mode in manager state"
```

---

### Task 2: start 表单与 POST 解析（数量 / 模式）

**Files:**
- Modify: `web/templates/recall_start.html`（回忆范围 fieldset 之后、提交按钮之前加两组 fieldset）
- Modify: `internal/web/recall_scope.go`（`recallStartData` 加字段、`recallStartView` 设默认、`handleRecallStartPost` 解析并传参）
- Modify: `internal/web/recall_handlers.go`（`parseCount` 旁新增 `parseGoal`、`parseMode`）
- Test: `internal/web/recall_start_test.go`

**Interfaces:**
- Consumes: Task 1 的 `Start(userID, nb.ID, scope, goal, mode)`
- Produces:
  - `func parseGoal(raw string) int` — `"20"/"40"/"60"` 原样；`"0"` → 0；其余（含空、非法）→ 20
  - `func parseMode(raw string) int` — `"2"` → 2；其余 → 1
  - `recallStartData` 新增 `GoalSelected int`、`ModeSelected int`（`recallStartView` 默认 20 / 1）
  - 表单字段名 `goal`、`mode`（radio，name 固定）

- [ ] **Step 1: 写失败测试**（`recall_start_test.go` 追加）

```go
func TestRecallStartFormShowsGoalAndMode(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get(fmt.Sprintf("/recall/%d/start", tc.notebook.ID)).Body.String()
	for _, want := range []string{"回忆数量", "回忆模式", "模式一 · 先选后看", "模式二 · 先看后选", `name="goal" value="20" checked`, `name="mode" value="1" checked`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in body", want)
		}
	}
}

func TestRecallStartAcceptsGoalAndMode(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	resp := tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID),
		url.Values{"scope": {"all"}, "goal": {"40"}, "mode": {"2"}})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("code=%d body=%s", resp.Code, resp.Body.String())
	}
	if code := tc.get(resp.Header().Get("Location")).Code; code != http.StatusOK {
		t.Fatalf("card page code=%d", code)
	}
}
```

（`name="goal" value="20" checked` 的精确顺序以 Step 3 模板写法为准，两步保持一致即可。）

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/web/ -run 'TestRecallStartFormShowsGoalAndMode|TestRecallStartAcceptsGoalAndMode' -v`
Expected: FAIL（页面缺「回忆数量」等文案）

- [ ] **Step 3: 实现**

`recall_handlers.go`：

```go
// parseGoal whitelists the recall count choices from the start form and URLs.
func parseGoal(raw string) int {
	switch strings.TrimSpace(raw) {
	case "0":
		return 0
	case "20", "40", "60":
		n, _ := strconv.Atoi(strings.TrimSpace(raw))
		return n
	default:
		return 20
	}
}

// parseMode whitelists the recall mode; anything else falls back to mode 1.
func parseMode(raw string) int {
	if strings.TrimSpace(raw) == "2" {
		return 2
	}
	return 1
}
```

`recall_scope.go`：`recallStartData` 加 `GoalSelected int`、`ModeSelected int`；`recallStartView` 初始化 `GoalSelected: 20, ModeSelected: 1`；`handleRecallStartPost` 末尾改为：

```go
goal := parseGoal(r.PostForm.Get("goal"))
mode := parseMode(r.PostForm.Get("mode"))
s.recall.Start(currentUser(r).ID, nb.ID, scope, goal, mode)
```

`recall_start.html` 在范围 fieldset 后追加（保持现有 scope-option 样式类）：

```html
<fieldset class="scope-options">
  <legend class="field-label">回忆数量</legend>
  <label class="scope-option"><input type="radio" name="goal" value="20"{{if eq .GoalSelected 20}} checked{{end}}><span class="scope-name">20 个</span></label>
  <label class="scope-option"><input type="radio" name="goal" value="40"{{if eq .GoalSelected 40}} checked{{end}}><span class="scope-name">40 个</span></label>
  <label class="scope-option"><input type="radio" name="goal" value="60"{{if eq .GoalSelected 60}} checked{{end}}><span class="scope-name">60 个</span></label>
</fieldset>
<fieldset class="scope-options">
  <legend class="field-label">回忆模式</legend>
  <label class="scope-option"><input type="radio" name="mode" value="1"{{if eq .ModeSelected 1}} checked{{end}}><span class="scope-name">模式一 · 先选后看</span><span class="scope-count">先选认识 / 不认识，再看词义</span></label>
  <label class="scope-option"><input type="radio" name="mode" value="2"{{if eq .ModeSelected 2}} checked{{end}}><span class="scope-name">模式二 · 先看后选</span><span class="scope-count">先看词义，再选认识 / 不认识</span></label>
</fieldset>
```

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/web/ -run 'TestRecallStart' -v`
Expected: PASS（含既有 TestRecallStart* 全部）

- [ ] **Step 5: Commit**

```bash
git add web/templates/recall_start.html internal/web/recall_scope.go internal/web/recall_handlers.go internal/web/recall_start_test.go
git commit -m "feat: recall start form picks goal count and mode"
```

---

### Task 3: 目标感知（进度文案 + 模式一自动结束 + 兜底）

**Files:**
- Modify: `web/templates/partials.html`（`recall_progress` 文案）
- Modify: `internal/web/recall_handlers.go`（`summaryRedirectURL`、`redirectToSummary`、`nextWord` 抽取、`handleRecallNext`、`handleRecallEnd`、`handleRecallPage`）
- Test: `internal/web/recall_handlers_test.go`

**Interfaces:**
- Consumes: Task 1 `GoalReached`；Task 2 `parseGoal`
- Produces:
  - `func summaryRedirectURL(nb store.Notebook, st recall.State) string` — `/recall/{id}/summary?known=K&unknown=U&goal=G&mode=M&<scopeQuery>`
  - `func (s *Server) redirectToSummary(w http.ResponseWriter, r *http.Request, url string)` — 请求头 `HX-Request: true` 时置 `HX-Redirect` 响应头 + 200 空体；否则 303 + Location
  - `func (s *Server) nextWord(w http.ResponseWriter, r *http.Request, nb store.Notebook, userID int64) (*store.Word, recall.State, bool)` — 现 `handleRecallNext` 的选词体抽取（store 出错走 `s.fail` 并返回 false）
  - 进度模板文案：Goal>0 → `第 {{.State.Total}} / {{.State.Goal}} 词`；Goal=0 → `已回忆 {{.State.Total}} 词`

- [ ] **Step 1: 写失败测试**（`recall_handlers_test.go` 追加）

```go
func TestRecallProgressShowsGoal(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"40"}})
	// 首屏 Total=0；答完一题后片段里出现目标进度。
	body := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}).Body.String()
	if !strings.Contains(body, "第 1 / 40 词") {
		t.Fatalf("body=%s", body)
	}
}

func TestRecallStartInvalidGoalFallsBack(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"55"}})
	body := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}).Body.String()
	if !strings.Contains(body, "第 1 / 20 词") {
		t.Fatalf("body=%s", body)
	}
}

func TestRecallMode1AutoEndsAtGoal(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"2"}, "mode": {"1"}})
	_ = tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}})
	_ = tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(b.ID)}, "known": {"0"}})
	resp := tc.postForm(fmt.Sprintf("/recall/%d/next", tc.notebook.ID), url.Values{})
	redirect := resp.Header().Get("HX-Redirect")
	if !strings.Contains(redirect, "/summary") || !strings.Contains(redirect, "known=1&unknown=1") {
		t.Fatalf("redirect=%q", redirect)
	}
	// 旧轮必须已 Reset：直访卡片页得到全新兜底轮（无目标、0 词）。
	fresh := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if strings.Contains(fresh, "第 3 / 2 词") || !strings.Contains(fresh, "已回忆 0 词") {
		t.Fatalf("round not reset: %s", fresh)
	}
}

func TestRecallPageWithoutRoundFallsBack(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "已回忆 0 词") || !strings.Contains(body, "认识") {
		t.Fatalf("body=%s", body)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/web/ -run 'TestRecallProgressShowsGoal|TestRecallStartInvalidGoalFallsBack|TestRecallMode1AutoEndsAtGoal|TestRecallPageWithoutRoundFallsBack' -v`
Expected: FAIL（无「第 X / N 词」文案；/next 未带 HX-Redirect）

- [ ] **Step 3: 实现**

1. `recall_handlers.go`：新增 `summaryRedirectURL` 与 `redirectToSummary`（签名见上；`HX-Request` 判定 `r.Header.Get("HX-Request") == "true"`）。
2. `handleRecallNext`：先 `state := s.recall.Snapshot(userID)`，`state.GoalReached()` → `s.recall.Reset(userID)` + `redirectToSummary`（return）；否则用 `nextWord` 取词渲染（原逻辑搬进 `nextWord`）。
3. `handleRecallEnd`：URL 拼接改为 `summaryRedirectURL(nb, state)`（行为不变，多带 goal/mode 参数）。
4. `handleRecallPage`：`Begin` 后若 `state.GoalReached()` → `Reset` + `http.Redirect(..., summaryRedirectURL, 303)`。
5. `partials.html` 的 `recall_progress`：`<span>认识 {{.State.Known}} / {{.State.Total}}</span>` 替换为 `<span>{{if .State.Goal}}第 {{.State.Total}} / {{.State.Goal}} 词{{else}}已回忆 {{.State.Total}} 词{{end}}</span>`（计时器 span 不动）。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/web/ -v`
Expected: PASS（web 包全部，含既有 recall 用例；`TestRecallMode1AutoEndsAtGoal` 里 `known=1&unknown=1` 顺序依赖 summaryRedirectURL 的参数顺序，测试与实现一致即可）

- [ ] **Step 5: Commit**

```bash
git add web/templates/partials.html internal/web/recall_handlers.go internal/web/recall_handlers_test.go
git commit -m "feat: recall round auto-ends at goal count"
```

---

### Task 4: 模式二（reveal 接口 + 答题直出下一卡）

**Files:**
- Modify: `web/templates/partials.html`（`recall_card` 模式分支；新增 `recall_reveal` 片段）
- Modify: `internal/web/recall_handlers.go`（`handleRecallReveal`、`handleRecallAnswer` 模式分支）
- Modify: `internal/web/server.go`（路由 `POST /recall/{id}/reveal`，加在 answer 路由后）
- Test: `internal/web/recall_handlers_test.go`

**Interfaces:**
- Consumes: Task 1 `RevealMode`/`GoalReached`；Task 3 `nextWord`/`redirectToSummary`/`summaryRedirectURL`
- Produces:
  - `POST /recall/{id}/reveal`，表单字段 `word_id`；返回 `recall_reveal` 片段（不计数）
  - 模式二下 `POST /recall/{id}/answer`：记分后——达目标 → Reset + `redirectToSummary`；未达 → 返回 `recall_card` 片段（下一词）
  - `handleRecallReveal(w, r)`；`recallView` 复用（`Word` + `State`）

- [ ] **Step 1: 写失败测试**（`recall_handlers_test.go` 追加）

```go
func startMode2(t *testing.T, tc *testClient, goal string) {
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID),
		url.Values{"scope": {"all"}, "goal": {goal}, "mode": {"2"}})
}

func TestRecallMode2CardHidesMeaning(t *testing.T) {
	tc := newAuthedTestClient(t)
	tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	startMode2(t, tc, "2")
	body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	if !strings.Contains(body, "显示词义") || strings.Contains(body, "苹果") {
		t.Fatalf("card leaks or missing reveal button: %s", body)
	}
}

func TestRecallMode2RevealShowsMeaningWithoutCounting(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	startMode2(t, tc, "2")
	body := tc.postForm(fmt.Sprintf("/recall/%d/reveal", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}}).Body.String()
	if !strings.Contains(body, "苹果") || !strings.Contains(body, "不认识") || strings.Contains(body, "第 1 次") {
		t.Fatalf("reveal body=%s", body)
	}
}

func TestRecallMode2AnswerAdvancesCard(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	_ = tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	startMode2(t, tc, "2")
	body := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID),
		url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}).Body.String()
	if !strings.Contains(body, "显示词义") || strings.Contains(body, "第 1 次") {
		t.Fatalf("should land on next card: %s", body)
	}
}

func TestRecallMode2AutoEndsAtGoal(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	b := tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	startMode2(t, tc, "2")
	_ = tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}})
	resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(b.ID)}, "known": {"0"}})
	if redirect := resp.Header().Get("HX-Redirect"); !strings.Contains(redirect, "/summary") {
		t.Fatalf("redirect=%q", redirect)
	}
	if body := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String(); !strings.Contains(body, "已回忆 0 词") {
		t.Fatalf("round not reset: %s", body)
	}
}

func TestRecallMode2DoubleAnswerConflict(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	_ = tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	startMode2(t, tc, "2")
	_ = tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}})
	if resp := tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}}); resp.Code != http.StatusConflict {
		t.Fatalf("code=%d", resp.Code)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/web/ -run 'TestRecallMode2' -v`
Expected: FAIL（无 reveal 路由 404 / 卡片无「显示词义」）

- [ ] **Step 3: 实现**

1. `partials.html` `recall_card`：`{{if .Word}}` 内，现 `recall-actions` div 改为分支——`{{if .State.RevealMode}}` 渲染单词行后接：

```html
<div class="recall-actions">
  <button class="btn btn-primary btn-block" type="button"
          hx-post="/recall/{{$.Notebook.ID}}/reveal"
          hx-vals='{"word_id":"{{.Word.ID}}"}'
          hx-target="#recall-card" hx-swap="outerHTML">显示词义</button>
</div>
```

`{{else}}` 保留现「不认识/认识」两个按钮，`{{end}}` 收尾。
2. `partials.html` 新增 `recall_reveal` 片段：`<article class="recall-card recall-answer" id="recall-card">` 内依次 `recall_progress`、单词行（`data-speak` 同模式一）、`word-phonetic`、`translation-lines`、`recall-actions`（「不认识」「认识」两按钮，`hx-post /answer`、`hx-vals` 与模式一完全一致）。不含星级 / 例句 / 「第 N 次回忆」。
3. `server.go` 路由：`mux.HandleFunc("POST /recall/{id}/reveal", s.handleRecallReveal)`。
4. `recall_handlers.go`：

```go
// handleRecallReveal shows the meaning for reveal-mode without counting.
func (s *Server) handleRecallReveal(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	wordID, ok := parseID(r.PostForm.Get("word_id"))
	if !ok {
		http.Error(w, "缺少单词", http.StatusBadRequest)
		return
	}
	word, err := s.store.WordByID(r.Context(), nb.ID, wordID)
	if errors.Is(err, store.ErrNotFound) {
		s.renderError(w, r, http.StatusNotFound, "单词不存在。")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	state := s.recall.Snapshot(currentUser(r).ID)
	_ = s.renderer.fragment(w, http.StatusOK, "recall_reveal", recallView{Notebook: nb, Word: &word, State: state})
}
```

5. `handleRecallAnswer` 在 `AnswerWord` 成功后、渲染 `recall_answer` 前插入模式分支：

```go
if state.RevealMode() {
	if state.GoalReached() {
		s.recall.Reset(userID)
		s.redirectToSummary(w, r, summaryRedirectURL(nb, state))
		return
	}
	next, st, ok := s.nextWord(w, r, nb, userID)
	if !ok {
		return
	}
	_ = s.renderer.fragment(w, http.StatusOK, "recall_card", recallView{
		Notebook: nb, Word: next, State: st,
		ChangeScopeURL: changeScopeURL(nb.ID, st.Scope), NotebookEmpty: nb.WordCount == 0,
	})
	return
}
```

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/web/ -v`
Expected: PASS（全包；模式一既有用例不受分支影响）

- [ ] **Step 5: Commit**

```bash
git add web/templates/partials.html internal/web/recall_handlers.go internal/web/server.go internal/web/recall_handlers_test.go
git commit -m "feat: recall mode 2 reveals meaning then answers advance"
```

---

### Task 5: 再来一轮沿用数量与模式（summary / restart / end）

**Files:**
- Modify: `internal/web/recall_handlers.go`（`handleRecallSummary` 解析 goal/mode 进 RestartURL；`handleRecallRestart` 解析并 Start）
- Test: `internal/web/recall_handlers_test.go`

**Interfaces:**
- Consumes: Task 2 `parseGoal`/`parseMode`；Task 3 `summaryRedirectURL`（已带 goal/mode）
- Produces:
  - `handleRecallSummary`：query `goal`、`mode` → `RestartURL = /recall/{id}/restart?<scope>&goal=G&mode=M`（缺省/非法 goal → 20、mode → 1；总结页展示不变）
  - `handleRecallRestart`：query `goal`、`mode` → `s.recall.Start(userID, nb.ID, scope, parseGoal(...), parseMode(...))`（两处早退空范围路径行为不变）

- [ ] **Step 1: 写失败测试**（`recall_handlers_test.go` 追加）

```go
func TestRecallSummaryRestartCarriesGoalAndMode(t *testing.T) {
	tc := newAuthedTestClient(t)
	a := tc.seedWord(tc.notebook.ID, "apple", "n. 苹果")
	_ = tc.seedWord(tc.notebook.ID, "pear", "n. 梨")
	tc.postForm(fmt.Sprintf("/recall/%d/start", tc.notebook.ID), url.Values{"scope": {"all"}, "goal": {"60"}, "mode": {"2"}})
	_ = tc.postForm(fmt.Sprintf("/recall/%d/answer", tc.notebook.ID), url.Values{"word_id": {fmt.Sprint(a.ID)}, "known": {"1"}})
	resp := tc.postForm(fmt.Sprintf("/recall/%d/end", tc.notebook.ID), url.Values{})
	if resp.Code != http.StatusSeeOther {
		t.Fatalf("end code=%d", resp.Code)
	}
	summaryURL := resp.Header().Get("Location")
	if !strings.Contains(summaryURL, "goal=60") || !strings.Contains(summaryURL, "mode=2") {
		t.Fatalf("summary url=%q", summaryURL)
	}
	body := tc.get(summaryURL).Body.String()
	restartIdx := strings.Index(body, "/restart?")
	if restartIdx < 0 || !strings.Contains(body[restartIdx:restartIdx+120], "goal=60") {
		t.Fatalf("restart link missing goal: %s", body)
	}
	// 走「再来一轮」后轮次保持 60 / 模式二。
	restartURL := "/recall/" + fmt.Sprint(tc.notebook.ID) + "/restart?scope=all&goal=60&mode=2"
	if resp := tc.get(restartURL); resp.Code != http.StatusSeeOther {
		t.Fatalf("restart code=%d", resp.Code)
	}
	card := tc.get(fmt.Sprintf("/recall/%d", tc.notebook.ID)).Body.String()
	// 「第 0 / 60 词」同时证明 goal=60 与模式二（显示词义按钮）都沿用成功。
	if !strings.Contains(card, "显示词义") || !strings.Contains(card, "第 0 / 60 词") {
		t.Fatalf("card=%s", card)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

Run: `go test ./internal/web/ -run TestRecallSummaryRestartCarriesGoalAndMode -v`
Expected: FAIL（summary URL 无 goal/mode 参数）

- [ ] **Step 3: 实现** — `handleRecallSummary` 在构造 `RestartURL` 前解析 `goal := parseGoal(r.URL.Query().Get("goal"))`、`mode := parseMode(r.URL.Query().Get("mode"))`，RestartURL 改为 `"/recall/" + id + "/restart?" + scopeQuery(scope).Encode() + "&goal=" + strconv.Itoa(goal) + "&mode=" + strconv.Itoa(mode)`；`handleRecallRestart` 末尾 `s.recall.Start(userID, nb.ID, scope, parseGoal(r.URL.Query().Get("goal")), parseMode(r.URL.Query().Get("mode")))`。

- [ ] **Step 4: 跑测试确认通过**

Run: `go test ./internal/web/ -v`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/web/recall_handlers.go internal/web/recall_handlers_test.go
git commit -m "feat: recall restart keeps goal and mode"
```

---

### Task 6: 全量验证 + 版本号 1.4.0

**Files:**
- Modify: `.version`（`1.3.1` → `1.4.0`）

**Interfaces:**
- Consumes: 全部前序任务；`version_test.go` 从 `.version` 读值断言（无需改）

- [ ] **Step 1: 全量验证**

Run: `make test && go vet ./...`
Expected: 全部 PASS、vet 无告警

- [ ] **Step 2: 手工冒烟（真实渲染）**

Run: 临时实例（`PORT=18099 DATA_DIR=/tmp/... go run ./cmd/server`）+ ego-browser 移动视口：start 页两组新单选可见；模式二卡片只有「显示词义」且源码无词义；reveal 后答题直出下一卡；答满目标跳总结页。截图确认样式无破版。
Expected: 流程与设计一致

- [ ] **Step 3: 更新版本号**

`.version` 内容改为 `1.4.0`（minor：新功能）。

Run: `go test ./... -run TestVersion -v && make build`
Expected: PASS / 构建成功

- [ ] **Step 4: Commit**

```bash
git add .version
git commit -m "release: 1.4.0"
```
