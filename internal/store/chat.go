package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
	ErrChatRunActive           = errors.New("store: a chat run is already active")
	ErrChatRunNotRunning       = errors.New("store: chat run is not running")
	ErrChatRunAlreadyRetried   = errors.New("store: chat run was already retried")
	ErrChatProposalWrongDevice = errors.New("store: proposal belongs to another login session")
	ErrChatProposalExpired     = errors.New("store: chat proposal expired")
	ErrChatProposalConflict    = errors.New("store: chat proposal is not pending")
)

const defaultChatRunStaleAfter = 15 * time.Minute

type ChatSession struct {
	ID        string
	UserID    int64
	ChildID   int64
	Title     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type ChatMessage struct {
	ID        int64
	SessionID string
	Seq       int64
	Role      string
	Blocks    []byte
	Status    string
	CreatedAt time.Time
}

type ChatRun struct {
	ID              int64
	RunID           string
	SessionID       string
	UserID          int64
	UserMessageID   int64
	IdempotencyKey  string
	AuthSessionHash string
	RetryOfRunID    string
	Status          string
	Model           string
	ErrorCode       string
	StartedAt       time.Time
	FinishedAt      *time.Time
}

type ChatRunEvent struct {
	RunID     string
	Seq       int64
	Payload   []byte
	CreatedAt time.Time
}

type ChatProposal struct {
	ID              string
	UserID          int64
	SessionID       string
	RunID           string
	AuthSessionHash string
	ToolName        string
	ArgsJSON        []byte
	ArgsDigest      string
	SummaryJSON     []byte
	Status          string
	IdempotencyKey  string
	ExpiresAt       time.Time
	ResultJSON      []byte
	CreatedAt       time.Time
	DecidedAt       *time.Time
}

type ChatSessionPage struct {
	Sessions   []ChatSession
	NextCursor string
}

type ChatMessagePage struct {
	Messages   []ChatMessage
	HasMore    bool
	NextBefore int64
}

type StartChatRunParams struct {
	UserID          int64
	SessionID       string
	SessionTitle    string
	UserMessageID   int64
	UserBlocks      []byte
	IdempotencyKey  string
	AuthSessionHash string
	RetryOfRunID    string
	Model           string
	Now             time.Time
	StaleAfter      time.Duration
}

type StartChatRunResult struct {
	Session     ChatSession
	UserMessage ChatMessage
	Run         ChatRun
	Duplicate   bool
}

type FinishChatRunParams struct {
	UserID          int64
	RunID           string
	Status          string
	ErrorCode       string
	AssistantBlocks []byte
	AssistantStatus string
	Now             time.Time
}

type CreateChatProposalParams struct {
	UserID          int64
	SessionID       string
	RunID           string
	AuthSessionHash string
	ToolName        string
	ArgsJSON        []byte
	ArgsDigest      string
	SummaryJSON     []byte
	ExpiresAt       time.Time
	Now             time.Time
}

type sqlRunner interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

const chatSessionColumns = `id, user_id, child_id, title, created_at, updated_at`

func scanChatSession(row interface{ Scan(...any) error }) (ChatSession, error) {
	var s ChatSession
	var created, updated string
	if err := row.Scan(&s.ID, &s.UserID, &s.ChildID, &s.Title, &created, &updated); err != nil {
		return ChatSession{}, mapNoRows(err)
	}
	if err := scanTime(&s.CreatedAt, created); err != nil {
		return ChatSession{}, err
	}
	if err := scanTime(&s.UpdatedAt, updated); err != nil {
		return ChatSession{}, err
	}
	return s, nil
}

const chatMessageColumns = `id, session_id, seq, role, blocks_json, status, created_at`

func scanChatMessage(row interface{ Scan(...any) error }) (ChatMessage, error) {
	var m ChatMessage
	var blocks, created string
	if err := row.Scan(&m.ID, &m.SessionID, &m.Seq, &m.Role, &blocks, &m.Status, &created); err != nil {
		return ChatMessage{}, mapNoRows(err)
	}
	if err := scanTime(&m.CreatedAt, created); err != nil {
		return ChatMessage{}, err
	}
	m.Blocks = []byte(blocks)
	return m, nil
}

const chatRunColumns = `id, run_id, session_id, user_id, user_message_id, idempotency_key,
	auth_session_hash, retry_of_run_id, status, model, error_code, started_at, finished_at`

func scanChatRun(row interface{ Scan(...any) error }) (ChatRun, error) {
	var r ChatRun
	var started string
	var finished sql.NullString
	if err := row.Scan(&r.ID, &r.RunID, &r.SessionID, &r.UserID, &r.UserMessageID, &r.IdempotencyKey,
		&r.AuthSessionHash, &r.RetryOfRunID, &r.Status, &r.Model, &r.ErrorCode, &started, &finished); err != nil {
		return ChatRun{}, mapNoRows(err)
	}
	if err := scanTime(&r.StartedAt, started); err != nil {
		return ChatRun{}, err
	}
	if err := scanNullTime(&r.FinishedAt, finished); err != nil {
		return ChatRun{}, err
	}
	return r, nil
}

const chatProposalColumns = `id, user_id, session_id, run_id, auth_session_hash, tool_name,
	args_json, args_digest, summary_json, status, idempotency_key, expires_at, result_json, created_at, decided_at`

func scanChatProposal(row interface{ Scan(...any) error }) (ChatProposal, error) {
	var p ChatProposal
	var args, summary, expires, result, created string
	var decided sql.NullString
	if err := row.Scan(&p.ID, &p.UserID, &p.SessionID, &p.RunID, &p.AuthSessionHash, &p.ToolName,
		&args, &p.ArgsDigest, &summary, &p.Status, &p.IdempotencyKey, &expires, &result, &created, &decided); err != nil {
		return ChatProposal{}, mapNoRows(err)
	}
	if err := scanTime(&p.ExpiresAt, expires); err != nil {
		return ChatProposal{}, err
	}
	if err := scanTime(&p.CreatedAt, created); err != nil {
		return ChatProposal{}, err
	}
	if err := scanNullTime(&p.DecidedAt, decided); err != nil {
		return ChatProposal{}, err
	}
	p.ArgsJSON = []byte(args)
	p.SummaryJSON = []byte(summary)
	p.ResultJSON = []byte(result)
	return p, nil
}

func newChatID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("store: generate chat id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

func ensureChatSessionOwned(ctx context.Context, q sqlRunner, userID, childID int64, sessionID string) error {
	var one int
	err := q.QueryRowContext(ctx,
		`SELECT 1 FROM chat_sessions WHERE id = ? AND user_id = ? AND child_id = ?`,
		sessionID, userID, childID).Scan(&one)
	return mapNoRows(err)
}

func ensureChatRunOwned(ctx context.Context, q sqlRunner, userID, childID int64, runID string) error {
	var one int
	err := q.QueryRowContext(ctx, `
		SELECT 1 FROM chat_runs
		WHERE run_id = ? AND user_id = ?
		  AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		runID, userID, userID, childID).Scan(&one)
	return mapNoRows(err)
}

// findChatRunByIdempotency looks up an existing run by idempotency key. When
// sessionID is empty it searches across the user's sessions.
func findChatRunByIdempotency(ctx context.Context, q sqlRunner, userID, childID int64, sessionID, key string) (ChatRun, bool, error) {
	var row *sql.Row
	if sessionID == "" {
		row = q.QueryRowContext(ctx,
			`SELECT `+chatRunColumns+` FROM chat_runs
			 WHERE user_id = ? AND idempotency_key = ?
			   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)
			 ORDER BY id DESC LIMIT 1`,
			userID, key, userID, childID)
	} else {
		row = q.QueryRowContext(ctx,
			`SELECT `+chatRunColumns+` FROM chat_runs
			 WHERE session_id = ? AND user_id = ? AND idempotency_key = ?
			   AND session_id IN (SELECT id FROM chat_sessions WHERE child_id = ?)`,
			sessionID, userID, key, childID)
	}
	run, err := scanChatRun(row)
	if errors.Is(err, ErrNotFound) {
		return ChatRun{}, false, nil
	}
	if err != nil {
		return ChatRun{}, false, err
	}
	return run, true, nil
}

// invalidateRunProposals moves pending/confirmed proposals to invalidated and
// executing ones to unknown for one run.
func invalidateRunProposals(ctx context.Context, q sqlRunner, userID int64, runID string, now time.Time) error {
	_, err := q.ExecContext(ctx, `
		UPDATE chat_proposals
		SET status = CASE WHEN status = ? THEN ? ELSE ? END, decided_at = ?
		WHERE user_id = ? AND run_id = ? AND status IN (?, ?, ?)`,
		ChatProposalStatusExecuting, ChatProposalStatusUnknown, ChatProposalStatusInvalidated, formatTime(now),
		userID, runID, ChatProposalStatusPending, ChatProposalStatusConfirmed, ChatProposalStatusExecuting)
	if err != nil {
		return fmt.Errorf("invalidate chat proposals: %w", err)
	}
	return nil
}

// StartChatRun creates a session (when SessionID is empty), the user message
// and a running run in one transaction. Repeated calls with the same
// idempotency key return the existing run with Duplicate set.
func (s *Store) StartChatRun(ctx context.Context, p StartChatRunParams) (StartChatRunResult, error) {
	if p.Now.IsZero() {
		p.Now = TimeNow()
	}
	staleAfter := p.StaleAfter
	if staleAfter <= 0 {
		staleAfter = defaultChatRunStaleAfter
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return StartChatRunResult{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return StartChatRunResult{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	// Idempotent replay: a repeated key returns the existing run instead of
	// creating another session or message. With an empty SessionID the key is
	// matched across the user's runs so a retried first send is still deduped.
	var session ChatSession
	if p.SessionID == "" {
		existing, found, err := findChatRunByIdempotency(ctx, tx, p.UserID, childID, "", p.IdempotencyKey)
		if err != nil {
			return StartChatRunResult{}, err
		}
		if found {
			sess, err := scanChatSession(tx.QueryRowContext(ctx,
				`SELECT `+chatSessionColumns+` FROM chat_sessions WHERE id = ? AND user_id = ? AND child_id = ?`,
				existing.SessionID, p.UserID, childID))
			if err != nil {
				return StartChatRunResult{}, err
			}
			msg, err := scanChatMessage(tx.QueryRowContext(ctx,
				`SELECT `+chatMessageColumns+` FROM chat_messages WHERE id = ? AND session_id = ?`,
				existing.UserMessageID, sess.ID))
			if err != nil {
				return StartChatRunResult{}, err
			}
			return StartChatRunResult{Session: sess, UserMessage: msg, Run: existing, Duplicate: true}, nil
		}
		id, err := newChatID()
		if err != nil {
			return StartChatRunResult{}, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO chat_sessions (id, user_id, child_id, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, p.UserID, childID, p.SessionTitle, formatTime(p.Now), formatTime(p.Now)); err != nil {
			return StartChatRunResult{}, fmt.Errorf("insert chat session: %w", err)
		}
		session = ChatSession{ID: id, UserID: p.UserID, ChildID: childID, Title: p.SessionTitle, CreatedAt: p.Now, UpdatedAt: p.Now}
	} else {
		session, err = scanChatSession(tx.QueryRowContext(ctx,
			`SELECT `+chatSessionColumns+` FROM chat_sessions WHERE id = ? AND user_id = ? AND child_id = ?`, p.SessionID, p.UserID, childID))
		if err != nil {
			return StartChatRunResult{}, err
		}
		existing, found, err := findChatRunByIdempotency(ctx, tx, p.UserID, childID, session.ID, p.IdempotencyKey)
		if err != nil {
			return StartChatRunResult{}, err
		}
		if found {
			msg, err := scanChatMessage(tx.QueryRowContext(ctx,
				`SELECT `+chatMessageColumns+` FROM chat_messages WHERE id = ? AND session_id = ?`,
				existing.UserMessageID, session.ID))
			if err != nil {
				return StartChatRunResult{}, err
			}
			return StartChatRunResult{Session: session, UserMessage: msg, Run: existing, Duplicate: true}, nil
		}
	}

	if p.RetryOfRunID != "" {
		var retries int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM chat_runs
			 WHERE user_id = ? AND retry_of_run_id = ? AND status IN (?, ?)
			   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
			p.UserID, p.RetryOfRunID, ChatRunStatusRunning, ChatRunStatusDone, p.UserID, childID).Scan(&retries); err != nil {
			return StartChatRunResult{}, fmt.Errorf("check retry: %w", err)
		}
		if retries > 0 {
			return StartChatRunResult{}, ErrChatRunAlreadyRetried
		}
	}

	var userMessage ChatMessage
	if p.UserMessageID == 0 {
		var maxSeq int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(seq), 0) FROM chat_messages WHERE session_id = ?`, session.ID).Scan(&maxSeq); err != nil {
			return StartChatRunResult{}, fmt.Errorf("next message seq: %w", err)
		}
		seq := maxSeq + 1
		blocks := string(p.UserBlocks)
		if p.UserBlocks == nil {
			blocks = "[]"
		}
		res, err := tx.ExecContext(ctx,
			`INSERT INTO chat_messages (session_id, seq, role, blocks_json, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			session.ID, seq, ChatRoleUser, blocks, ChatMessageStatusDone, formatTime(p.Now))
		if err != nil {
			return StartChatRunResult{}, fmt.Errorf("insert user message: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return StartChatRunResult{}, fmt.Errorf("user message id: %w", err)
		}
		userMessage = ChatMessage{ID: id, SessionID: session.ID, Seq: seq, Role: ChatRoleUser, Blocks: []byte(blocks), Status: ChatMessageStatusDone, CreatedAt: p.Now}
	} else {
		userMessage, err = scanChatMessage(tx.QueryRowContext(ctx,
			`SELECT `+chatMessageColumns+` FROM chat_messages WHERE id = ? AND session_id = ? AND role = ?`,
			p.UserMessageID, session.ID, ChatRoleUser))
		if err != nil {
			return StartChatRunResult{}, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE chat_sessions SET updated_at = ? WHERE id = ? AND user_id = ? AND child_id = ?`,
		formatTime(p.Now), session.ID, p.UserID, childID); err != nil {
		return StartChatRunResult{}, fmt.Errorf("touch chat session: %w", err)
	}
	session.UpdatedAt = p.Now

	// A session may have at most one active run. Take over a stale one.
	active, err := scanChatRun(tx.QueryRowContext(ctx,
		`SELECT `+chatRunColumns+` FROM chat_runs
		 WHERE session_id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE child_id = ?)
		 ORDER BY id DESC LIMIT 1`,
		session.ID, p.UserID, ChatRunStatusRunning, childID))
	switch {
	case err == nil:
		if active.StartedAt.After(p.Now.Add(-staleAfter)) {
			return StartChatRunResult{}, ErrChatRunActive
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE chat_runs SET status = ?, error_code = ?, finished_at = ? WHERE run_id = ? AND user_id = ? AND status = ?`,
			ChatRunStatusFailed, "interrupted", formatTime(p.Now), active.RunID, p.UserID, ChatRunStatusRunning); err != nil {
			return StartChatRunResult{}, fmt.Errorf("stale chat run: %w", err)
		}
		if err := invalidateRunProposals(ctx, tx, p.UserID, active.RunID, p.Now); err != nil {
			return StartChatRunResult{}, err
		}
	case errors.Is(err, ErrNotFound):
	default:
		return StartChatRunResult{}, err
	}

	runID, err := newChatID()
	if err != nil {
		return StartChatRunResult{}, err
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO chat_runs (run_id, session_id, user_id, user_message_id, idempotency_key,
			auth_session_hash, retry_of_run_id, status, model, error_code, started_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)`,
		runID, session.ID, p.UserID, userMessage.ID, p.IdempotencyKey,
		p.AuthSessionHash, p.RetryOfRunID, ChatRunStatusRunning, p.Model, formatTime(p.Now))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return StartChatRunResult{}, ErrChatRunActive
		}
		return StartChatRunResult{}, fmt.Errorf("insert chat run: %w", err)
	}
	runDBID, err := res.LastInsertId()
	if err != nil {
		return StartChatRunResult{}, fmt.Errorf("chat run id: %w", err)
	}
	run := ChatRun{
		ID: runDBID, RunID: runID, SessionID: session.ID, UserID: p.UserID,
		UserMessageID: userMessage.ID, IdempotencyKey: p.IdempotencyKey,
		AuthSessionHash: p.AuthSessionHash, RetryOfRunID: p.RetryOfRunID,
		Status: ChatRunStatusRunning, Model: p.Model, StartedAt: p.Now,
	}
	if err := tx.Commit(); err != nil {
		return StartChatRunResult{}, fmt.Errorf("commit chat run: %w", err)
	}
	return StartChatRunResult{Session: session, UserMessage: userMessage, Run: run}, nil
}

// ChatSessionByID loads a session owned by the current child of userID.
func (s *Store) ChatSessionByID(ctx context.Context, userID int64, sessionID string) (ChatSession, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatSession{}, err
	}
	return scanChatSession(s.db.QueryRowContext(ctx,
		`SELECT `+chatSessionColumns+` FROM chat_sessions WHERE id = ? AND user_id = ? AND child_id = ?`,
		sessionID, userID, childID))
}

func encodeChatCursor(s ChatSession) string {
	return base64.RawURLEncoding.EncodeToString([]byte(formatTime(s.UpdatedAt) + "|" + s.ID))
}

func decodeChatCursor(cursor string) (updatedAt, id string, ok bool) {
	if cursor == "" {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", "", false
	}
	parts := strings.SplitN(string(raw), "|", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// ListChatSessions returns sessions ordered by most recent activity.
func (s *Store) ListChatSessions(ctx context.Context, userID int64, cursor string, limit int) (ChatSessionPage, error) {
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatSessionPage{}, err
	}
	var rows *sql.Rows
	if updatedAt, id, ok := decodeChatCursor(cursor); ok {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+chatSessionColumns+` FROM chat_sessions
			WHERE user_id = ? AND child_id = ? AND (updated_at < ? OR (updated_at = ? AND id < ?))
			ORDER BY updated_at DESC, id DESC LIMIT ?`,
			userID, childID, updatedAt, updatedAt, id, limit+1)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+chatSessionColumns+` FROM chat_sessions
			WHERE user_id = ? AND child_id = ? ORDER BY updated_at DESC, id DESC LIMIT ?`,
			userID, childID, limit+1)
	}
	if err != nil {
		return ChatSessionPage{}, fmt.Errorf("list chat sessions: %w", err)
	}
	defer rows.Close()
	var out []ChatSession
	for rows.Next() {
		sess, err := scanChatSession(rows)
		if err != nil {
			return ChatSessionPage{}, err
		}
		out = append(out, sess)
	}
	if err := rows.Err(); err != nil {
		return ChatSessionPage{}, err
	}
	page := ChatSessionPage{Sessions: out}
	if len(out) > limit {
		page.Sessions = out[:limit]
		page.NextCursor = encodeChatCursor(page.Sessions[len(page.Sessions)-1])
	}
	return page, nil
}

// RenameChatSession changes a session title owned by userID.
func (s *Store) RenameChatSession(ctx context.Context, userID int64, sessionID, title string, now time.Time) error {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE chat_sessions SET title = ?, updated_at = ? WHERE id = ? AND user_id = ? AND child_id = ?`,
		title, formatTime(now), sessionID, userID, childID)
	if err != nil {
		return fmt.Errorf("rename chat session: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rename chat session: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteChatSession invalidates its in-flight proposals and removes the whole
// session tree via foreign-key cascades.
func (s *Store) DeleteChatSession(ctx context.Context, userID int64, sessionID string, now time.Time) error {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	if err := ensureChatSessionOwned(ctx, tx, userID, childID, sessionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE chat_proposals
		SET status = CASE WHEN status = ? THEN ? ELSE ? END, decided_at = ?
		WHERE user_id = ? AND status IN (?, ?, ?)
		  AND run_id IN (SELECT run_id FROM chat_runs WHERE session_id = ? AND user_id = ?)`,
		ChatProposalStatusExecuting, ChatProposalStatusUnknown, ChatProposalStatusInvalidated, formatTime(now),
		userID, ChatProposalStatusPending, ChatProposalStatusConfirmed, ChatProposalStatusExecuting,
		sessionID, userID); err != nil {
		return fmt.Errorf("invalidate session proposals: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM chat_sessions WHERE id = ? AND user_id = ? AND child_id = ?`, sessionID, userID, childID); err != nil {
		return fmt.Errorf("delete chat session: %w", err)
	}
	return tx.Commit()
}

// ListChatMessages returns a page of messages in ascending seq order.
func (s *Store) ListChatMessages(ctx context.Context, userID int64, sessionID string, beforeSeq int64, limit int) (ChatMessagePage, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatMessagePage{}, err
	}
	if err := ensureChatSessionOwned(ctx, s.db, userID, childID, sessionID); err != nil {
		return ChatMessagePage{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		limit = 100
	}
	var rows *sql.Rows
	if beforeSeq > 0 {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+chatMessageColumns+` FROM chat_messages
			WHERE session_id = ? AND seq < ? ORDER BY seq DESC LIMIT ?`,
			sessionID, beforeSeq, limit+1)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT `+chatMessageColumns+` FROM chat_messages
			WHERE session_id = ? ORDER BY seq DESC LIMIT ?`, sessionID, limit+1)
	}
	if err != nil {
		return ChatMessagePage{}, fmt.Errorf("list chat messages: %w", err)
	}
	defer rows.Close()
	var desc []ChatMessage
	for rows.Next() {
		m, err := scanChatMessage(rows)
		if err != nil {
			return ChatMessagePage{}, err
		}
		desc = append(desc, m)
	}
	if err := rows.Err(); err != nil {
		return ChatMessagePage{}, err
	}
	page := ChatMessagePage{}
	if len(desc) > limit {
		page.HasMore = true
		desc = desc[:limit]
	}
	page.Messages = make([]ChatMessage, len(desc))
	for i := range desc {
		page.Messages[len(desc)-1-i] = desc[i]
	}
	if len(page.Messages) > 0 {
		page.NextBefore = page.Messages[0].Seq
	}
	return page, nil
}

// FinishChatRun finalizes a running run, appends the assistant message and
// invalidates its unfinished proposals.
func (s *Store) FinishChatRun(ctx context.Context, p FinishChatRunParams) (ChatMessage, error) {
	if p.Now.IsZero() {
		p.Now = TimeNow()
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return ChatMessage{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ChatMessage{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx,
		`UPDATE chat_runs SET status = ?, error_code = ?, finished_at = ?
		 WHERE run_id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		p.Status, p.ErrorCode, formatTime(p.Now), p.RunID, p.UserID, ChatRunStatusRunning, p.UserID, childID)
	if err != nil {
		return ChatMessage{}, fmt.Errorf("finish chat run: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ChatMessage{}, fmt.Errorf("finish chat run: %w", err)
	}
	if n == 0 {
		var exists int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM chat_runs
			 WHERE run_id = ? AND user_id = ?
			   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
			p.RunID, p.UserID, p.UserID, childID).Scan(&exists); err != nil {
			return ChatMessage{}, fmt.Errorf("check chat run: %w", err)
		}
		if exists == 0 {
			return ChatMessage{}, ErrNotFound
		}
		return ChatMessage{}, ErrChatRunNotRunning
	}

	var sessionID string
	var userMessageID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT session_id, user_message_id FROM chat_runs WHERE run_id = ? AND user_id = ?`,
		p.RunID, p.UserID).Scan(&sessionID, &userMessageID); err != nil {
		return ChatMessage{}, mapNoRows(err)
	}
	if err := invalidateRunProposals(ctx, tx, p.UserID, p.RunID, p.Now); err != nil {
		return ChatMessage{}, err
	}

	var maxSeq int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(seq), 0) FROM chat_messages WHERE session_id = ?`, sessionID).Scan(&maxSeq); err != nil {
		return ChatMessage{}, fmt.Errorf("next assistant seq: %w", err)
	}
	seq := maxSeq + 1
	blocks := string(p.AssistantBlocks)
	if p.AssistantBlocks == nil {
		blocks = "[]"
	}
	status := p.AssistantStatus
	if status == "" {
		status = ChatMessageStatusDone
	}
	ins, err := tx.ExecContext(ctx,
		`INSERT INTO chat_messages (session_id, seq, role, blocks_json, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		sessionID, seq, ChatRoleAssistant, blocks, status, formatTime(p.Now))
	if err != nil {
		return ChatMessage{}, fmt.Errorf("insert assistant message: %w", err)
	}
	msgID, err := ins.LastInsertId()
	if err != nil {
		return ChatMessage{}, fmt.Errorf("assistant message id: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE chat_sessions SET updated_at = ? WHERE id = ? AND user_id = ? AND child_id = ?`,
		formatTime(p.Now), sessionID, p.UserID, childID); err != nil {
		return ChatMessage{}, fmt.Errorf("touch chat session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return ChatMessage{}, fmt.Errorf("commit finish chat run: %w", err)
	}
	return ChatMessage{
		ID: msgID, SessionID: sessionID, Seq: seq, Role: ChatRoleAssistant,
		Blocks: []byte(blocks), Status: status, CreatedAt: p.Now,
	}, nil
}

// ChatMessageByID loads one message scoped through its session's owner and
// current child.
func (s *Store) ChatMessageByID(ctx context.Context, userID, messageID int64) (ChatMessage, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatMessage{}, err
	}
	return scanChatMessage(s.db.QueryRowContext(ctx, `
		SELECT m.id, m.session_id, m.seq, m.role, m.blocks_json, m.status, m.created_at
		FROM chat_messages m JOIN chat_sessions s ON s.id = m.session_id
		WHERE m.id = ? AND s.user_id = ? AND s.child_id = ?`, messageID, userID, childID))
}

// ChatRunByRunID loads one run owned by the current child of userID.
func (s *Store) ChatRunByRunID(ctx context.Context, userID int64, runID string) (ChatRun, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatRun{}, err
	}
	return scanChatRun(s.db.QueryRowContext(ctx,
		`SELECT `+chatRunColumns+` FROM chat_runs
		 WHERE run_id = ? AND user_id = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		runID, userID, userID, childID))
}

// ActiveChatRun returns the running run for a session, if any.
func (s *Store) ActiveChatRun(ctx context.Context, userID int64, sessionID string) (ChatRun, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatRun{}, err
	}
	return scanChatRun(s.db.QueryRowContext(ctx,
		`SELECT `+chatRunColumns+` FROM chat_runs
		 WHERE session_id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)
		 ORDER BY id DESC LIMIT 1`,
		sessionID, userID, ChatRunStatusRunning, userID, childID))
}

// HasRetryForRun reports whether originalRunID already has a running or
// successful retry for userID.
func (s *Store) HasRetryForRun(ctx context.Context, userID int64, originalRunID string) (bool, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return false, err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM chat_runs
		WHERE user_id = ? AND retry_of_run_id = ? AND status IN (?, ?)
		  AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		userID, originalRunID, ChatRunStatusRunning, ChatRunStatusDone, userID, childID).Scan(&n); err != nil {
		return false, fmt.Errorf("check chat retry: %w", err)
	}
	return n > 0, nil
}

// RetriedRunIDs returns original failed run IDs in a session that already
// have a running or successful retry.
func (s *Store) RetriedRunIDs(ctx context.Context, userID int64, sessionID string) (map[string]bool, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT retry_of_run_id FROM chat_runs
		WHERE user_id = ? AND session_id = ? AND retry_of_run_id <> '' AND status IN (?, ?)
		  AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		userID, sessionID, ChatRunStatusRunning, ChatRunStatusDone, userID, childID)
	if err != nil {
		return nil, fmt.Errorf("list retried run ids: %w", err)
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// MarkInterruptedChatRuns fails every running chat run (used at startup) and
// marks its proposals according to their state.
func (s *Store) MarkInterruptedChatRuns(ctx context.Context, now time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	type runningRun struct {
		runID, sessionID string
		userID           int64
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT run_id, session_id, user_id FROM chat_runs WHERE status = ? ORDER BY id`, ChatRunStatusRunning)
	if err != nil {
		return 0, fmt.Errorf("list running chat runs: %w", err)
	}
	var running []runningRun
	for rows.Next() {
		var r runningRun
		if err := rows.Scan(&r.runID, &r.sessionID, &r.userID); err != nil {
			rows.Close()
			return 0, err
		}
		running = append(running, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	// Leave a terminal error event and an assistant error message behind so a
	// reconnecting browser and history reload observe a consistent terminal
	// state after a restart.
	for _, r := range running {
		var maxSeq int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(seq), 0) FROM chat_messages WHERE session_id = ?`, r.sessionID).Scan(&maxSeq); err != nil {
			return 0, fmt.Errorf("next interrupted message seq: %w", err)
		}
		msgSeq := maxSeq + 1
		blocks, err := json.Marshal([]map[string]any{{
			"type": "error", "code": "interrupted", "message": "回复中断了，请重试。",
			"retryable": true, "run_id": r.runID,
		}})
		if err != nil {
			return 0, err
		}
		ins, err := tx.ExecContext(ctx,
			`INSERT INTO chat_messages (session_id, seq, role, blocks_json, status, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			r.sessionID, msgSeq, ChatRoleAssistant, string(blocks), ChatMessageStatusError, formatTime(now))
		if err != nil {
			return 0, fmt.Errorf("insert interrupted assistant message: %w", err)
		}
		msgID, _ := ins.LastInsertId()

		var maxEvent int64
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(seq), 0) FROM chat_run_events WHERE run_id = ?`, r.runID).Scan(&maxEvent); err != nil {
			return 0, fmt.Errorf("next interrupted event seq: %w", err)
		}
		evSeq := maxEvent + 1
		payload, err := json.Marshal(map[string]any{
			"seq": evSeq, "type": "error", "time": now.UTC().Format(time.RFC3339),
			"code": "interrupted", "message": "回复中断了，请重试。", "retryable": true, "message_id": msgID,
		})
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO chat_run_events (run_id, seq, payload_json, created_at) VALUES (?, ?, ?, ?)`,
			r.runID, evSeq, string(payload), formatTime(now)); err != nil {
			return 0, fmt.Errorf("insert interrupted terminal event: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE chat_sessions SET updated_at = ? WHERE id = ? AND user_id = ?`,
			formatTime(now), r.sessionID, r.userID); err != nil {
			return 0, fmt.Errorf("touch interrupted session: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE chat_proposals
		SET status = CASE WHEN status = ? THEN ? ELSE ? END, decided_at = ?
		WHERE status IN (?, ?, ?)
		  AND run_id IN (SELECT run_id FROM chat_runs WHERE status = ?)`,
		ChatProposalStatusExecuting, ChatProposalStatusUnknown, ChatProposalStatusInvalidated, formatTime(now),
		ChatProposalStatusPending, ChatProposalStatusConfirmed, ChatProposalStatusExecuting,
		ChatRunStatusRunning); err != nil {
		return 0, fmt.Errorf("interrupt chat proposals: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE chat_runs SET status = ?, error_code = ?, finished_at = ? WHERE status = ?`,
		ChatRunStatusFailed, "interrupted", formatTime(now), ChatRunStatusRunning)
	if err != nil {
		return 0, fmt.Errorf("interrupt chat runs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("interrupt chat runs: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit interrupted chat runs: %w", err)
	}
	return n, nil
}

// InvalidateChatProposalsForAuthSession invalidates every unfinished proposal
// initiated by one login session (used on logout).
func (s *Store) InvalidateChatProposalsForAuthSession(ctx context.Context, userID int64, authSessionHash string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE chat_proposals
		SET status = CASE WHEN status = ? THEN ? ELSE ? END, decided_at = ?
		WHERE user_id = ? AND auth_session_hash = ? AND status IN (?, ?, ?)`,
		ChatProposalStatusExecuting, ChatProposalStatusUnknown, ChatProposalStatusInvalidated, formatTime(now),
		userID, authSessionHash, ChatProposalStatusPending, ChatProposalStatusConfirmed, ChatProposalStatusExecuting)
	if err != nil {
		return fmt.Errorf("invalidate login session proposals: %w", err)
	}
	return nil
}

// AppendChatRunEvent appends one persisted SSE event owned by userID.
func (s *Store) AppendChatRunEvent(ctx context.Context, userID int64, runID string, seq int64, payload []byte, now time.Time) error {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return err
	}
	if err := ensureChatRunOwned(ctx, s.db, userID, childID, runID); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO chat_run_events (run_id, seq, payload_json, created_at) VALUES (?, ?, ?, ?)`,
		runID, seq, string(payload), formatTime(now)); err != nil {
		return fmt.Errorf("append chat run event: %w", err)
	}
	return nil
}

// ListChatRunEvents returns persisted events with seq greater than afterSeq.
func (s *Store) ListChatRunEvents(ctx context.Context, userID int64, runID string, afterSeq int64) ([]ChatRunEvent, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := ensureChatRunOwned(ctx, s.db, userID, childID, runID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT run_id, seq, payload_json, created_at FROM chat_run_events
		WHERE run_id = ? AND seq > ? ORDER BY seq ASC`, runID, afterSeq)
	if err != nil {
		return nil, fmt.Errorf("list chat run events: %w", err)
	}
	defer rows.Close()
	var out []ChatRunEvent
	for rows.Next() {
		var ev ChatRunEvent
		var payload, created string
		if err := rows.Scan(&ev.RunID, &ev.Seq, &payload, &created); err != nil {
			return nil, err
		}
		if err := scanTime(&ev.CreatedAt, created); err != nil {
			return nil, err
		}
		ev.Payload = []byte(payload)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// CreateChatProposal stores a pending write proposal unless an equivalent one
// already exists for the run.
func (s *Store) CreateChatProposal(ctx context.Context, p CreateChatProposalParams) (ChatProposal, bool, error) {
	if p.Now.IsZero() {
		p.Now = TimeNow()
	}
	childID, err := s.childFor(ctx, p.UserID)
	if err != nil {
		return ChatProposal{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ChatProposal{}, false, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()

	var runSessionID string
	if err := tx.QueryRowContext(ctx,
		`SELECT session_id FROM chat_runs
		 WHERE run_id = ? AND user_id = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		p.RunID, p.UserID, p.UserID, childID).Scan(&runSessionID); err != nil {
		return ChatProposal{}, false, mapNoRows(err)
	}
	if runSessionID != p.SessionID {
		return ChatProposal{}, false, ErrNotFound
	}

	existing, err := scanChatProposal(tx.QueryRowContext(ctx, `
		SELECT `+chatProposalColumns+` FROM chat_proposals
		WHERE run_id = ? AND user_id = ? AND tool_name = ? AND args_digest = ?
		  AND status IN (?, ?, ?, ?)
		  AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)
		ORDER BY created_at DESC, id DESC LIMIT 1`,
		p.RunID, p.UserID, p.ToolName, p.ArgsDigest,
		ChatProposalStatusPending, ChatProposalStatusConfirmed, ChatProposalStatusExecuting, ChatProposalStatusExecuted,
		p.UserID, childID))
	if err == nil {
		return existing, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return ChatProposal{}, false, err
	}

	id, err := newChatID()
	if err != nil {
		return ChatProposal{}, false, err
	}
	args := string(p.ArgsJSON)
	summary := string(p.SummaryJSON)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO chat_proposals (id, user_id, session_id, run_id, auth_session_hash, tool_name,
			args_json, args_digest, summary_json, status, idempotency_key, expires_at, result_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)`,
		id, p.UserID, p.SessionID, p.RunID, p.AuthSessionHash, p.ToolName,
		args, p.ArgsDigest, summary, ChatProposalStatusPending, id, formatTime(p.ExpiresAt), formatTime(p.Now)); err != nil {
		return ChatProposal{}, false, fmt.Errorf("insert chat proposal: %w", err)
	}
	proposal := ChatProposal{
		ID: id, UserID: p.UserID, SessionID: p.SessionID, RunID: p.RunID,
		AuthSessionHash: p.AuthSessionHash, ToolName: p.ToolName,
		ArgsJSON: p.ArgsJSON, ArgsDigest: p.ArgsDigest, SummaryJSON: p.SummaryJSON,
		Status: ChatProposalStatusPending, IdempotencyKey: id,
		ExpiresAt: p.ExpiresAt, ResultJSON: []byte{}, CreatedAt: p.Now,
	}
	if err := tx.Commit(); err != nil {
		return ChatProposal{}, false, fmt.Errorf("commit chat proposal: %w", err)
	}
	return proposal, false, nil
}

// ChatProposalByID loads a proposal owned by the current child's user.
func (s *Store) ChatProposalByID(ctx context.Context, userID int64, proposalID string) (ChatProposal, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatProposal{}, err
	}
	return scanChatProposal(s.db.QueryRowContext(ctx,
		`SELECT `+chatProposalColumns+` FROM chat_proposals
		 WHERE id = ? AND user_id = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		proposalID, userID, userID, childID))
}

// ListChatProposalsByRun lists proposals of a run owned by the current child.
func (s *Store) ListChatProposalsByRun(ctx context.Context, userID int64, runID string) ([]ChatProposal, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := ensureChatRunOwned(ctx, s.db, userID, childID, runID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+chatProposalColumns+` FROM chat_proposals
		 WHERE run_id = ? AND user_id = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)
		 ORDER BY created_at ASC, id ASC`,
		runID, userID, userID, childID)
	if err != nil {
		return nil, fmt.Errorf("list chat proposals: %w", err)
	}
	defer rows.Close()
	var out []ChatProposal
	for rows.Next() {
		p, err := scanChatProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ConfirmChatProposal transitions one pending proposal to confirmed. It is
// bound to the initiating login session and rejects expired proposals.
func (s *Store) ConfirmChatProposal(ctx context.Context, userID int64, proposalID, authSessionHash string, now time.Time) (ChatProposal, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatProposal{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ChatProposal{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	p, err := scanChatProposal(tx.QueryRowContext(ctx,
		`SELECT `+chatProposalColumns+` FROM chat_proposals
		 WHERE id = ? AND user_id = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		proposalID, userID, userID, childID))
	if err != nil {
		return ChatProposal{}, err
	}
	if p.AuthSessionHash != authSessionHash {
		return ChatProposal{}, ErrChatProposalWrongDevice
	}
	if p.Status != ChatProposalStatusPending {
		return ChatProposal{}, ErrChatProposalConflict
	}
	if !p.ExpiresAt.After(now) {
		if _, err := tx.ExecContext(ctx,
			`UPDATE chat_proposals SET status = ?, decided_at = ?
			 WHERE id = ? AND user_id = ? AND status = ?
			   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
			ChatProposalStatusExpired, formatTime(now), proposalID, userID, ChatProposalStatusPending, userID, childID); err != nil {
			return ChatProposal{}, fmt.Errorf("expire chat proposal: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return ChatProposal{}, fmt.Errorf("commit expired proposal: %w", err)
		}
		return ChatProposal{}, ErrChatProposalExpired
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE chat_proposals SET status = ?, decided_at = ?
		 WHERE id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		ChatProposalStatusConfirmed, formatTime(now), proposalID, userID, ChatProposalStatusPending, userID, childID)
	if err != nil {
		return ChatProposal{}, fmt.Errorf("confirm chat proposal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ChatProposal{}, fmt.Errorf("confirm chat proposal: %w", err)
	}
	if n == 0 {
		return ChatProposal{}, ErrChatProposalConflict
	}
	if err := tx.Commit(); err != nil {
		return ChatProposal{}, fmt.Errorf("commit confirm proposal: %w", err)
	}
	p.Status = ChatProposalStatusConfirmed
	p.DecidedAt = &now
	return p, nil
}

// CancelChatProposal cancels a pending proposal on the initiating device.
func (s *Store) CancelChatProposal(ctx context.Context, userID int64, proposalID, authSessionHash string, now time.Time) (ChatProposal, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatProposal{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ChatProposal{}, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	p, err := scanChatProposal(tx.QueryRowContext(ctx,
		`SELECT `+chatProposalColumns+` FROM chat_proposals
		 WHERE id = ? AND user_id = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		proposalID, userID, userID, childID))
	if err != nil {
		return ChatProposal{}, err
	}
	if p.AuthSessionHash != authSessionHash {
		return ChatProposal{}, ErrChatProposalWrongDevice
	}
	if p.Status != ChatProposalStatusPending {
		return ChatProposal{}, ErrChatProposalConflict
	}
	if !p.ExpiresAt.After(now) {
		if _, err := tx.ExecContext(ctx,
			`UPDATE chat_proposals SET status = ?, decided_at = ?
			 WHERE id = ? AND user_id = ? AND status = ?
			   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
			ChatProposalStatusExpired, formatTime(now), proposalID, userID, ChatProposalStatusPending, userID, childID); err != nil {
			return ChatProposal{}, fmt.Errorf("expire chat proposal: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return ChatProposal{}, fmt.Errorf("commit expired proposal: %w", err)
		}
		return ChatProposal{}, ErrChatProposalExpired
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE chat_proposals SET status = ?, decided_at = ?
		 WHERE id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		ChatProposalStatusCanceled, formatTime(now), proposalID, userID, ChatProposalStatusPending, userID, childID)
	if err != nil {
		return ChatProposal{}, fmt.Errorf("cancel chat proposal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ChatProposal{}, fmt.Errorf("cancel chat proposal: %w", err)
	}
	if n == 0 {
		return ChatProposal{}, ErrChatProposalConflict
	}
	if err := tx.Commit(); err != nil {
		return ChatProposal{}, fmt.Errorf("commit cancel proposal: %w", err)
	}
	p.Status = ChatProposalStatusCanceled
	p.DecidedAt = &now
	return p, nil
}

// ExpireChatProposal moves a pending proposal to expired.
func (s *Store) ExpireChatProposal(ctx context.Context, userID int64, proposalID string, now time.Time) (ChatProposal, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatProposal{}, err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE chat_proposals SET status = ?, decided_at = ?
		 WHERE id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		ChatProposalStatusExpired, formatTime(now), proposalID, userID, ChatProposalStatusPending, userID, childID)
	if err != nil {
		return ChatProposal{}, fmt.Errorf("expire chat proposal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ChatProposal{}, fmt.Errorf("expire chat proposal: %w", err)
	}
	if n == 0 {
		if _, err := s.ChatProposalByID(ctx, userID, proposalID); err != nil {
			return ChatProposal{}, err
		}
		return ChatProposal{}, ErrChatProposalConflict
	}
	return s.ChatProposalByID(ctx, userID, proposalID)
}

// ClaimChatProposal atomically claims a confirmed proposal for execution.
func (s *Store) ClaimChatProposal(ctx context.Context, userID int64, proposalID string, now time.Time) (ChatProposal, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return ChatProposal{}, err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE chat_proposals SET status = ?
		 WHERE id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		ChatProposalStatusExecuting, proposalID, userID, ChatProposalStatusConfirmed, userID, childID)
	if err != nil {
		return ChatProposal{}, fmt.Errorf("claim chat proposal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ChatProposal{}, fmt.Errorf("claim chat proposal: %w", err)
	}
	if n == 0 {
		if _, err := s.ChatProposalByID(ctx, userID, proposalID); err != nil {
			return ChatProposal{}, err
		}
		return ChatProposal{}, ErrChatProposalConflict
	}
	return s.ChatProposalByID(ctx, userID, proposalID)
}

// FinishChatProposal records the result of one executing proposal.
func (s *Store) FinishChatProposal(ctx context.Context, userID int64, proposalID, status string, resultJSON []byte, now time.Time) error {
	if status != ChatProposalStatusExecuted && status != ChatProposalStatusFailed {
		return ErrChatProposalConflict
	}
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE chat_proposals SET status = ?, result_json = ?, decided_at = ?
		 WHERE id = ? AND user_id = ? AND status = ?
		   AND session_id IN (SELECT id FROM chat_sessions WHERE user_id = ? AND child_id = ?)`,
		status, string(resultJSON), formatTime(now), proposalID, userID, ChatProposalStatusExecuting, userID, childID)
	if err != nil {
		return fmt.Errorf("finish chat proposal: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("finish chat proposal: %w", err)
	}
	if n == 0 {
		if _, err := s.ChatProposalByID(ctx, userID, proposalID); err != nil {
			return err
		}
		return ErrChatProposalConflict
	}
	return nil
}

// InvalidateChatProposals invalidates unfinished proposals of one run.
func (s *Store) InvalidateChatProposals(ctx context.Context, userID int64, runID string, now time.Time) error {
	return invalidateRunProposals(ctx, s.db, userID, runID, now)
}

// UserWordByID loads a word and its notebook, both scoped to userID.
func (s *Store) UserWordByID(ctx context.Context, userID, wordID int64) (Word, Notebook, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return Word{}, Notebook{}, err
	}
	w, err := scanWord(s.db.QueryRowContext(ctx, `
		SELECT w.id, w.notebook_id, w.word, w.phonetic, w.translation, w.definition, w.examples_json,
		       w.proficiency, w.added_at, w.last_reviewed_at, w.review_count
		FROM words w JOIN notebooks n ON n.id = w.notebook_id
		WHERE w.id = ? AND n.user_id = ? AND n.child_id = ?`, wordID, userID, childID))
	if err != nil {
		return Word{}, Notebook{}, err
	}
	nb, err := s.NotebookByID(ctx, userID, w.NotebookID)
	if err != nil {
		return Word{}, Notebook{}, err
	}
	return w, nb, nil
}
