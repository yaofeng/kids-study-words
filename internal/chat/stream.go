package chat

import "sync"

const hubSubscriberBuffer = 256

// Hub keeps the live event buffers of chat runs and fans them out to SSE
// subscribers. Events already carry their assigned Seq; the hub never
// renumbers them.
type Hub struct {
	mu   sync.Mutex
	runs map[string]*hubRun
}

type hubRun struct {
	events []Event
	subs   []*hubSubscriber
	closed bool
}

type hubSubscriber struct {
	ch   chan Event
	done bool
}

// NewHub creates an empty hub.
func NewHub() *Hub {
	return &Hub{runs: make(map[string]*hubRun)}
}

// Create initializes the buffer for a run; creating an existing run is a no-op.
func (h *Hub) Create(runID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.runs[runID]; !ok {
		h.runs[runID] = &hubRun{}
	}
}

// Publish retains ev and broadcasts it to live subscribers. A slow subscriber
// whose buffer is full is disconnected.
func (h *Hub) Publish(runID string, ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok {
		st = &hubRun{}
		h.runs[runID] = st
	}
	st.events = append(st.events, ev)
	if st.closed {
		return
	}
	kept := st.subs[:0]
	for _, sub := range st.subs {
		if sub.done {
			continue
		}
		select {
		case sub.ch <- ev:
			kept = append(kept, sub)
		default:
			sub.done = true
			close(sub.ch)
		}
	}
	st.subs = kept
}

// Subscribe returns the replay of events after seq and a live channel under one
// lock. When the run is already closed the channel is nil.
func (h *Hub) Subscribe(runID string, after int64) ([]Event, <-chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok || st.closed {
		return nil, nil, func() {}
	}
	var replay []Event
	for _, ev := range st.events {
		if ev.Seq > after {
			replay = append(replay, ev)
		}
	}
	sub := &hubSubscriber{ch: make(chan Event, hubSubscriberBuffer)}
	st.subs = append(st.subs, sub)
	cancel := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if sub.done {
			return
		}
		sub.done = true
		close(sub.ch)
	}
	return replay, sub.ch, cancel
}

// Close removes the run buffer and closes every remaining subscriber channel.
func (h *Hub) Close(runID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok {
		return
	}
	st.closed = true
	for _, sub := range st.subs {
		if !sub.done {
			sub.done = true
			close(sub.ch)
		}
	}
	st.subs = nil
	delete(h.runs, runID)
}
