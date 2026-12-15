package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func startTestChat(t *testing.T, st *Store, userID int64, sessionID, title, idem, authHash, model string, now time.Time) StartChatRunResult {
	t.Helper()
	res, err := st.StartChatRun(context.Background(), StartChatRunParams{
		UserID:          userID,
		SessionID:       sessionID,
		SessionTitle:    title,
		UserBlocks:      []byte(`[{"type":"text","text":"` + title + `"}]`),
		IdempotencyKey:  idem,
		AuthSessionHash: authHash,
		Model:           model,
		Now:             now,
		StaleAfter:      10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("StartChatRun(%s): %v", idem, err)
	}
	return res
}

func TestStartChatRunIsIdempotentAndCreatesSessionOnFirstSend(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	chatNow := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	p := StartChatRunParams{
		UserID: u1.ID, SessionTitle: "apple 怎么用",
		UserBlocks:     []byte(`[{"type":"text","text":"apple 怎么用"}]`),
		IdempotencyKey: "k1", AuthSessionHash: "auth-a", Model: "m",
		Now: chatNow, StaleAfter: 10 * time.Minute,
	}
	first, err := st.StartChatRun(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	again, err := st.StartChatRun(context.Background(), p)
	if err != nil || !again.Duplicate || again.Run.RunID != first.Run.RunID || again.Session.ID != first.Session.ID {
		t.Fatalf("duplicate=%+v err=%v", again, err)
	}
	if first.Session.Title != "apple 怎么用" || first.Run.Status != ChatRunStatusRunning {
		t.Fatalf("%+v", first)
	}
	page, err := st.ListChatMessages(context.Background(), u1.ID, first.Session.ID, 0, 50)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Role != ChatRoleUser {
		t.Fatalf("messages=%+v err=%v", page, err)
	}
	if got := len(first.Session.ID); got != 32 {
		t.Fatalf("session id length = %d, want 32 hex", got)
	}
}

func TestStartChatRunRejectsActiveAndTakesOverStale(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	first := startTestChat(t, st, u1.ID, "", "第一问", "k1", "auth-a", "m", now)

	_, err = st.StartChatRun(ctx, StartChatRunParams{
		UserID: u1.ID, SessionID: first.Session.ID, UserBlocks: []byte(`[]`),
		IdempotencyKey: "k2", AuthSessionHash: "auth-a", Model: "m",
		Now: now.Add(time.Minute), StaleAfter: 10 * time.Minute,
	})
	if !errors.Is(err, ErrChatRunActive) {
		t.Fatalf("second start error = %v, want ErrChatRunActive", err)
	}

	old := now.Add(-20 * time.Minute)
	if _, err := st.db.ExecContext(ctx, `UPDATE chat_runs SET started_at = ? WHERE run_id = ?`, formatTime(old), first.Run.RunID); err != nil {
		t.Fatal(err)
	}
	second, err := st.StartChatRun(ctx, StartChatRunParams{
		UserID: u1.ID, SessionID: first.Session.ID, UserBlocks: []byte(`[]`),
		IdempotencyKey: "k3", AuthSessionHash: "auth-a", Model: "m",
		Now: now, StaleAfter: 10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("stale takeover: %v", err)
	}
	if second.Run.RunID == first.Run.RunID || second.Run.Status != ChatRunStatusRunning {
		t.Fatalf("second=%+v", second)
	}
	oldRun, err := st.ChatRunByRunID(ctx, u1.ID, first.Run.RunID)
	if err != nil || oldRun.Status != ChatRunStatusFailed || oldRun.ErrorCode != "interrupted" {
		t.Fatalf("old run = %+v err=%v", oldRun, err)
	}
}

func TestChatDataIsIsolatedPerAccount(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	u2, _, err := st.CreateUser(ctx, "child", "hash", "孩子的本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	first := startTestChat(t, st, u1.ID, "", "apple", "k1", "auth-a", "m", now)
	if err := st.AppendChatRunEvent(ctx, u1.ID, first.Run.RunID, 1, []byte(`{"type":"text_delta"}`), now); err != nil {
		t.Fatal(err)
	}
	p, _, err := st.CreateChatProposal(ctx, CreateChatProposalParams{
		UserID: u1.ID, SessionID: first.Session.ID, RunID: first.Run.RunID,
		AuthSessionHash: "auth-a", ToolName: "add_word",
		ArgsJSON: []byte(`{}`), ArgsDigest: "d1", SummaryJSON: []byte(`{}`),
		ExpiresAt: now.Add(10 * time.Minute), Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Minute)

	if _, err := st.ChatSessionByID(ctx, u2.ID, first.Session.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("SessionByID = %v", err)
	}
	if _, err := st.ListChatMessages(ctx, u2.ID, first.Session.ID, 0, 50); !errors.Is(err, ErrNotFound) {
		t.Errorf("ListMessages = %v", err)
	}
	if page, err := st.ListChatSessions(ctx, u2.ID, "", 30); err != nil || len(page.Sessions) != 0 {
		t.Errorf("u2 sessions = %+v err=%v", page, err)
	}
	if err := st.RenameChatSession(ctx, u2.ID, first.Session.ID, "偷看", later); !errors.Is(err, ErrNotFound) {
		t.Errorf("Rename = %v", err)
	}
	if err := st.DeleteChatSession(ctx, u2.ID, first.Session.ID, later); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete = %v", err)
	}
	if _, err := st.ChatRunByRunID(ctx, u2.ID, first.Run.RunID); !errors.Is(err, ErrNotFound) {
		t.Errorf("RunByID = %v", err)
	}
	if _, err := st.ListChatRunEvents(ctx, u2.ID, first.Run.RunID, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("ListEvents = %v", err)
	}
	if _, err := st.ChatProposalByID(ctx, u2.ID, p.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("ProposalByID = %v", err)
	}
	if _, err := st.ConfirmChatProposal(ctx, u2.ID, p.ID, "auth-a", later); !errors.Is(err, ErrNotFound) {
		t.Errorf("Confirm = %v", err)
	}
	if _, err := st.CancelChatProposal(ctx, u2.ID, p.ID, "auth-a", later); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel = %v", err)
	}
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u2.ID, RunID: first.Run.RunID, Status: ChatRunStatusDone,
		AssistantBlocks: []byte(`[]`), AssistantStatus: ChatMessageStatusDone, Now: later,
	}); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrChatRunNotRunning) {
		t.Errorf("FinishRun = %v", err)
	}
	if err := st.AppendChatRunEvent(ctx, u2.ID, first.Run.RunID, 2, []byte(`{}`), later); !errors.Is(err, ErrNotFound) {
		t.Errorf("AppendEvent = %v", err)
	}
	if _, err := st.ExpireChatProposal(ctx, u2.ID, p.ID, later); !errors.Is(err, ErrNotFound) {
		t.Errorf("Expire = %v", err)
	}
	if _, err := st.ClaimChatProposal(ctx, u2.ID, p.ID, later); !errors.Is(err, ErrNotFound) {
		t.Errorf("Claim = %v", err)
	}
	if err := st.FinishChatProposal(ctx, u2.ID, p.ID, ChatProposalStatusExecuted, []byte(`{}`), later); !errors.Is(err, ErrNotFound) {
		t.Errorf("FinishProposal = %v", err)
	}

	// u1 data unchanged.
	sess, err := st.ChatSessionByID(ctx, u1.ID, first.Session.ID)
	if err != nil || sess.Title != "apple" {
		t.Fatalf("u1 session changed: %+v err=%v", sess, err)
	}
	run, err := st.ChatRunByRunID(ctx, u1.ID, first.Run.RunID)
	if err != nil || run.Status != ChatRunStatusRunning {
		t.Fatalf("u1 run changed: %+v err=%v", run, err)
	}
	gotP, err := st.ChatProposalByID(ctx, u1.ID, p.ID)
	if err != nil || gotP.Status != ChatProposalStatusPending {
		t.Fatalf("u1 proposal changed: %+v err=%v", gotP, err)
	}
	events, err := st.ListChatRunEvents(ctx, u1.ID, first.Run.RunID, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("u1 events = %+v err=%v", events, err)
	}
}

func TestChatPaginationIsStable(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	for i := 1; i <= 3; i++ {
		startTestChat(t, st, u1.ID, "", "会话", "sess-"+string(rune('0'+i)), "auth-a", "m", base.Add(time.Duration(i)*time.Minute))
	}
	page1, err := st.ListChatSessions(ctx, u1.ID, "", 2)
	if err != nil || len(page1.Sessions) != 2 || page1.NextCursor == "" {
		t.Fatalf("page1=%+v err=%v", page1, err)
	}
	if !page1.Sessions[0].UpdatedAt.After(page1.Sessions[1].UpdatedAt) {
		t.Fatalf("sessions not newest first: %+v", page1.Sessions)
	}
	page2, err := st.ListChatSessions(ctx, u1.ID, page1.NextCursor, 2)
	if err != nil || len(page2.Sessions) != 1 || page2.NextCursor != "" {
		t.Fatalf("page2=%+v err=%v", page2, err)
	}

	// Produce 5 messages in one session: initial user(1), assistant(2),
	// user(3), assistant(4), user(5).
	now := base.Add(time.Hour)
	run1 := startTestChat(t, st, u1.ID, "", "hello", "m1", "auth-a", "m", now)
	sessionID := run1.Session.ID
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u1.ID, RunID: run1.Run.RunID, Status: ChatRunStatusDone,
		AssistantBlocks: []byte(`[{"type":"text","text":"a1"}]`), AssistantStatus: ChatMessageStatusDone, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	run2 := startTestChat(t, st, u1.ID, sessionID, "again", "m2", "auth-a", "m", now.Add(time.Minute))
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u1.ID, RunID: run2.Run.RunID, Status: ChatRunStatusDone,
		AssistantBlocks: []byte(`[{"type":"text","text":"a2"}]`), AssistantStatus: ChatMessageStatusDone, Now: now.Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	startTestChat(t, st, u1.ID, sessionID, "third", "m3", "auth-a", "m", now.Add(2*time.Minute))

	p1, err := st.ListChatMessages(ctx, u1.ID, sessionID, 0, 2)
	if err != nil || len(p1.Messages) != 2 || !p1.HasMore || p1.NextBefore != 4 || p1.Messages[0].Seq != 4 || p1.Messages[1].Seq != 5 {
		t.Fatalf("messages p1=%+v err=%v", p1, err)
	}
	p2, err := st.ListChatMessages(ctx, u1.ID, sessionID, p1.NextBefore, 2)
	if err != nil || len(p2.Messages) != 2 || !p2.HasMore || p2.NextBefore != 2 || p2.Messages[0].Seq != 2 || p2.Messages[1].Seq != 3 {
		t.Fatalf("messages p2=%+v err=%v", p2, err)
	}
	p3, err := st.ListChatMessages(ctx, u1.ID, sessionID, p2.NextBefore, 2)
	if err != nil || len(p3.Messages) != 1 || p3.HasMore || p3.NextBefore != 1 || p3.Messages[0].Seq != 1 {
		t.Fatalf("messages p3=%+v err=%v", p3, err)
	}
	p4, err := st.ListChatMessages(ctx, u1.ID, sessionID, p3.NextBefore, 2)
	if err != nil || len(p4.Messages) != 0 || p4.HasMore || p4.NextBefore != 0 {
		t.Fatalf("messages p4=%+v err=%v", p4, err)
	}
}

func TestFinishChatRunFinalizesMessageAndInvalidatesProposals(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	run := startTestChat(t, st, u1.ID, "", "问题", "k1", "auth-a", "m", now)

	newProposal := func(tool, digest string) ChatProposal {
		p, _, err := st.CreateChatProposal(ctx, CreateChatProposalParams{
			UserID: u1.ID, SessionID: run.Session.ID, RunID: run.Run.RunID,
			AuthSessionHash: "auth-a", ToolName: tool, ArgsJSON: []byte(`{}`),
			ArgsDigest: digest, SummaryJSON: []byte(`{}`),
			ExpiresAt: now.Add(10 * time.Minute), Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	confirmed := newProposal("rename_notebook", "d1")
	if _, err := st.ConfirmChatProposal(ctx, u1.ID, confirmed.ID, "auth-a", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	executing := newProposal("delete_group", "d2")
	if _, err := st.ConfirmChatProposal(ctx, u1.ID, executing.ID, "auth-a", now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimChatProposal(ctx, u1.ID, executing.ID, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	pending := newProposal("add_word", "d3")

	finishNow := now.Add(2 * time.Minute)
	blocks := []byte(`[{"type":"text","text":"你好"}]`)
	msg, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u1.ID, RunID: run.Run.RunID, Status: ChatRunStatusDone,
		AssistantBlocks: blocks, AssistantStatus: ChatMessageStatusDone, Now: finishNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Role != ChatRoleAssistant || msg.Status != ChatMessageStatusDone || msg.Seq != 2 || string(msg.Blocks) != string(blocks) {
		t.Fatalf("assistant message = %+v", msg)
	}
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u1.ID, RunID: run.Run.RunID, Status: ChatRunStatusDone,
		AssistantBlocks: []byte(`[]`), AssistantStatus: ChatMessageStatusDone, Now: finishNow,
	}); !errors.Is(err, ErrChatRunNotRunning) {
		t.Fatalf("second finish = %v, want ErrChatRunNotRunning", err)
	}
	for id, want := range map[string]string{
		pending.ID:   ChatProposalStatusInvalidated,
		confirmed.ID: ChatProposalStatusInvalidated,
		executing.ID: ChatProposalStatusUnknown,
	} {
		p, err := st.ChatProposalByID(ctx, u1.ID, id)
		if err != nil || p.Status != want {
			t.Fatalf("proposal %s status = %q err=%v, want %q", id, p.Status, err, want)
		}
	}
	sess, err := st.ChatSessionByID(ctx, u1.ID, run.Session.ID)
	if err != nil || !sess.UpdatedAt.Equal(finishNow) {
		t.Fatalf("session updated_at = %v err=%v, want %v", sess.UpdatedAt, err, finishNow)
	}
}

func TestChatProposalTransitionsAreSingleWinner(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	run := startTestChat(t, st, u1.ID, "", "问题", "k1", "auth-a", "m", now)
	create := func(tool, digest string, expires time.Time) ChatProposal {
		p, reused, err := st.CreateChatProposal(ctx, CreateChatProposalParams{
			UserID: u1.ID, SessionID: run.Session.ID, RunID: run.Run.RunID,
			AuthSessionHash: "auth-a", ToolName: tool, ArgsJSON: []byte(`{"x":1}`),
			ArgsDigest: digest, SummaryJSON: []byte(`{"subject":"x"}`),
			ExpiresAt: expires, Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		if reused {
			t.Fatalf("unexpected reuse for %s", tool)
		}
		return p
	}
	p1 := create("add_word", "d1", now.Add(10*time.Minute))
	reused, isReused, err := st.CreateChatProposal(ctx, CreateChatProposalParams{
		UserID: u1.ID, SessionID: run.Session.ID, RunID: run.Run.RunID,
		AuthSessionHash: "auth-a", ToolName: "add_word", ArgsJSON: []byte(`{"x":1}`),
		ArgsDigest: "d1", SummaryJSON: []byte(`{}`), ExpiresAt: now.Add(10 * time.Minute), Now: now,
	})
	if err != nil || !isReused || reused.ID != p1.ID {
		t.Fatalf("reuse = %+v reused=%v err=%v", reused, isReused, err)
	}
	p2 := create("add_word", "d2", now.Add(10*time.Minute))
	if p2.ID == p1.ID {
		t.Fatal("different digest must create a new proposal")
	}

	if _, err := st.ConfirmChatProposal(ctx, u1.ID, p1.ID, "other-session", now); !errors.Is(err, ErrChatProposalWrongDevice) {
		t.Fatalf("wrong device confirm = %v", err)
	}
	if got, _ := st.ChatProposalByID(ctx, u1.ID, p1.ID); got.Status != ChatProposalStatusPending {
		t.Fatalf("wrong device changed status: %q", got.Status)
	}
	if _, err := st.ConfirmChatProposal(ctx, u1.ID, p1.ID, "auth-a", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimChatProposal(ctx, u1.ID, p1.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimChatProposal(ctx, u1.ID, p1.ID, now); !errors.Is(err, ErrChatProposalConflict) {
		t.Fatalf("second claim = %v", err)
	}
	if err := st.FinishChatProposal(ctx, u1.ID, p1.ID, ChatProposalStatusExecuted, []byte(`{"ok":true}`), now); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.ChatProposalByID(ctx, u1.ID, p1.ID); got.Status != ChatProposalStatusExecuted || string(got.ResultJSON) != `{"ok":true}` {
		t.Fatalf("executed proposal = %+v", got)
	}
	if _, err := st.ClaimChatProposal(ctx, u1.ID, p1.ID, now); !errors.Is(err, ErrChatProposalConflict) {
		t.Fatalf("claim executed = %v", err)
	}
	if _, err := st.ConfirmChatProposal(ctx, u1.ID, p1.ID, "auth-a", now); !errors.Is(err, ErrChatProposalConflict) {
		t.Fatalf("confirm executed = %v", err)
	}
	if _, err := st.CancelChatProposal(ctx, u1.ID, p1.ID, "auth-a", now); !errors.Is(err, ErrChatProposalConflict) {
		t.Fatalf("cancel executed = %v", err)
	}

	expiring := create("remove_word", "d3", now.Add(time.Minute))
	if _, err := st.ConfirmChatProposal(ctx, u1.ID, expiring.ID, "auth-a", now.Add(2*time.Minute)); !errors.Is(err, ErrChatProposalExpired) {
		t.Fatalf("expired confirm = %v", err)
	}
	if got, _ := st.ChatProposalByID(ctx, u1.ID, expiring.ID); got.Status != ChatProposalStatusExpired {
		t.Fatalf("expired status = %q", got.Status)
	}

	cancelable := create("create_group", "d4", now.Add(10*time.Minute))
	if _, err := st.CancelChatProposal(ctx, u1.ID, cancelable.ID, "wrong", now); !errors.Is(err, ErrChatProposalWrongDevice) {
		t.Fatalf("wrong device cancel = %v", err)
	}
	if _, err := st.CancelChatProposal(ctx, u1.ID, cancelable.ID, "auth-a", now); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.ChatProposalByID(ctx, u1.ID, cancelable.ID); got.Status != ChatProposalStatusCanceled {
		t.Fatalf("canceled status = %q", got.Status)
	}
	if _, err := st.CancelChatProposal(ctx, u1.ID, cancelable.ID, "auth-a", now); !errors.Is(err, ErrChatProposalConflict) {
		t.Fatalf("second cancel = %v", err)
	}

	expireMe := create("delete_group", "d5", now.Add(10*time.Minute))
	if _, err := st.ExpireChatProposal(ctx, u1.ID, expireMe.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExpireChatProposal(ctx, u1.ID, expireMe.ID, now); !errors.Is(err, ErrChatProposalConflict) {
		t.Fatalf("second expire = %v", err)
	}
}

func TestMarkInterruptedChatRunsAndDeleteCascade(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	u2, _, err := st.CreateUser(ctx, "child", "hash", "孩子的本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	run1 := startTestChat(t, st, u1.ID, "", "一", "k1", "auth-a", "m", now)
	run2 := startTestChat(t, st, u2.ID, "", "二", "k2", "auth-b", "m", now)
	create := func(run StartChatRunResult, tool, digest string) ChatProposal {
		p, _, err := st.CreateChatProposal(ctx, CreateChatProposalParams{
			UserID: u1.ID, SessionID: run.Session.ID, RunID: run.Run.RunID,
			AuthSessionHash: "auth-a", ToolName: tool, ArgsJSON: []byte(`{}`),
			ArgsDigest: digest, SummaryJSON: []byte(`{}`),
			ExpiresAt: now.Add(10 * time.Minute), Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	confirmed := create(run1, "rename_notebook", "d1")
	if _, err := st.ConfirmChatProposal(ctx, u1.ID, confirmed.ID, "auth-a", now); err != nil {
		t.Fatal(err)
	}
	executing := create(run1, "delete_group", "d2")
	if _, err := st.ConfirmChatProposal(ctx, u1.ID, executing.ID, "auth-a", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimChatProposal(ctx, u1.ID, executing.ID, now); err != nil {
		t.Fatal(err)
	}
	pending := create(run1, "add_word", "d3")

	later := now.Add(time.Minute)
	n, err := st.MarkInterruptedChatRuns(ctx, later)
	if err != nil || n != 2 {
		t.Fatalf("MarkInterruptedChatRuns = %d err=%v, want 2", n, err)
	}
	for _, tc := range []struct {
		userID int64
		runID  string
	}{{u1.ID, run1.Run.RunID}, {u2.ID, run2.Run.RunID}} {
		run, err := st.ChatRunByRunID(ctx, tc.userID, tc.runID)
		if err != nil || run.Status != ChatRunStatusFailed || run.ErrorCode != "interrupted" || run.FinishedAt == nil || !run.FinishedAt.Equal(later) {
			t.Fatalf("interrupted run = %+v err=%v", run, err)
		}
	}
	for id, want := range map[string]string{
		pending.ID:   ChatProposalStatusInvalidated,
		confirmed.ID: ChatProposalStatusInvalidated,
		executing.ID: ChatProposalStatusUnknown,
	} {
		p, err := st.ChatProposalByID(ctx, u1.ID, id)
		if err != nil || p.Status != want {
			t.Fatalf("proposal %s = %q err=%v, want %q", id, p.Status, err, want)
		}
	}

	// Cascade: fresh session with run, event, proposal, then delete.
	cascadeRun := startTestChat(t, st, u1.ID, "", "删除我", "k3", "auth-a", "m", later)
	if err := st.AppendChatRunEvent(ctx, u1.ID, cascadeRun.Run.RunID, 1, []byte(`{"type":"text_delta"}`), later); err != nil {
		t.Fatal(err)
	}
	cascadeProposal, _, err := st.CreateChatProposal(ctx, CreateChatProposalParams{
		UserID: u1.ID, SessionID: cascadeRun.Session.ID, RunID: cascadeRun.Run.RunID,
		AuthSessionHash: "auth-a", ToolName: "add_word", ArgsJSON: []byte(`{}`),
		ArgsDigest: "d9", SummaryJSON: []byte(`{}`), ExpiresAt: later.Add(10 * time.Minute), Now: later,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteChatSession(ctx, u1.ID, cascadeRun.Session.ID, later); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ChatSessionByID(ctx, u1.ID, cascadeRun.Session.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("session after delete = %v", err)
	}
	if _, err := st.ListChatMessages(ctx, u1.ID, cascadeRun.Session.ID, 0, 50); !errors.Is(err, ErrNotFound) {
		t.Errorf("messages after delete = %v", err)
	}
	if _, err := st.ChatRunByRunID(ctx, u1.ID, cascadeRun.Run.RunID); !errors.Is(err, ErrNotFound) {
		t.Errorf("run after delete = %v", err)
	}
	if _, err := st.ListChatRunEvents(ctx, u1.ID, cascadeRun.Run.RunID, 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("events after delete = %v", err)
	}
	if _, err := st.ChatProposalByID(ctx, u1.ID, cascadeProposal.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("proposal after delete = %v", err)
	}

	w, err := st.AddWord(ctx, nb.ID, Word{Word: "apple", Translation: "苹果"})
	if err != nil {
		t.Fatal(err)
	}
	gotWord, gotNB, err := st.UserWordByID(ctx, u1.ID, w.ID)
	if err != nil || gotWord.Word != "apple" || gotNB.ID != nb.ID {
		t.Fatalf("UserWordByID = %+v %+v err=%v", gotWord, gotNB, err)
	}
	if _, _, err := st.UserWordByID(ctx, u2.ID, w.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign UserWordByID = %v", err)
	}
	if _, _, err := st.UserWordByID(ctx, u1.ID, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing UserWordByID = %v", err)
	}
}

func TestMarkInterruptedChatRunsWritesTerminalEventAndMessage(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u1, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	run := startTestChat(t, st, u1.ID, "", "问题", "k1", "auth-a", "m", now)
	if err := st.AppendChatRunEvent(ctx, u1.ID, run.Run.RunID, 1, []byte(`{"seq":1,"type":"text_delta","text":"半句"}`), now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Minute)
	if _, err := st.MarkInterruptedChatRuns(ctx, later); err != nil {
		t.Fatal(err)
	}
	page, err := st.ListChatMessages(ctx, u1.ID, run.Session.ID, 0, 50)
	if err != nil || len(page.Messages) != 2 || page.Messages[1].Role != ChatRoleAssistant ||
		page.Messages[1].Status != ChatMessageStatusError {
		t.Fatalf("messages after interrupt = %+v err=%v", page, err)
	}
	var blocks []map[string]any
	if err := json.Unmarshal(page.Messages[1].Blocks, &blocks); err != nil || len(blocks) != 1 {
		t.Fatalf("interrupted blocks = %s err=%v", page.Messages[1].Blocks, err)
	}
	if blocks[0]["type"] != "error" || blocks[0]["code"] != "interrupted" ||
		blocks[0]["retryable"] != true || blocks[0]["run_id"] != run.Run.RunID ||
		blocks[0]["message"] != "回复中断了，请重试。" {
		t.Fatalf("interrupted error block = %+v", blocks[0])
	}
	events, err := st.ListChatRunEvents(ctx, u1.ID, run.Run.RunID, 0)
	if err != nil || len(events) < 2 {
		t.Fatalf("events after interrupt = %+v err=%v", events, err)
	}
	last := events[len(events)-1]
	if !strings.Contains(string(last.Payload), `"type":"error"`) || !strings.Contains(string(last.Payload), `"retryable":true`) {
		t.Fatalf("terminal event = %s", last.Payload)
	}
}

func TestStartChatRunRejectsDuplicateRetryForSameOriginalRun(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, _, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)
	base := startTestChat(t, st, u.ID, "", "问题", "k1", "auth-a", "m", now)
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u.ID, RunID: base.Run.RunID, Status: ChatRunStatusFailed,
		ErrorCode: "model_error", AssistantBlocks: []byte(`[]`), AssistantStatus: ChatMessageStatusError, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	retryParams := func(idem string) StartChatRunParams {
		return StartChatRunParams{
			UserID: u.ID, SessionID: base.Session.ID, UserMessageID: base.UserMessage.ID,
			IdempotencyKey: idem, AuthSessionHash: "auth-a", RetryOfRunID: base.Run.RunID,
			Model: "m", Now: now.Add(time.Minute), StaleAfter: time.Minute,
		}
	}
	r1, err := st.StartChatRun(ctx, retryParams("r1"))
	if err != nil {
		t.Fatalf("first retry: %v", err)
	}
	has, err := st.HasRetryForRun(ctx, u.ID, base.Run.RunID)
	if err != nil || !has {
		t.Fatalf("HasRetryForRun running = %v err=%v", has, err)
	}
	ids, err := st.RetriedRunIDs(ctx, u.ID, base.Session.ID)
	if err != nil || !ids[base.Run.RunID] {
		t.Fatalf("RetriedRunIDs running = %v err=%v", ids, err)
	}
	if _, err := st.StartChatRun(ctx, retryParams("r2")); !errors.Is(err, ErrChatRunAlreadyRetried) {
		t.Fatalf("second retry while running = %v, want ErrChatRunAlreadyRetried", err)
	}
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u.ID, RunID: r1.Run.RunID, Status: ChatRunStatusDone,
		AssistantBlocks: []byte(`[{"type":"text","text":"好"}]`), AssistantStatus: ChatMessageStatusDone, Now: now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.StartChatRun(ctx, retryParams("r3")); !errors.Is(err, ErrChatRunAlreadyRetried) {
		t.Fatalf("retry after success = %v, want ErrChatRunAlreadyRetried", err)
	}
	// Replaying the original successful retry idempotency key still dedupes.
	again, err := st.StartChatRun(ctx, retryParams("r1"))
	if err != nil || !again.Duplicate || again.Run.RunID != r1.Run.RunID {
		t.Fatalf("idempotent replay = %+v err=%v", again, err)
	}

	// A failed retry does not block creating another retry for the same original run.
	base2 := startTestChat(t, st, u.ID, "", "问题2", "k4", "auth-a", "m", now)
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u.ID, RunID: base2.Run.RunID, Status: ChatRunStatusFailed,
		ErrorCode: "model_error", AssistantBlocks: []byte(`[]`), AssistantStatus: ChatMessageStatusError, Now: now,
	}); err != nil {
		t.Fatal(err)
	}
	r2, err := st.StartChatRun(ctx, StartChatRunParams{
		UserID: u.ID, SessionID: base2.Session.ID, UserMessageID: base2.UserMessage.ID,
		IdempotencyKey: "r5", AuthSessionHash: "auth-a", RetryOfRunID: base2.Run.RunID,
		Model: "m", Now: now.Add(time.Minute), StaleAfter: time.Minute,
	})
	if err != nil {
		t.Fatalf("retry base2: %v", err)
	}
	if _, err := st.FinishChatRun(ctx, FinishChatRunParams{
		UserID: u.ID, RunID: r2.Run.RunID, Status: ChatRunStatusFailed,
		ErrorCode: "model_error", AssistantBlocks: []byte(`[]`), AssistantStatus: ChatMessageStatusError, Now: now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if has, err := st.HasRetryForRun(ctx, u.ID, base2.Run.RunID); err != nil || has {
		t.Fatalf("failed retry should not count: has=%v err=%v", has, err)
	}
	if _, err := st.StartChatRun(ctx, StartChatRunParams{
		UserID: u.ID, SessionID: base2.Session.ID, UserMessageID: base2.UserMessage.ID,
		IdempotencyKey: "r6", AuthSessionHash: "auth-a", RetryOfRunID: base2.Run.RunID,
		Model: "m", Now: now.Add(3 * time.Minute), StaleAfter: time.Minute,
	}); err != nil {
		t.Fatalf("retry after failed retry: %v", err)
	}
}
