package report

import (
	"sync"
	"time"
)

// Hub retention and fan-out contract.
const (
	// hubMaxEventsPerRun is how many events a run retains. On overflow the
	// oldest text_delta is evicted; structural and terminal events are never
	// dropped.
	hubMaxEventsPerRun = 10000
	// hubSubscriberBuffer is the per-subscriber channel capacity. A subscriber
	// that cannot keep up is removed instead of blocking the publisher.
	hubSubscriberBuffer = 256
	// hubDeltaCompactThreshold is when dropped delta slots are reclaimed.
	hubDeltaCompactThreshold = 1024
)

// subscriber is one live event listener. done is guarded by Hub.mu and makes
// cancel idempotent and safe after the hub has already closed the channel.
// lastSeq is the highest seq this subscriber has been sent, by replay or live
// delivery; broadcastLocked skips anything at or below it so an event appended
// with Append while the subscriber was replaying is still delivered exactly
// once.
type subscriber struct {
	ch      chan Event
	done    bool
	lastSeq int64
}

// hubRun is the retained state of one report run. structural holds every
// event that must never be dropped, in seq order. deltas holds text_delta
// events in seq order, with deltas[deltaHead:] live; evicted deltas are zeroed
// and their head advances so eviction is O(1) amortized. Replay merges the two
// seq-ordered streams.
type hubRun struct {
	seq        int64
	structural []Event
	deltas     []Event
	deltaHead  int
	retained   int
	subs       []*subscriber
	closed     bool
}

// Hub keeps the in-memory event stream of every active report run and fans it
// out to SSE subscribers. All state is guarded by one mutex and nothing under
// the lock performs I/O; publishes use non-blocking sends, so a slow browser
// can never stall the Coordinator.
type Hub struct {
	mu   sync.Mutex
	runs map[string]*hubRun
}

// NewHub builds an empty hub.
func NewHub() *Hub {
	return &Hub{runs: make(map[string]*hubRun)}
}

// runLocked returns the state for runID, creating it when absent. The caller
// must hold h.mu.
func (h *Hub) runLocked(runID string) *hubRun {
	if h.runs == nil {
		h.runs = make(map[string]*hubRun)
	}
	st, ok := h.runs[runID]
	if !ok {
		st = &hubRun{}
		h.runs[runID] = st
	}
	return st
}

// Create initializes the event buffer for runID. It is idempotent: creating an
// existing run keeps its buffer and subscribers.
func (h *Hub) Create(runID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.runLocked(runID)
}

// Publish assigns the next per-run seq and an RFC3339 UTC timestamp, appends
// the event to the run buffer and broadcasts it to live subscribers. The
// returned event carries the final seq/time.
//
// Publish never blocks: a subscriber whose 256-event buffer is full is
// removed and its channel closed, and it can reconnect with its last seq.
// Publishing after Close still assigns seq/time and retains the event for
// replay but reaches no subscriber, so a trace captured from the retained
// events stays complete (R5). Publishing an unknown run creates its state.
func (h *Hub) Publish(runID string, ev Event) Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.runLocked(runID)
	ev = st.assignAndAppendLocked(ev)
	if !st.closed {
		st.broadcastLocked(ev)
	}
	return ev
}

// Append assigns the next per-run seq and an RFC3339 UTC timestamp and retains
// the event in the run buffer, but does not broadcast it. The Coordinator uses
// it to prepare the terminal event: the trace it marshals (and writes before
// broadcasting) already includes the terminal event, so the browser's reload
// after done/error sees the complete process. Publish the prepared event later
// with Broadcast.
//
// Appending to an unknown run creates its state, like Publish.
func (h *Hub) Append(runID string, ev Event) Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.runLocked(runID).assignAndAppendLocked(ev)
}

// Broadcast delivers an already-prepared event to the run's live subscribers
// without assigning a new seq and without retaining it again. A subscriber
// whose replay snapshot already covered ev.Seq is skipped, so the event reaches
// each subscriber exactly once. Broadcasting an unknown run is a no-op, and
// after Close no subscribers remain (R5).
func (h *Hub) Broadcast(runID string, ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok {
		return
	}
	st.broadcastLocked(ev)
}

// assignAndAppendLocked assigns ev the next seq and timestamp and retains it.
// The caller must hold h.mu.
func (st *hubRun) assignAndAppendLocked(ev Event) Event {
	st.seq++
	ev.Seq = st.seq
	ev.Time = time.Now().UTC().Format(time.RFC3339)
	st.appendLocked(ev)
	return ev
}

// appendLocked retains ev and evicts oldest text_delta events while the run is
// over capacity. The caller must hold h.mu.
func (st *hubRun) appendLocked(ev Event) {
	if ev.Type == EventTextDelta {
		st.deltas = append(st.deltas, ev)
	} else {
		st.structural = append(st.structural, ev)
	}
	st.retained++
	for st.retained > hubMaxEventsPerRun {
		if st.deltaHead == len(st.deltas) {
			// Only structural events remain. They are never evicted, so the
			// run may exceed the nominal capacity rather than lose a tool
			// call or a terminal event.
			return
		}
		st.deltas[st.deltaHead] = Event{}
		st.deltaHead++
		st.retained--
		if st.deltaHead >= hubDeltaCompactThreshold && st.deltaHead*2 >= len(st.deltas) {
			st.compactDeltasLocked()
		}
	}
}

// compactDeltasLocked reclaims the evicted prefix of the delta buffer. The
// caller must hold h.mu.
func (st *hubRun) compactDeltasLocked() {
	if st.deltaHead == 0 {
		return
	}
	if st.deltaHead == len(st.deltas) {
		st.deltas = nil
		st.deltaHead = 0
		return
	}
	n := copy(st.deltas, st.deltas[st.deltaHead:])
	for i := n; i < len(st.deltas); i++ {
		st.deltas[i] = Event{}
	}
	st.deltas = st.deltas[:n]
	st.deltaHead = 0
}

// broadcastLocked delivers ev to every subscriber without blocking. A
// subscriber that already received ev's seq in its replay snapshot is skipped,
// so an event appended with Append and later broadcast is delivered exactly
// once. Slow subscribers are dropped and their channels closed. The caller must
// hold h.mu.
func (st *hubRun) broadcastLocked(ev Event) {
	kept := st.subs[:0]
	for _, sub := range st.subs {
		if ev.Seq <= sub.lastSeq {
			kept = append(kept, sub)
			continue
		}
		select {
		case sub.ch <- ev:
			sub.lastSeq = ev.Seq
			kept = append(kept, sub)
		default:
			sub.done = true
			close(sub.ch)
		}
	}
	for i := len(kept); i < len(st.subs); i++ {
		st.subs[i] = nil
	}
	st.subs = kept
}

// replayAfterLocked merges the retained structural and delta streams and
// returns the events with seq > after, in seq order. The caller must hold
// h.mu.
func (st *hubRun) replayAfterLocked(after int64) []Event {
	out := make([]Event, 0, len(st.structural)+len(st.deltas)-st.deltaHead)
	i, j := 0, st.deltaHead
	for i < len(st.structural) || j < len(st.deltas) {
		takeStructural := j >= len(st.deltas) ||
			(i < len(st.structural) && st.structural[i].Seq < st.deltas[j].Seq)
		var ev Event
		if takeStructural {
			ev = st.structural[i]
			i++
		} else {
			ev = st.deltas[j]
			j++
		}
		if ev.Seq > after {
			out = append(out, ev)
		}
	}
	return out
}

// Subscribe returns the retained events with seq > after followed by a live
// channel of later events. The replay snapshot and the live registration
// happen under one lock, so an event published concurrently is delivered
// exactly once: in replay or on the channel, never both and never neither.
// ok is false for an unknown run.
//
// The channel is buffered with 256 events and receives non-blocking sends; a
// subscriber that stops reading is removed and its channel closed, and it can
// reconnect with the last seq it processed. For a closed run the replay is
// returned and the channel is already closed. cancel unsubscribes and closes
// the channel exactly once; it is idempotent and safe after Close/Remove.
func (h *Hub) Subscribe(runID string, after int64) ([]Event, <-chan Event, func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok {
		return nil, nil, nil, false
	}
	replay := st.replayAfterLocked(after)
	sub := &subscriber{ch: make(chan Event, hubSubscriberBuffer), lastSeq: after}
	if n := len(replay); n > 0 {
		sub.lastSeq = replay[n-1].Seq
	}
	if st.closed {
		sub.done = true
		close(sub.ch)
	} else {
		st.subs = append(st.subs, sub)
	}
	cancel := func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if sub.done {
			return
		}
		sub.done = true
		if cur, ok := h.runs[runID]; ok {
			for i, s := range cur.subs {
				if s == sub {
					before := cur.subs
					cur.subs = append(cur.subs[:i], cur.subs[i+1:]...)
					// Zero the slots beyond the new length so the backing
					// array does not keep removed subscribers alive.
					for k := len(cur.subs); k < len(before); k++ {
						before[k] = nil
					}
					break
				}
			}
		}
		close(sub.ch)
	}
	return replay, sub.ch, cancel, true
}

// Close marks the run finished, closes every live subscriber channel and
// keeps the retained events replayable. It is idempotent. Publishing after
// Close still retains events (R5), but broadcasts to no one.
func (h *Hub) Close(runID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok || st.closed {
		return
	}
	st.closed = true
	closeSubscribersLocked(st.subs)
	st.subs = nil
}

// Remove drops the run and its retained buffer, closing any remaining
// subscribers. Later Subscribe calls report the run as unknown; the
// Coordinator falls back to the encoded trace instead.
func (h *Hub) Remove(runID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok {
		return
	}
	closeSubscribersLocked(st.subs)
	delete(h.runs, runID)
}

// Len returns the number of events retained for runID, or 0 for an unknown
// run.
func (h *Hub) Len(runID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	st, ok := h.runs[runID]
	if !ok {
		return 0
	}
	return st.retained
}

// closeSubscribersLocked closes every subscriber channel exactly once. The
// caller must hold h.mu.
func closeSubscribersLocked(subs []*subscriber) {
	for _, sub := range subs {
		if sub.done {
			continue
		}
		sub.done = true
		close(sub.ch)
	}
}
