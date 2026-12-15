package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

type proposalDecision string

const (
	proposalConfirmed proposalDecision = "confirmed"
	proposalCanceled  proposalDecision = "canceled"
)

// activeRun is the in-memory state of one running chat execution.
type activeRun struct {
	userID          int64
	sessionID       string
	runID           string
	sessionTitle    string
	authSessionHash string
	userMessageID   int64

	store *store.Store
	hub   *Hub

	cancel context.CancelFunc
	done   chan struct{}

	mu              sync.Mutex
	seq             int64
	emitErr         error
	canceled        bool
	blocks          []Block
	failCode        string
	failMessage     string
	failRetryable   bool
	proposalWaiters map[string]chan proposalDecision
}

func newActiveRun(userID int64, sessionID, runID, title, authHash string, userMessageID int64, st *store.Store, hub *Hub) *activeRun {
	return &activeRun{
		userID:          userID,
		sessionID:       sessionID,
		runID:           runID,
		sessionTitle:    title,
		authSessionHash: authHash,
		userMessageID:   userMessageID,
		store:           st,
		hub:             hub,
		done:            make(chan struct{}),
		proposalWaiters: make(map[string]chan proposalDecision),
	}
}

// emit assigns the next seq and UTC timestamp, persists the event and
// broadcasts it to live subscribers. A persistence failure records emitErr
// and cancels the run.
func (r *activeRun) emit(ctx context.Context, ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seq++
	ev.Seq = r.seq
	ev.Time = time.Now().UTC().Format(time.RFC3339)
	payload, err := json.Marshal(ev)
	if err != nil {
		if r.emitErr == nil {
			r.emitErr = err
		}
		if r.cancel != nil {
			r.cancel()
		}
		return
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	err = r.store.AppendChatRunEvent(dbCtx, r.userID, r.runID, ev.Seq, payload, time.Now())
	cancel()
	if err != nil {
		if r.emitErr == nil {
			r.emitErr = err
		}
		if r.cancel != nil {
			r.cancel()
		}
		return
	}
	r.hub.Publish(r.runID, ev)
}

func (r *activeRun) appendText(text string) {
	if text == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.blocks); n > 0 && r.blocks[n-1].Type == "text" {
		r.blocks[n-1].Text += text
		return
	}
	r.blocks = append(r.blocks, Block{Type: "text", Text: text})
}

func (r *activeRun) addToolBlock(tool, label string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	okCopy := ok
	r.blocks = append(r.blocks, Block{Type: "tool", Tool: tool, Label: label, OK: &okCopy})
}

func (r *activeRun) addBlock(block Block) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blocks = append(r.blocks, block)
}

func (r *activeRun) blocksJSON() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.blocks) == 0 {
		return []byte("[]")
	}
	raw, err := json.Marshal(r.blocks)
	if err != nil {
		return []byte("[]")
	}
	return raw
}

func (r *activeRun) markCanceled() {
	r.mu.Lock()
	r.canceled = true
	r.mu.Unlock()
}

func (r *activeRun) wasCanceled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.canceled
}

func (r *activeRun) setFailure(code, message string, retryable bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failCode == "" {
		r.failCode = code
		r.failMessage = message
		r.failRetryable = retryable
	}
}

func (r *activeRun) failure() (code, message string, retryable bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failCode, r.failMessage, r.failRetryable
}

func (r *activeRun) emittedError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.emitErr
}

func (r *activeRun) waiter(proposalID string) chan proposalDecision {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.proposalWaiters[proposalID]
}

func (r *activeRun) registerWaiter(proposalID string) chan proposalDecision {
	ch := make(chan proposalDecision, 1)
	r.mu.Lock()
	r.proposalWaiters[proposalID] = ch
	r.mu.Unlock()
	return ch
}

func boolPtr(v bool) *bool { return &v }

var _ = fmt.Sprintf
