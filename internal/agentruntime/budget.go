package agentruntime

import "sync"

// CallBudget bounds the number of model calls a single run may make, shared
// between topic checks and the main agent loop. A nil budget is unlimited.
type CallBudget struct {
	mu        sync.Mutex
	remaining int
	unlimited bool
}

// NewCallBudget creates a budget allowing maxCalls model calls. Values <= 0
// mean unlimited.
func NewCallBudget(maxCalls int) *CallBudget {
	if maxCalls <= 0 {
		return &CallBudget{unlimited: true}
	}
	return &CallBudget{remaining: maxCalls}
}

// Take consumes one call from the budget. It reports false when no calls
// remain.
func (b *CallBudget) Take() bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unlimited {
		return true
	}
	if b.remaining <= 0 {
		return false
	}
	b.remaining--
	return true
}

// Remaining reports how many calls are left; unlimited budgets report 0.
func (b *CallBudget) Remaining() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.unlimited {
		return 0
	}
	return b.remaining
}
