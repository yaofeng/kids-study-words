package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/chat"
)

func TestChatMountOnLoggedInPagesOnly(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent(""))
	body := tc.get("/lookup").Body.String()
	for _, want := range []string{`id="chat-assistant"`, `data-chat-user="parent"`, `data-chat-enabled="1"`, `data-chat-suggestion`, "用这个词造句", "考考我"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q", want)
		}
	}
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
		if !strings.Contains(nb, want) {
			t.Fatalf("notebook page missing %q", want)
		}
	}
	reports := tc.get("/reports").Body.String()
	if !strings.Contains(reports, "帮我看看最近哪些词不熟") {
		t.Fatal("report suggestions missing")
	}
}

func TestChatAIDisabledMountShowsNoticeState(t *testing.T) {
	tc := newAuthedTestClientWithOptions(t, func(o *Options) {
		o.Chat = chat.New(chat.Options{Store: o.Store, Location: time.UTC, Now: o.Now})
	})
	body := tc.get("/lookup").Body.String()
	if !strings.Contains(body, `data-chat-enabled="0"`) {
		t.Fatal("disabled state not marked")
	}
	if !strings.Contains(body, `data-chat-disabled>需要在设置中配置 AI 才能使用 AI 助理。`) {
		t.Fatal("disabled notice must be visible without the hidden attribute")
	}
}

func TestChatJSStaticContract(t *testing.T) {
	js, err := os.ReadFile("../../web/static/chat.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []string{
		"EventSource", "es.close()", "visualViewport", "studywords.chat.v1.",
		"crypto.randomUUID", "data-chat-proposal", "Last-Event-ID", "confirm(",
		"textContent", "generation", "data-chat-context", "data-chat-stop",
		"write_result_unknown",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("chat.js missing %q", want)
		}
	}
	if strings.Contains(src, "innerHTML") {
		t.Fatal("chat.js must render with textContent/createElement, not innerHTML")
	}
}

func TestChatCSSContract(t *testing.T) {
	data, err := os.ReadFile("../../web/static/input.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(data)
	for _, want := range []string{
		".chat-assistant", ".chat-panel", ".chat-bot", "env(safe-area-inset-bottom)",
		"prefers-reduced-motion", "max-height: 85dvh", "min-height: 44px",
		".chat-input-wrap", ".chat-icon-btn",
	} {
		if !strings.Contains(css, want) {
			t.Fatalf("input.css missing %q", want)
		}
	}
}

func TestChatJSMessageAndProposalRenderingContracts(t *testing.T) {
	js, err := os.ReadFile("../../web/static/chat.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if !strings.Contains(src, "ev.proposal_status || ev.status || \"pending\"") {
		t.Fatal("historical proposal blocks must read the persisted status field")
	}
	if !strings.Contains(src, "(messages || []).forEach(function (msg) {\n      resetAssistantBubble();") {
		t.Fatal("renderMessages must reset the assistant bubble between messages")
	}
}

func TestChatJSInteractionFixes(t *testing.T) {
	js, err := os.ReadFile("../../web/static/chat.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	if !strings.Contains(src, "renderMessageInto(fragment, msg)") || !strings.Contains(src, "renderMessageInto(messagesEl, msg)") {
		t.Fatal("history pagination must share renderMessageInto with renderMessages")
	}
	if strings.Contains(src, "bubble2") {
		t.Fatal("loadOlderMessages still has its own text-only renderer")
	}
	if !strings.Contains(src, "!ev.isComposing") {
		t.Fatal("Enter handling must ignore IME composition")
	}
	if !strings.Contains(src, "vv.offsetTop") || !strings.Contains(src, "panel.style.bottom") {
		t.Fatal("mobile keyboard handling must position the panel using visualViewport offset")
	}
}

func TestChatAssistantIconControlsAndInputActions(t *testing.T) {
	tc := newChatTestClient(t, newScriptedAgent(""))
	body := tc.get("/lookup").Body.String()
	partials, err := os.ReadFile("../../web/templates/partials.html")
	if err != nil {
		t.Fatal(err)
	}
	src := string(partials)
	for _, name := range []string{"icon_send", "icon_stop", "icon_new_chat", "icon_history"} {
		if !strings.Contains(src, `{{define "`+name+`"}}`) {
			t.Fatalf("partials.html missing icon template %s", name)
		}
	}
	for _, want := range []string{
		`data-chat-new aria-label="新对话" title="新对话"`,
		`data-chat-history-toggle aria-expanded="false" aria-controls="chat-history" aria-label="历史" title="历史"`,
		`<div class="chat-input-wrap">`,
		`class="chat-icon-btn chat-send-btn" type="submit" data-chat-send aria-label="发送" title="发送"`,
		`class="chat-icon-btn chat-stop-btn" type="button" data-chat-stop hidden aria-label="停止" title="停止"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("chat mount missing %q: %s", want, body)
		}
	}
	for _, forbidden := range []string{
		`data-chat-send>发送</button>`,
		`data-chat-stop hidden>停止</button>`,
		`>新对话</button>`,
		`>历史</button>`,
	} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("old text button still rendered: %q", forbidden)
		}
	}
	js, err := os.ReadFile("../../web/static/chat.js")
	if err != nil {
		t.Fatal(err)
	}
	jsSrc := string(js)
	for _, want := range []string{
		"sendBtn.hidden = busy",
		"stopBtn.hidden = !busy",
	} {
		if !strings.Contains(jsSrc, want) {
			t.Fatalf("chat.js missing state toggle %q", want)
		}
	}
}

func TestChatJSFailureHistoryAndExpiryFormat(t *testing.T) {
	js, err := os.ReadFile("../../web/static/chat.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []string{
		"function formatLocalClock(iso)",
		"date.getHours()",
		"date.getMinutes()",
		" 前确认",
		`block.type === "error"`,
		`showError(block.message || "回答失败，请稍后重试。", !!block.retryable, block.run_id || "", scope)`,
		`b.type === "tool" || b.type === "proposal" || b.type === "context" || b.type === "error"`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("chat.js missing %q", want)
		}
	}
	if strings.Contains(src, `ev.expires_at + " 过期"`) {
		t.Fatal("proposal expiry must not render the raw ISO string")
	}
}

func TestChatJSRetryButtonConsumedContract(t *testing.T) {
	js, err := os.ReadFile("../../web/static/chat.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(js)
	for _, want := range []string{
		"retryRun(runID, retryBtn)",
		"function retryRun(oldRunID, triggerBtn)",
		"triggerBtn.hidden = true",
		"triggerBtn.disabled = false",
		`res.data.status === "already_retried"`,
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("chat.js missing %q", want)
		}
	}
}
