package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/yaofeng/kids-study-words/internal/chat"
	"github.com/yaofeng/kids-study-words/internal/store"
)

const maxChatBodyBytes = 1 << 20

func (s *Server) chatAIEnabled() bool {
	return s.chat != nil && s.chat.Enabled()
}

func writeChatJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) writeChatError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, chat.ErrAIDisabled):
		writeChatJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "disabled", "message": "需要在设置中配置 AI 才能使用 AI 助理。",
		})
	case errors.Is(err, chat.ErrBusy):
		writeChatJSON(w, http.StatusConflict, map[string]any{
			"status": "busy", "message": "正在回复上一条消息，请稍候。",
		})
	case errors.Is(err, chat.ErrInvalidInput):
		writeChatJSON(w, http.StatusBadRequest, map[string]any{
			"status": "invalid", "message": err.Error(),
		})
	case errors.Is(err, chat.ErrInvalidContext):
		writeChatJSON(w, http.StatusBadRequest, map[string]any{
			"status": "invalid_context", "message": "页面上下文已失效，请刷新后再试。",
		})
	case errors.Is(err, chat.ErrAlreadyRetried):
		writeChatJSON(w, http.StatusConflict, map[string]any{
			"status": "already_retried", "message": "这条回复已经重试过了。",
		})
	case errors.Is(err, chat.ErrWriteResultUnknown):
		writeChatJSON(w, http.StatusConflict, map[string]any{
			"status": "write_result_unknown", "message": "上一次的操作结果还不确定，暂时不能重试。请刷新确认后再试。",
		})
	case errors.Is(err, store.ErrChatProposalWrongDevice):
		writeChatJSON(w, http.StatusForbidden, map[string]any{
			"status": "wrong_device", "message": "请在发起这次对话的设备上确认操作。",
		})
	case errors.Is(err, store.ErrChatProposalExpired):
		writeChatJSON(w, http.StatusConflict, map[string]any{
			"status": "expired", "message": "这个操作已经过期，请重新发起。",
		})
	case errors.Is(err, store.ErrChatProposalConflict):
		writeChatJSON(w, http.StatusConflict, map[string]any{
			"status": "conflict", "message": "这个操作已经处理过了。",
		})
	case errors.Is(err, store.ErrChatRunNotRunning):
		writeChatJSON(w, http.StatusConflict, map[string]any{
			"status": "not_running", "message": "这条回复已经结束了。",
		})
	case errors.Is(err, store.ErrNotFound):
		writeChatJSON(w, http.StatusNotFound, map[string]any{
			"status": "not_found", "message": "对话不存在。",
		})
	default:
		writeChatJSON(w, http.StatusInternalServerError, map[string]any{
			"status": "error", "message": "服务暂时不可用，请稍后再试。",
		})
	}
}

func (s *Server) requireChat(w http.ResponseWriter) bool {
	if s.chat == nil {
		writeChatJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "disabled", "message": "AI 助理未启用。",
		})
		return false
	}
	return true
}

func decodeChatBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxChatBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			writeChatJSON(w, http.StatusBadRequest, map[string]any{"status": "invalid", "message": "请求格式不对。"})
			return false
		}
		writeChatJSON(w, http.StatusBadRequest, map[string]any{"status": "invalid", "message": "请求格式不对。"})
		return false
	}
	return true
}

func authSessionHash(r *http.Request) string {
	if sess := currentSession(r); sess != nil {
		return sess.TokenHash
	}
	return ""
}

type chatSessionJSON struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type chatMessageJSON struct {
	ID        int64           `json:"id"`
	Seq       int64           `json:"seq"`
	Role      string          `json:"role"`
	Blocks    json.RawMessage `json:"blocks"`
	Status    string          `json:"status"`
	CreatedAt time.Time       `json:"created_at"`
}

type chatActiveRunJSON struct {
	RunID     string    `json:"run_id"`
	EventsURL string    `json:"events_url"`
	StartedAt time.Time `json:"started_at"`
}

func chatSessionToJSON(s store.ChatSession) chatSessionJSON {
	return chatSessionJSON{ID: s.ID, Title: s.Title, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
}

func chatMessagesToJSON(msgs []store.ChatMessage) []chatMessageJSON {
	out := make([]chatMessageJSON, 0, len(msgs))
	for _, m := range msgs {
		blocks := json.RawMessage(m.Blocks)
		if len(blocks) == 0 || !json.Valid(blocks) {
			blocks = json.RawMessage("[]")
		}
		out = append(out, chatMessageJSON{
			ID: m.ID, Seq: m.Seq, Role: m.Role, Blocks: blocks, Status: m.Status, CreatedAt: m.CreatedAt,
		})
	}
	return out
}

func (s *Server) handleChatSessions(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, err := s.chat.Sessions(r.Context(), currentUser(r).ID, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	sessions := make([]chatSessionJSON, 0, len(page.Sessions))
	for _, sess := range page.Sessions {
		sessions = append(sessions, chatSessionToJSON(sess))
	}
	writeChatJSON(w, http.StatusOK, map[string]any{
		"sessions": sessions, "next_cursor": page.NextCursor,
	})
}

type chatSendRequest struct {
	SessionID      string           `json:"session_id"`
	Text           string           `json:"text"`
	Context        *chat.ContextRef `json:"context"`
	IdempotencyKey string           `json:"idempotency_key"`
}

func (s *Server) handleChatSend(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	var req chatSendRequest
	if !decodeChatBody(w, r, &req) {
		return
	}
	res, err := s.chat.Send(r.Context(), chat.SendParams{
		UserID:          currentUser(r).ID,
		AuthSessionHash: authSessionHash(r),
		SessionID:       req.SessionID,
		Text:            req.Text,
		Context:         req.Context,
		IdempotencyKey:  req.IdempotencyKey,
	})
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	status := http.StatusAccepted
	if res.Reused {
		status = http.StatusOK
	}
	writeChatJSON(w, status, map[string]any{
		"session_id": res.SessionID,
		"title":      res.Title,
		"run_id":     res.RunID,
		"events_url": res.EventsURL,
		"reused":     res.Reused,
	})
}

func (s *Server) handleChatSession(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	view, err := s.chat.SessionView(r.Context(), currentUser(r).ID, r.PathValue("session_id"), 50)
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	payload := map[string]any{
		"session":     chatSessionToJSON(view.Session),
		"messages":    chatMessagesToJSON(view.Messages.Messages),
		"has_more":    view.Messages.HasMore,
		"next_before": view.Messages.NextBefore,
		"ai_enabled":  view.AIEnabled,
	}
	if view.ActiveRun != nil {
		payload["active_run"] = chatActiveRunJSON{
			RunID: view.ActiveRun.RunID, EventsURL: view.ActiveRun.EventsURL, StartedAt: view.ActiveRun.StartedAt,
		}
	}
	writeChatJSON(w, http.StatusOK, payload)
}

func (s *Server) handleChatSessionMessages(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	page, err := s.chat.Messages(r.Context(), currentUser(r).ID, r.PathValue("session_id"), before, limit)
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	writeChatJSON(w, http.StatusOK, map[string]any{
		"messages":    chatMessagesToJSON(page.Messages),
		"has_more":    page.HasMore,
		"next_before": page.NextBefore,
	})
}

func (s *Server) handleChatSessionRename(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if !decodeChatBody(w, r, &req) {
		return
	}
	userID := currentUser(r).ID
	sessionID := r.PathValue("session_id")
	if err := s.chat.RenameSession(r.Context(), userID, sessionID, req.Title); err != nil {
		s.writeChatError(w, err)
		return
	}
	session, err := s.store.ChatSessionByID(r.Context(), userID, sessionID)
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	writeChatJSON(w, http.StatusOK, map[string]any{"session": chatSessionToJSON(session)})
}

func (s *Server) handleChatSessionDelete(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	if err := s.chat.DeleteSession(r.Context(), currentUser(r).ID, r.PathValue("session_id")); err != nil {
		if errors.Is(err, chat.ErrBusy) {
			writeChatJSON(w, http.StatusConflict, map[string]any{
				"status": "busy", "message": "正在停止，请稍后再删除。",
			})
			return
		}
		s.writeChatError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleChatRetry(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	var req struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	if !decodeChatBody(w, r, &req) {
		return
	}
	res, err := s.chat.Retry(r.Context(), chat.RetryParams{
		UserID:          currentUser(r).ID,
		AuthSessionHash: authSessionHash(r),
		SessionID:       r.PathValue("session_id"),
		RunID:           r.PathValue("run_id"),
		IdempotencyKey:  req.IdempotencyKey,
	})
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	status := http.StatusAccepted
	if res.Reused {
		status = http.StatusOK
	}
	writeChatJSON(w, status, map[string]any{
		"session_id": res.SessionID,
		"run_id":     res.RunID,
		"events_url": res.EventsURL,
		"reused":     res.Reused,
	})
}

func (s *Server) handleChatCancel(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	err := s.chat.Cancel(r.Context(), currentUser(r).ID, r.PathValue("session_id"), r.PathValue("run_id"))
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func chatEventTerminal(ev chat.Event) bool {
	return ev.Type == chat.EventDone || ev.Type == chat.EventCanceled || ev.Type == chat.EventError
}

func (s *Server) handleChatEvents(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	userID := currentUser(r).ID
	sessionID := r.PathValue("session_id")
	runID := r.PathValue("run_id")
	after := reportRunAfter(r)
	replay, events, cancel, err := s.chat.Subscribe(r.Context(), userID, sessionID, runID, after)
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	if cancel != nil {
		defer cancel()
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeChatJSON(w, http.StatusInternalServerError, map[string]any{"status": "error", "message": "streaming unsupported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeEvent := func(ev chat.Event) bool {
		payload, err := json.Marshal(ev)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", ev.Seq, payload); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	for _, ev := range replay {
		if !writeEvent(ev) || chatEventTerminal(ev) {
			return
		}
	}
	if events == nil {
		return
	}
	interval := s.heartbeatInterval
	if interval <= 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-events:
			if !open {
				return
			}
			if !writeEvent(ev) || chatEventTerminal(ev) {
				return
			}
		}
	}
}

func (s *Server) handleChatProposalConfirm(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	res, err := s.chat.ConfirmProposal(r.Context(), currentUser(r).ID, authSessionHash(r), r.PathValue("proposal_id"))
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	writeChatJSON(w, http.StatusOK, res)
}

func (s *Server) handleChatProposalCancel(w http.ResponseWriter, r *http.Request) {
	if !s.requireChat(w) {
		return
	}
	res, err := s.chat.CancelProposal(r.Context(), currentUser(r).ID, authSessionHash(r), r.PathValue("proposal_id"))
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	writeChatJSON(w, http.StatusOK, res)
}
