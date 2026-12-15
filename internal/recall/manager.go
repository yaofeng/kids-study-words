package recall

import (
	"errors"
	"sync"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// Errors reported by Manager.
var (
	ErrAlreadyAnswered = errors.New("word already answered in this round")
	ErrWrongNotebook   = errors.New("recall session belongs to another notebook")
)

// State is a snapshot of one user's current recall round.
type State struct {
	NotebookID     int64
	RoundID        string
	Scope          store.RecallScope
	Goal           int // cards to answer before the round auto-ends; 0 = unlimited
	Mode           int // 1 = answer first (current flow); 2 = reveal meaning first
	Known          int
	Unknown        int
	StartedAt      time.Time
	LastWordID     int64
	AnsweredWordID int64
	// Revealed records whether the current card's meaning is visible on screen.
	Revealed bool

	lastKnown bool
}

// Total is the number of cards answered this round.
func (s State) Total() int {
	return s.Known + s.Unknown
}

// GoalReached reports whether the round has hit its goal count (Goal 0 = unlimited).
func (s State) GoalReached() bool {
	return s.Goal > 0 && s.Total() >= s.Goal
}

// RevealMode reports whether the round is in mode 2 (meaning shown first).
func (s State) RevealMode() bool {
	return s.Mode == 2
}

// Manager keeps in-memory round state; persistence lives in recall_logs.
type Manager struct {
	mu     sync.Mutex
	states map[int64]*State
}

// NewManager creates an empty manager.
func NewManager() *Manager {
	return &Manager{states: make(map[int64]*State)}
}

func cloneState(s *State) State {
	if s == nil {
		return State{}
	}
	c := *s
	c.Scope.GroupIDs = append([]int64(nil), s.Scope.GroupIDs...)
	return c
}

// Start begins a new round for a notebook with the chosen recall scope.
// Goal is the number of cards before auto-end (0 = unlimited); Mode picks the
// answering flow (1 = answer first, 2 = reveal meaning first).
func (m *Manager) Start(userID, notebookID int64, scope store.RecallScope, goal, mode int) State {
	scope.GroupIDs = append([]int64(nil), scope.GroupIDs...)
	m.mu.Lock()
	defer m.mu.Unlock()
	s := &State{NotebookID: notebookID, RoundID: newRoundID(), Scope: scope, Goal: goal, Mode: mode, StartedAt: time.Now(), Revealed: false}
	m.states[userID] = s
	return cloneState(s)
}

// Begin starts (or keeps) a round for a notebook.
func (m *Manager) Begin(userID, notebookID int64) State {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.states[userID]
	if s == nil || s.NotebookID != notebookID {
		s = &State{
			NotebookID: notebookID,
			RoundID:    newRoundID(),
			Scope:      store.RecallScope{Kind: store.ScopeAll},
			StartedAt:  time.Now(),
		}
		m.states[userID] = s
	}
	return cloneState(s)
}

// Snapshot returns the current round without modifying it.
func (m *Manager) Snapshot(userID int64) State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneState(m.states[userID])
}

// SetLastWord records and returns a fresh card, clearing the answered guard.
func (m *Manager) SetLastWord(userID, wordID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.states[userID]
	if s == nil {
		s = &State{RoundID: newRoundID(), Scope: store.RecallScope{Kind: store.ScopeAll}, StartedAt: time.Now()}
		m.states[userID] = s
	}
	s.LastWordID = wordID
	s.AnsweredWordID = 0
	s.Revealed = false
}

// Reveal marks the active card's meaning as visible for this user. It only
// succeeds when the active round is on notebookID's wordID and the card has
// not been revealed yet.
func (m *Manager) Reveal(userID, notebookID, wordID int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.states[userID]
	if s == nil || s.NotebookID != notebookID || s.LastWordID != wordID || s.Revealed {
		return false
	}
	s.Revealed = true
	return true
}

// Answer counts an answer, rejecting a second answer for the same card.
func (m *Manager) Answer(userID, notebookID, wordID int64, known bool) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.states[userID]
	if s == nil || s.NotebookID != notebookID {
		return State{}, ErrWrongNotebook
	}
	if s.AnsweredWordID == wordID {
		return *s, ErrAlreadyAnswered
	}
	// Mode 2 advances the card right after an answer; a late second click for
	// the previous card must not count again. Only applies once a card has
	// actually been served (LastWordID 0 = nothing served yet).
	if s.RevealMode() && s.LastWordID != 0 && s.LastWordID != wordID {
		return *s, ErrAlreadyAnswered
	}
	if known {
		s.Known++
	} else {
		s.Unknown++
	}
	s.AnsweredWordID = wordID
	s.lastKnown = known
	if !s.RevealMode() && s.LastWordID == wordID {
		// Mode 1 answer page shows the meaning immediately, but only for the
		// card that is actually on screen.
		s.Revealed = true
	}
	return *s, nil
}

// UndoAnswer reverses the count for wordID, used when the answer transaction
// fails after the in-memory count was applied.
func (m *Manager) UndoAnswer(userID, wordID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.states[userID]
	if s == nil || s.AnsweredWordID != wordID {
		return
	}
	if s.lastKnown {
		if s.Known > 0 {
			s.Known--
		}
	} else if s.Unknown > 0 {
		s.Unknown--
	}
	s.AnsweredWordID = 0
	if !s.RevealMode() {
		s.Revealed = false
	}
}

// Reset drops the round state for a user.
func (m *Manager) Reset(userID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.states, userID)
}
