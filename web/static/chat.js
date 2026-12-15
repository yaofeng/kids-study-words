// Global AI English-learning assistant: floating bot, chat panel, persistent
// multi-session history, SSE streaming, proposals and local drafts.
(function () {
  "use strict";

  var STORAGE_PREFIX = "studywords.chat.v1.";
  var root = document.getElementById("chat-assistant");

  function clearOtherUsers(currentUser) {
    if (!window.localStorage) return;
    var keep = STORAGE_PREFIX + currentUser + ".";
    var remove = [];
    for (var i = 0; i < window.localStorage.length; i++) {
      var key = window.localStorage.key(i);
      if (key && key.indexOf(STORAGE_PREFIX) === 0 && key.indexOf(keep) !== 0) {
        remove.push(key);
      }
    }
    remove.forEach(function (key) { window.localStorage.removeItem(key); });
  }

  if (!root) {
    clearOtherUsers("\u0000none");
    return;
  }

  root.hidden = false;

  var state = {
    user: root.getAttribute("data-chat-user") || "",
    enabled: root.getAttribute("data-chat-enabled") === "1",
    listURL: root.getAttribute("data-chat-list-url") || "/api/chat/sessions",
    sendURL: root.getAttribute("data-chat-send-url") || "/api/chat/messages",
    sessionID: null,
    runID: null,
    generation: 0,
    busy: false,
    es: null,
    lastSeq: {},
    nextCursor: "",
    hasMore: false,
    nextBefore: 0,
    loadingOlder: false,
    historyOpen: false,
    context: null,
    proposals: {},
    lastAssistantEl: null,
    lastAssistantRaw: ""
  };

  clearOtherUsers(state.user);

  var bot = root.querySelector("[data-chat-toggle]");
  var panel = root.querySelector("#chat-panel");
  var titleEl = root.querySelector("[data-chat-title]");
  var messagesEl = root.querySelector("[data-chat-messages]");
  var statusEl = root.querySelector("[data-chat-status]");
  var inputEl = root.querySelector("[data-chat-input]");
  var formEl = root.querySelector("[data-chat-form]");
  var sendBtn = root.querySelector("[data-chat-send]");
  var stopBtn = root.querySelector("[data-chat-stop]");
  var newBtn = root.querySelector("[data-chat-new]");
  var historyToggle = root.querySelector("[data-chat-history-toggle]");
  var historyEl = root.querySelector("[data-chat-history]");
  var historyList = root.querySelector("[data-chat-history-list]");
  var historyMore = root.querySelector("[data-chat-history-more]");
  var suggestionsEl = root.querySelector("[data-chat-suggestions]");
  var contextEl = root.querySelector("[data-chat-context]");
  var closeBtn = root.querySelector("[data-chat-close]");
  var disabledEl = root.querySelector("[data-chat-disabled]");

  var contextRemove = contextEl ? contextEl.querySelector("[data-chat-context-remove]") : null;
  if (contextEl) {
    state.context = {
      kind: contextEl.getAttribute("data-kind") || "",
      id: Number(contextEl.getAttribute("data-id") || "0"),
      label: contextEl.textContent || ""
    };
  }

  function csrfToken() {
    var raw = document.body.getAttribute("hx-headers");
    if (!raw) return "";
    try {
      var parsed = JSON.parse(raw);
      return parsed["X-CSRF-Token"] || "";
    } catch (err) {
      return "";
    }
  }

  function requestJSON(url, method, payload) {
    var opts = {
      method: method || "GET",
      credentials: "same-origin",
      headers: { "X-CSRF-Token": csrfToken() }
    };
    if (payload !== undefined) {
      opts.headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(payload);
    }
    return fetch(url, opts).then(function (resp) {
      if (resp.status === 204) return { ok: resp.ok, status: resp.status, data: null };
      return resp.json().then(function (data) {
        return { ok: resp.ok, status: resp.status, data: data };
      }).catch(function () {
        return { ok: resp.ok, status: resp.status, data: null };
      });
    });
  }

  function newIdempotencyKey() {
    if (window.crypto && typeof window.crypto.randomUUID === "function") {
      return window.crypto.randomUUID();
    }
    return "k-" + Date.now() + "-" + Math.random().toString(36).slice(2);
  }

  function storageGet(key) {
    try { return window.localStorage.getItem(STORAGE_PREFIX + state.user + "." + key); }
    catch (err) { return null; }
  }

  function storageSet(key, value) {
    try {
      if (value === null || value === undefined || value === "") {
        window.localStorage.removeItem(STORAGE_PREFIX + state.user + "." + key);
      } else {
        window.localStorage.setItem(STORAGE_PREFIX + state.user + "." + key, value);
      }
    } catch (err) { /* private mode */ }
  }

  function draftKey() {
    return "draft." + (state.sessionID || "new");
  }

  function saveDraft() {
    storageSet(draftKey(), inputEl.value);
  }

  function loadDraft() {
    inputEl.value = storageGet(draftKey()) || "";
  }

  function setCurrentSession(id) {
    state.sessionID = id;
    storageSet("current", id || "");
  }

  function setStatus(text) {
    if (statusEl) statusEl.textContent = text || "";
  }

  function setBusy(busy) {
    state.busy = busy;
    if (stopBtn) stopBtn.hidden = !busy;
    if (sendBtn) {
      sendBtn.hidden = busy;
      sendBtn.disabled = !state.enabled;
    }
  }

  function closeStream() {
    if (state.es) {
      state.es.close();
      state.es = null;
    }
  }

  function resetAssistantBubble() {
    state.lastAssistantEl = null;
    state.lastAssistantRaw = "";
  }

  function ensureAssistantBubble(target) {
    var scope = target || messagesEl;
    if (state.lastAssistantEl) return state.lastAssistantEl;
    var bubble = document.createElement("div");
    bubble.className = "chat-message assistant chat-markdown";
    scope.appendChild(bubble);
    if (scope === messagesEl) messagesEl.scrollTop = messagesEl.scrollHeight;
    state.lastAssistantEl = bubble;
    state.lastAssistantRaw = "";
    return bubble;
  }

  function appendAssistantText(text, target) {
    if (!text) return;
    var bubble = ensureAssistantBubble(target);
    state.lastAssistantRaw += text;
    if (window.ChatMarkdown && typeof window.ChatMarkdown.renderInto === "function") {
      window.ChatMarkdown.renderInto(bubble, state.lastAssistantRaw);
    } else {
      bubble.textContent = state.lastAssistantRaw;
    }
    if (!target || target === messagesEl) messagesEl.scrollTop = messagesEl.scrollHeight;
  }

  function renderUserMessage(text, contextLabel, target) {
    var scope = target || messagesEl;
    var bubble = document.createElement("div");
    bubble.className = "chat-message user";
    var content = text;
    if (contextLabel) content = "[" + contextLabel + "]\n" + text;
    bubble.textContent = content;
    scope.appendChild(bubble);
    if (scope === messagesEl) messagesEl.scrollTop = messagesEl.scrollHeight;
  }

  function renderToolStatus(ev, target) {
    var scope = target || messagesEl;
    var chips = scope.querySelectorAll('[data-chat-tool="' + (ev.tool || "") + '"]');
    var chip = chips.length ? chips[chips.length - 1] : null;
    if (!chip || ev.state === "running") {
      chip = document.createElement("div");
      chip.className = "chat-tool-status";
      chip.setAttribute("data-chat-tool", ev.tool || "");
      scope.appendChild(chip);
    }
    chip.textContent = ev.label || "";
    chip.className = "chat-tool-status" +
      (ev.state === "done" ? " is-done" : "") +
      (ev.state === "failed" ? " is-failed" : "");
    if (scope === messagesEl) messagesEl.scrollTop = messagesEl.scrollHeight;
  }

  function proposalCard(proposalID, target) {
    var scope = target || messagesEl;
    var existing = scope.querySelector('[data-chat-proposal="' + proposalID + '"]');
    if (existing) return existing;
    var card = document.createElement("div");
    card.className = "chat-proposal";
    card.setAttribute("data-chat-proposal", proposalID);
    var subject = document.createElement("div");
    subject.className = "chat-proposal-subject";
    card.appendChild(subject);
    var change = document.createElement("div");
    change.className = "chat-proposal-change";
    card.appendChild(change);
    var impact = document.createElement("div");
    impact.className = "chat-proposal-impact";
    card.appendChild(impact);
    var actions = document.createElement("div");
    actions.className = "chat-proposal-actions";
    card.appendChild(actions);
    var status = document.createElement("div");
    status.className = "chat-proposal-status";
    card.appendChild(status);
    scope.appendChild(card);
    return card;
  }

  function proposalURL(proposalID, action) {
    return "/api/chat/proposals/" + encodeURIComponent(proposalID) + "/" + action;
  }

  function formatLocalClock(iso) {
    if (!iso) return "";
    var date = new Date(iso);
    if (isNaN(date.getTime())) return "";
    var hours = String(date.getHours());
    var minutes = String(date.getMinutes());
    if (hours.length < 2) hours = "0" + hours;
    if (minutes.length < 2) minutes = "0" + minutes;
    return hours + ":" + minutes;
  }

  function updateProposalCard(ev, target) {
    if (!ev.proposal_id) return;
    var card = proposalCard(ev.proposal_id, target);
    var subject = card.querySelector(".chat-proposal-subject");
    var change = card.querySelector(".chat-proposal-change");
    var impact = card.querySelector(".chat-proposal-impact");
    var actions = card.querySelector(".chat-proposal-actions");
    var status = card.querySelector(".chat-proposal-status");
    if (ev.subject) subject.textContent = ev.subject;
    if (ev.change) change.textContent = ev.change;
    if (typeof ev.impact === "number") impact.textContent = "影响 " + ev.impact + " 项";
    var proposalState = ev.proposal_status || ev.status || "pending";
    if (proposalState === "pending" && !actions.hasChildNodes()) {
      var confirmBtn = document.createElement("button");
      confirmBtn.type = "button";
      confirmBtn.className = "btn btn-primary btn-small";
      confirmBtn.textContent = "确认";
      confirmBtn.addEventListener("click", function () {
        decideProposal(ev.proposal_id, "confirm", card);
      });
      var cancelBtn = document.createElement("button");
      cancelBtn.type = "button";
      cancelBtn.className = "btn btn-small";
      cancelBtn.textContent = "取消";
      cancelBtn.addEventListener("click", function () {
        decideProposal(ev.proposal_id, "cancel", card);
      });
      actions.appendChild(confirmBtn);
      actions.appendChild(cancelBtn);
    }
    if (ev.expires_at && proposalState === "pending") {
      var expiry = formatLocalClock(ev.expires_at);
      status.textContent = expiry ? "等待确认（" + expiry + " 前确认）" : "等待确认";
    } else {
      var labels = {
        pending: "等待确认",
        confirmed: "已确认，正在处理",
        executing: "正在处理",
        executed: "已完成",
        failed: "执行失败",
        canceled: "已取消",
        expired: "已过期",
        invalidated: "已失效",
        unknown: "结果未知"
      };
      status.textContent = (labels[proposalState] || proposalState) + (ev.result ? "：" + ev.result : "");
    }
    if (proposalState !== "pending") {
      var buttons = actions.querySelectorAll("button");
      for (var i = 0; i < buttons.length; i++) buttons[i].disabled = true;
    }
    if (!target || target === messagesEl) messagesEl.scrollTop = messagesEl.scrollHeight;
  }

  function decideProposal(proposalID, action, card) {
    requestJSON(proposalURL(proposalID, action), "POST", {}).then(function (res) {
      var status = card ? card.querySelector(".chat-proposal-status") : null;
      if (res.ok && res.data) {
        if (status) status.textContent = res.data.status === "canceled" ? "已取消" : "已确认";
        var buttons = card ? card.querySelectorAll("button") : [];
        for (var i = 0; i < buttons.length; i++) buttons[i].disabled = true;
        return;
      }
      var message = (res.data && res.data.message) || "这个操作已经处理过了。";
      if (status) status.textContent = message;
      var buttons2 = card ? card.querySelectorAll("button") : [];
      for (var j = 0; j < buttons2.length; j++) buttons2[j].disabled = true;
    }).catch(function () {
      if (card) {
        var status2 = card.querySelector(".chat-proposal-status");
        if (status2) status2.textContent = "网络异常，请稍后重试。";
      }
    });
  }

  function renderBlock(block, target) {
    if (!block || !block.type) return;
    var scope = target || messagesEl;
    if (block.type === "text") {
      appendAssistantText(block.text || "", scope);
    } else if (block.type === "tool") {
      renderToolStatus({ tool: block.tool, label: block.label, state: block.ok === false ? "failed" : "done" }, scope);
    } else if (block.type === "proposal") {
      updateProposalCard(block, scope);
    } else if (block.type === "context") {
      var note = document.createElement("div");
      note.className = "chat-message context-note";
      note.textContent = block.label || "";
      if (block.label) scope.appendChild(note);
    } else if (block.type === "error") {
      showError(block.message || "回答失败，请稍后重试。", !!block.retryable, block.run_id || "", scope);
    }
  }

  function renderMessageInto(target, msg) {
    resetAssistantBubble();
    var blocks = msg.blocks || [];
    if (msg.role === "user") {
      var text = "";
      var label = "";
      blocks.forEach(function (b) {
        if (b.type === "text") text += b.text || "";
        if (b.type === "context") label = b.label || "";
      });
      renderUserMessage(text, label, target);
    } else {
      blocks.forEach(function (b) {
        if (b.type === "text") renderBlock({ type: "text", text: b.text }, target);
        else if (b.type === "tool" || b.type === "proposal" || b.type === "context" || b.type === "error") renderBlock(b, target);
      });
    }
    resetAssistantBubble();
  }

  function renderMessages(messages) {
    messagesEl.textContent = "";
    resetAssistantBubble();
    state.proposals = {};
    (messages || []).forEach(function (msg) {
      resetAssistantBubble();
      renderMessageInto(messagesEl, msg);
    });
    if (messagesEl.lastChild) resetAssistantBubble();
  }

  function refreshSession(keepStream) {
    if (!state.sessionID) return Promise.resolve();
    var gen = state.generation;
    return requestJSON(state.listURL + "/" + encodeURIComponent(state.sessionID), "GET").then(function (res) {
      if (gen !== state.generation) return;
      if (!res.ok || !res.data) {
        if (res.status === 404) {
          setCurrentSession(null);
          newConversation();
        }
        return;
      }
      if (state.es && !keepStream) closeStream();
      if (res.data.session && res.data.session.title && titleEl) titleEl.textContent = res.data.session.title;
      renderMessages(res.data.messages || []);
      state.hasMore = !!res.data.has_more;
      state.nextBefore = res.data.next_before || 0;
      if (res.data.active_run && !keepStream) {
        followRun(res.data.active_run.events_url, res.data.active_run.run_id, 0);
      }
    });
  }

  function showError(message, retryable, runID, target) {
    var scope = target || messagesEl;
    var box = document.createElement("div");
    box.className = "chat-error";
    var text = document.createElement("span");
    text.textContent = message || "出了点问题，请稍后重试。";
    box.appendChild(text);
    if (retryable && state.sessionID && runID) {
      var retryBtn = document.createElement("button");
      retryBtn.type = "button";
      retryBtn.className = "btn btn-small";
      retryBtn.textContent = "重试";
      retryBtn.addEventListener("click", function () {
        retryRun(runID, retryBtn);
      });
      box.appendChild(retryBtn);
    }
    scope.appendChild(box);
    if (scope === messagesEl) messagesEl.scrollTop = messagesEl.scrollHeight;
  }

  function retryRun(oldRunID, triggerBtn) {
    if (!state.sessionID) return;
    if (triggerBtn) triggerBtn.disabled = true;
    var gen = state.generation;
    var sid = state.sessionID;
    var url = "/api/chat/sessions/" + encodeURIComponent(sid) + "/runs/" + encodeURIComponent(oldRunID) + "/retry";
    requestJSON(url, "POST", { idempotency_key: newIdempotencyKey() }).then(function (res) {
      if (gen !== state.generation) return;
      if (!res.ok || !res.data) {
        if (triggerBtn) {
          if (res.data && res.data.status === "already_retried") {
            triggerBtn.hidden = true;
          } else {
            triggerBtn.disabled = false;
          }
        }
        var message = (res.data && res.data.message) || "暂时不能重试。";
        showError(message, false, null);
        return;
      }
      if (triggerBtn) {
        triggerBtn.disabled = true;
        triggerBtn.hidden = true;
      }
      setBusy(true);
      setStatus("正在回答");
      followRun(res.data.events_url, res.data.run_id, 0);
    }).catch(function () {
      if (triggerBtn) triggerBtn.disabled = false;
      showError("网络异常，请稍后重试。", true, oldRunID);
    });
  }

  function observeEvent(ev, runID, gen) {
    if (gen !== state.generation) return;
    if (runID && state.runID && runID !== state.runID) return;
    var seq = ev.seq || 0;
    var key = runID || state.runID || "run";
    if (seq && state.lastSeq[key] && seq <= state.lastSeq[key]) return;
    if (seq) state.lastSeq[key] = seq;
    switch (ev.type) {
      case "text_delta":
        appendAssistantText(ev.text || "");
        break;
      case "tool_status":
        renderToolStatus(ev);
        break;
      case "proposal":
        updateProposalCard(ev);
        break;
      case "done":
        closeStream();
        setBusy(false);
        setStatus("回答完成");
        refreshSession(false);
        break;
      case "canceled":
        closeStream();
        setBusy(false);
        setStatus("已停止");
        refreshSession(false);
        break;
      case "error":
        closeStream();
        setBusy(false);
        setStatus("回答失败");
        if (ev.code === "write_result_unknown") {
          showError(ev.message || "上一次的操作结果还不确定，暂时不能重试。请刷新确认后再试。", false, null);
        } else {
          showError(ev.message || "AI 暂时没有响应，请稍后重试。", !!ev.retryable, runID || state.runID);
        }
        break;
      default:
        break;
    }
  }

  function followRun(eventsURL, runID, after) {
    closeStream();
    resetAssistantBubble();
    state.runID = runID;
    state.lastSeq[runID] = after || 0;
    var gen = state.generation;
    if (!eventsURL) return;
    if (!after && eventsURL.indexOf("?") < 0) {
      // Protocol requires no framing change; EventSource reconnects with
      // Last-Event-ID automatically after a transient disconnect.
    }
    var es = new EventSource(eventsURL + (after ? (eventsURL.indexOf("?") >= 0 ? "&" : "?") + "after=" + after : ""));
    state.es = es;
    es.onmessage = function (message) {
      if (gen !== state.generation) return;
      var ev;
      try { ev = JSON.parse(message.data); } catch (err) { return; }
      observeEvent(ev, runID, gen);
    };
    es.onerror = function () {
      if (gen !== state.generation) return;
      if (es.readyState !== EventSource.CLOSED) {
        setStatus("连接中断，正在重连…");
      }
    };
  }

  function sendMessage(text) {
    text = (text || "").trim();
    if (!text) return;
    if (!state.enabled) {
      if (disabledEl) disabledEl.hidden = false;
      setStatus("需要在设置中配置 AI 才能使用 AI 助理。");
      return;
    }
    if (state.busy) return;
    var contextLabel = state.context ? state.context.label : "";
    renderUserMessage(text, contextLabel);
    inputEl.value = "";
    storageSet(draftKey(), "");
    var contextPayload = state.context ? { kind: state.context.kind, id: state.context.id } : undefined;
    setBusy(true);
    setStatus("正在回答");
    var gen = state.generation;
    var payload = {
      session_id: state.sessionID || "",
      text: text,
      idempotency_key: newIdempotencyKey()
    };
    if (contextPayload) payload.context = contextPayload;
    requestJSON(state.sendURL, "POST", payload).then(function (res) {
      if (gen !== state.generation) return;
      if (!res.ok || !res.data) {
        setBusy(false);
        inputEl.value = text;
        storageSet(draftKey(), text);
        showError((res.data && res.data.message) || "发送失败，请稍后重试。", false, null);
        return;
      }
      setCurrentSession(res.data.session_id);
      if (res.data.title && titleEl) titleEl.textContent = res.data.title;
      state.runID = res.data.run_id;
      followRun(res.data.events_url, res.data.run_id, 0);
    }).catch(function () {
      if (gen !== state.generation) return;
      setBusy(false);
      inputEl.value = text;
      storageSet(draftKey(), text);
      showError("网络异常，请稍后重试。", false, null);
    });
  }

  function stopRun() {
    if (!state.sessionID || !state.runID) return;
    var sid = state.sessionID;
    var rid = state.runID;
    var url = state.listURL + "/" + encodeURIComponent(sid) + "/runs/" + encodeURIComponent(rid) + "/cancel";
    requestJSON(url, "POST", {}).then(function (res) {
      closeStream();
      setBusy(false);
      setStatus("已停止");
      refreshSession(false);
    });
  }

  function newConversation() {
    closeStream();
    state.generation++;
    state.runID = null;
    resetAssistantBubble();
    setCurrentSession(null);
    messagesEl.textContent = "";
    if (titleEl) titleEl.textContent = "新对话";
    state.hasMore = false;
    state.nextBefore = 0;
    setBusy(false);
    setStatus("");
    loadDraft();
  }

  function openSession(sessionID) {
    closeStream();
    state.generation++;
    state.runID = null;
    resetAssistantBubble();
    setCurrentSession(sessionID);
    if (historyEl) historyEl.hidden = true;
    state.historyOpen = false;
    if (historyToggle) historyToggle.setAttribute("aria-expanded", "false");
    refreshSession(false).then(function () {
      loadDraft();
      if (!inputEl.value) {
        var draft = storageGet(draftKey());
        if (draft) inputEl.value = draft;
      }
    });
  }

  function renameSession(sessionID, currentTitle) {
    var next = window.prompt("给这个对话起个名字", currentTitle || "");
    if (next === null) return;
    var url = state.listURL + "/" + encodeURIComponent(sessionID) + "/rename";
    requestJSON(url, "POST", { title: next }).then(function (res) {
      if (res.ok && res.data && res.data.session && sessionID === state.sessionID && titleEl) {
        titleEl.textContent = res.data.session.title;
      }
      loadHistory(true);
    });
  }

  function deleteSession(sessionID) {
    if (!window.confirm("删除这个对话？")) return;
    var url = state.listURL + "/" + encodeURIComponent(sessionID) + "/delete";
    requestJSON(url, "POST", {}).then(function (res) {
      if (sessionID === state.sessionID) {
        state.generation++;
        closeStream();
        newConversation();
      }
      loadHistory(true);
    });
  }

  function renderHistory(sessions) {
    if (!historyList) return;
    sessions.forEach(function (session) {
      var item = document.createElement("li");
      item.className = "chat-history-item";
      var open = document.createElement("button");
      open.type = "button";
      open.className = "chat-history-open";
      open.textContent = session.title || "新对话";
      open.addEventListener("click", function () { openSession(session.id); });
      var rename = document.createElement("button");
      rename.type = "button";
      rename.className = "btn btn-small";
      rename.textContent = "改名";
      rename.addEventListener("click", function () { renameSession(session.id, session.title); });
      var del = document.createElement("button");
      del.type = "button";
      del.className = "btn btn-icon";
      del.setAttribute("aria-label", "删除对话");
      del.textContent = "×";
      del.addEventListener("click", function () { deleteSession(session.id); });
      item.appendChild(open);
      item.appendChild(rename);
      item.appendChild(del);
      historyList.appendChild(item);
    });
  }

  function loadHistory(reset) {
    if (!historyList) return;
    if (reset) {
      historyList.textContent = "";
      state.nextCursor = "";
    }
    var url = state.listURL;
    if (state.nextCursor) url += "?cursor=" + encodeURIComponent(state.nextCursor);
    requestJSON(url, "GET").then(function (res) {
      if (!res.ok || !res.data) return;
      renderHistory(res.data.sessions || []);
      state.nextCursor = res.data.next_cursor || "";
      if (historyMore) historyMore.hidden = !state.nextCursor;
    });
  }

  function loadOlderMessages() {
    if (state.loadingOlder || !state.hasMore || !state.sessionID || !state.nextBefore) return;
    state.loadingOlder = true;
    var gen = state.generation;
    var url = state.listURL + "/" + encodeURIComponent(state.sessionID) + "/messages?before=" + state.nextBefore;
    requestJSON(url, "GET").then(function (res) {
      state.loadingOlder = false;
      if (gen !== state.generation || !res.ok || !res.data) return;
      var previousHeight = messagesEl.scrollHeight;
      var fragment = document.createDocumentFragment();
      (res.data.messages || []).forEach(function (msg) {
        renderMessageInto(fragment, msg);
      });
      messagesEl.insertBefore(fragment, messagesEl.firstChild);
      state.hasMore = !!res.data.has_more;
      state.nextBefore = res.data.next_before || 0;
      messagesEl.scrollTop = messagesEl.scrollHeight - previousHeight;
    }).catch(function () {
      state.loadingOlder = false;
    });
  }

  function positionPanelForKeyboard() {
    if (!panel) return;
    if (window.innerWidth >= 768) {
      panel.style.bottom = "";
      panel.style.maxHeight = "";
      return;
    }
    var vv = window.visualViewport;
    if (!vv) return;
    var offsetBottom = Math.max(0, window.innerHeight - (vv.offsetTop + vv.height));
    panel.style.bottom = offsetBottom + "px";
    panel.style.maxHeight = Math.max(220, Math.min(vv.height - 24, window.innerHeight * 0.85)) + "px";
    if (document.activeElement === inputEl) {
      panel.scrollTop = panel.scrollHeight;
      messagesEl.scrollTop = messagesEl.scrollHeight;
    }
  }

  function openPanel() {
    panel.hidden = false;
    bot.setAttribute("aria-expanded", "true");
    inputEl.focus();
  }

  function closePanel() {
    panel.hidden = true;
    bot.setAttribute("aria-expanded", "false");
    bot.focus();
  }

  bot.addEventListener("click", function () {
    if (panel.hidden) openPanel(); else closePanel();
  });
  if (closeBtn) closeBtn.addEventListener("click", closePanel);
  document.addEventListener("keydown", function (ev) {
    if (ev.key === "Escape" && !panel.hidden) closePanel();
  });

  if (newBtn) newBtn.addEventListener("click", newConversation);
  if (historyToggle) {
    historyToggle.addEventListener("click", function () {
      state.historyOpen = !state.historyOpen;
      historyEl.hidden = !state.historyOpen;
      historyToggle.setAttribute("aria-expanded", state.historyOpen ? "true" : "false");
      if (state.historyOpen) loadHistory(true);
    });
  }
  if (historyMore) {
    historyMore.addEventListener("click", function () { loadHistory(false); });
  }
  if (suggestionsEl) {
    suggestionsEl.addEventListener("click", function (ev) {
      var target = ev.target.closest ? ev.target.closest("[data-chat-suggestion]") : null;
      if (!target) return;
      inputEl.value = target.textContent || "";
      inputEl.focus();
      saveDraft();
    });
  }
  if (contextRemove) {
    contextRemove.addEventListener("click", function () {
      if (contextEl) contextEl.hidden = true;
      state.context = null;
    });
  }
  formEl.addEventListener("submit", function (ev) {
    ev.preventDefault();
    sendMessage(inputEl.value);
  });
  inputEl.addEventListener("keydown", function (ev) {
    if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing && ev.keyCode !== 229) {
      ev.preventDefault();
      sendMessage(inputEl.value);
    }
  });
  inputEl.addEventListener("input", saveDraft);
  if (stopBtn) stopBtn.addEventListener("click", stopRun);
  messagesEl.addEventListener("scroll", function () {
    if (messagesEl.scrollTop < 40) loadOlderMessages();
  });

  if (window.visualViewport) {
    window.visualViewport.addEventListener("resize", positionPanelForKeyboard);
    window.visualViewport.addEventListener("scroll", positionPanelForKeyboard);
  }
  window.addEventListener("resize", positionPanelForKeyboard);
  inputEl.addEventListener("focus", function () { setTimeout(positionPanelForKeyboard, 50); });

  if (!state.enabled) {
    if (disabledEl) disabledEl.hidden = false;
    inputEl.disabled = true;
    sendBtn.disabled = true;
  } else {
    setBusy(false);
  }

  function bootstrap() {
    var current = storageGet("current");
    if (current) {
      state.sessionID = current;
      refreshSession(false).then(function () {
        loadDraft();
        if (!inputEl.value) {
          var draft = storageGet(draftKey());
          if (draft) inputEl.value = draft;
        }
      });
    } else {
      loadDraft();
    }
  }

  bootstrap();
})();
