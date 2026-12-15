package recall

import (
	"errors"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestManagerDoubleAnswerRejected(t *testing.T) {
	m := NewManager()
	m.Begin(1, 10)
	if _, err := m.Answer(1, 10, 99, true); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Answer(1, 10, 99, false); !errors.Is(err, ErrAlreadyAnswered) {
		t.Fatalf("got %v", err)
	}
}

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

func TestManagerCountsAndNotebookSwitch(t *testing.T) {
	m := NewManager()
	st := m.Begin(1, 10)
	if st.NotebookID != 10 || st.Known != 0 || st.Unknown != 0 {
		t.Fatalf("state=%+v", st)
	}
	st, err := m.Answer(1, 10, 1, true)
	if err != nil || st.Known != 1 {
		t.Fatalf("state=%+v err=%v", st, err)
	}
	st, err = m.Answer(1, 10, 2, false)
	if err != nil || st.Unknown != 1 || st.AnsweredWordID != 2 {
		t.Fatalf("state=%+v err=%v", st, err)
	}
	if _, err := m.Answer(1, 11, 3, true); !errors.Is(err, ErrWrongNotebook) {
		t.Fatalf("expected ErrWrongNotebook, got %v", err)
	}
	st = m.Begin(1, 11)
	if st.NotebookID != 11 || st.Known != 0 || st.Unknown != 0 {
		t.Fatalf("switch should reset: %+v", st)
	}
}

func TestManagerUndoAndLastWord(t *testing.T) {
	m := NewManager()
	m.Begin(1, 10)
	m.SetLastWord(1, 42)
	if st := m.Snapshot(1); st.LastWordID != 42 {
		t.Fatalf("state=%+v", st)
	}
	if _, err := m.Answer(1, 10, 42, true); err != nil {
		t.Fatal(err)
	}
	m.UndoAnswer(1, 42)
	st := m.Snapshot(1)
	if st.Known != 0 || st.AnsweredWordID != 0 {
		t.Fatalf("state=%+v", st)
	}
	if _, err := m.Answer(1, 10, 42, true); err != nil {
		t.Fatalf("re-answer after undo should work: %v", err)
	}
	m.Reset(1)
	if st := m.Snapshot(1); st.NotebookID != 0 || st.Known != 0 {
		t.Fatalf("state=%+v", st)
	}
}

func TestManagerRoundStartedAt(t *testing.T) {
	m := NewManager()
	st := m.Begin(1, 10)
	if st.StartedAt.IsZero() {
		t.Fatal("new round should record its start time")
	}
	start := st.StartedAt
	time.Sleep(2 * time.Millisecond)
	if again := m.Begin(1, 10); !again.StartedAt.Equal(start) {
		t.Fatalf("re-entering the same round restarted the timer: %v != %v", again.StartedAt, start)
	}
	if switched := m.Begin(1, 11); !switched.StartedAt.After(start) {
		t.Fatalf("switching notebooks should start a new round: %v", switched.StartedAt)
	}
}

func TestManagerStartSetsScopeAndResets(t *testing.T) {
	m := NewManager()
	scope := store.RecallScope{Kind: store.ScopeGroups, GroupIDs: []int64{2, 1}}
	s := m.Start(1, 10, scope, 0, 0)
	if s.NotebookID != 10 || s.Scope.Kind != store.ScopeGroups || len(s.Scope.GroupIDs) != 2 {
		t.Fatalf("state=%+v", s)
	}
	if _, err := m.Answer(1, 10, 5, true); err != nil {
		t.Fatal(err)
	}
	s = m.Start(1, 10, store.RecallScope{Kind: store.ScopeProficiency, MaxProficiency: 6}, 0, 0)
	if s.Known != 0 || s.Unknown != 0 || s.Scope.Kind != store.ScopeProficiency || s.Scope.MaxProficiency != 6 {
		t.Fatalf("restart should reset: %+v", s)
	}
}

func TestManagerBeginKeepsActiveScope(t *testing.T) {
	m := NewManager()
	m.Start(1, 10, store.RecallScope{Kind: store.ScopeGroups, GroupIDs: []int64{3}}, 0, 0)
	s := m.Begin(1, 10)
	if s.Scope.Kind != store.ScopeGroups || len(s.Scope.GroupIDs) != 1 {
		t.Fatalf("begin should keep scope: %+v", s)
	}
	s = m.Begin(1, 11)
	if s.Scope.Kind != store.ScopeAll || s.NotebookID != 11 {
		t.Fatalf("new notebook should default to all: %+v", s)
	}
}

func TestManagerScopeGroupsAreCopied(t *testing.T) {
	m := NewManager()
	ids := []int64{4, 5}
	m.Start(1, 10, store.RecallScope{Kind: store.ScopeGroups, GroupIDs: ids}, 0, 0)
	ids[0] = 99
	s := m.Snapshot(1)
	s.Scope.GroupIDs[0] = 100
	if got := m.Snapshot(1).Scope.GroupIDs; len(got) != 2 || got[0] != 4 {
		t.Fatalf("state should not share the caller's slice: %v", got)
	}
}

func TestManagerRevealModeRejectsStaleWord(t *testing.T) {
	m := NewManager()
	m.Start(1, 10, store.RecallScope{Kind: store.ScopeAll}, 20, 2)
	if _, err := m.Answer(1, 10, 1, true); err != nil {
		t.Fatal(err)
	}
	// 卡片前进到词 2 后，迟到的词 1 答案必须被拒绝，防止双击重复计数。
	m.SetLastWord(1, 2)
	if _, err := m.Answer(1, 10, 1, true); !errors.Is(err, ErrAlreadyAnswered) {
		t.Fatalf("stale answer got %v", err)
	}
	if st, err := m.Answer(1, 10, 2, false); err != nil || st.Known != 1 || st.Unknown != 1 {
		t.Fatalf("state=%+v err=%v", st, err)
	}
}

func TestManagerRoundIDStableWithinRoundAndNewOnStart(t *testing.T) {
	m := NewManager()
	a := m.Start(1, 10, store.RecallScope{Kind: store.ScopeAll}, 20, 1)
	if a.RoundID == "" {
		t.Fatal("round id must not be empty")
	}
	if got := m.Snapshot(1).RoundID; got != a.RoundID {
		t.Fatalf("snapshot round id = %q, want %q", got, a.RoundID)
	}
	b := m.Start(1, 10, store.RecallScope{Kind: store.ScopeAll}, 20, 1)
	if b.RoundID == a.RoundID {
		t.Fatal("a new round must get a new round id")
	}
}

func TestRecallRevealPhaseTransitions(t *testing.T) {
	m := NewManager()
	st := m.Start(7, 3, store.RecallScope{Kind: store.ScopeAll}, 0, 1)
	_ = st
	m.SetLastWord(7, 42)
	if m.Snapshot(7).Revealed {
		t.Fatal("new card must start hidden")
	}
	if m.Reveal(7, 99, 42) {
		t.Fatal("wrong notebook must not reveal")
	}
	if !m.Reveal(7, 3, 42) || !m.Snapshot(7).Revealed {
		t.Fatal("reveal failed")
	}
	if m.Reveal(7, 3, 42) {
		t.Fatal("second reveal must be false")
	}
	m.SetLastWord(7, 43)
	if m.Snapshot(7).Revealed {
		t.Fatal("next card must hide again")
	}
	if _, err := m.Answer(7, 3, 43, true); err != nil {
		t.Fatal(err)
	}
	if !m.Snapshot(7).Revealed {
		t.Fatal("mode 1 answer page shows meaning")
	}
	// mode 2: reveal marks visible, next card hides, answer does not reveal.
	m.Start(8, 3, store.RecallScope{Kind: store.ScopeAll}, 0, 2)
	m.SetLastWord(8, 50)
	if !m.Reveal(8, 3, 50) {
		t.Fatal("mode2 reveal failed")
	}
	m.SetLastWord(8, 51)
	if m.Snapshot(8).Revealed {
		t.Fatal("mode2 answer must not mark answered card revealed")
	}
	if _, err := m.Answer(8, 3, 51, true); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot(8).Revealed {
		t.Fatal("mode2 answer must not reveal the answered card")
	}
	m.Reset(7)
	if m.Snapshot(7).NotebookID != 0 || m.Snapshot(7).Revealed {
		t.Fatal("reset failed")
	}
}

func TestRecallRevealRequiresCurrentCardAndRollsBackUndo(t *testing.T) {
	m := NewManager()
	m.Start(9, 3, store.RecallScope{Kind: store.ScopeAll}, 0, 1)
	m.SetLastWord(9, 42)
	if _, err := m.Answer(9, 3, 43, true); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot(9).Revealed {
		t.Fatal("answering a different word must not reveal the current card")
	}
	m.SetLastWord(9, 44)
	if _, err := m.Answer(9, 3, 44, true); err != nil {
		t.Fatal(err)
	}
	if !m.Snapshot(9).Revealed {
		t.Fatal("answering the current card in mode 1 should reveal")
	}
	m.UndoAnswer(9, 44)
	if m.Snapshot(9).Revealed {
		t.Fatal("undoing a failed answer must restore unrevealed phase")
	}
}
