package report

import (
	"fmt"
	"testing"
	"time"
)

// hubTestRunID is the run key used by the hub tests.
const hubTestRunID = "run-hub-test"

// subscribeTest is a convenience wrapper that fails the test when the run is
// unknown.
func subscribeTest(t *testing.T, h *Hub, runID string, after int64) ([]Event, <-chan Event, func()) {
	t.Helper()
	replay, ch, cancel, ok := h.Subscribe(runID, after)
	if !ok {
		t.Fatalf("Subscribe(%q, %d) ok = false, want true", runID, after)
	}
	if ch == nil || cancel == nil {
		t.Fatalf("Subscribe(%q, %d) returned nil channel or cancel", runID, after)
	}
	return replay, ch, cancel
}

// receiveEvent waits for one event and fails the test on timeout.
func receiveEvent(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event channel closed unexpectedly")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for event")
		return Event{}
	}
}

func TestHubPublishAssignsMonotonicSeq(t *testing.T) {
	h := NewHub()
	h.Create(hubTestRunID)

	types := []string{EventRunStarted, EventTextDelta, EventDone}
	var published []Event
	for i, typ := range types {
		ev := h.Publish(hubTestRunID, Event{Type: typ, Text: "text"})
		if want := int64(i + 1); ev.Seq != want {
			t.Errorf("Publish #%d Seq = %d, want %d", i, ev.Seq, want)
		}
		if ev.Type != typ {
			t.Errorf("Publish #%d Type = %q, want %q", i, ev.Type, typ)
		}
		at, err := time.Parse(time.RFC3339, ev.Time)
		if err != nil {
			t.Fatalf("Publish #%d Time %q is not RFC3339: %v", i, ev.Time, err)
		}
		if _, offset := at.Zone(); offset != 0 {
			t.Errorf("Publish #%d Time %q is not UTC (offset %d)", i, ev.Time, offset)
		}
		published = append(published, ev)
	}

	if got := h.Len(hubTestRunID); got != 3 {
		t.Errorf("Len = %d, want 3", got)
	}

	// The events returned by Publish are the retained events, replay intact.
	replay, _, cancel := subscribeTest(t, h, hubTestRunID, 0)
	defer cancel()
	if len(replay) != len(published) {
		t.Fatalf("replay has %d events, want %d", len(replay), len(published))
	}
	for i := range published {
		if replay[i] != published[i] {
			t.Errorf("replay[%d] = %+v, want published %+v", i, replay[i], published[i])
		}
	}
}

func TestHubSubscribeReplaysAfter(t *testing.T) {
	h := NewHub()
	h.Create(hubTestRunID)
	for i := 1; i <= 5; i++ {
		h.Publish(hubTestRunID, Event{Type: EventTextDelta, Text: fmt.Sprintf("e%d", i)})
	}

	replay, ch, cancel := subscribeTest(t, h, hubTestRunID, 2)
	defer cancel()
	wantSeq := []int64{3, 4, 5}
	if len(replay) != len(wantSeq) {
		t.Fatalf("replay has %d events, want %d: %+v", len(replay), len(wantSeq), replay)
	}
	for i, want := range wantSeq {
		if replay[i].Seq != want {
			t.Errorf("replay[%d].Seq = %d, want %d", i, replay[i].Seq, want)
		}
	}

	// Events published after Subscribe arrive live; the replay prefix is not
	// repeated on the channel.
	h.Publish(hubTestRunID, Event{Type: EventTextDelta, Text: "e6"})
	if ev := receiveEvent(t, ch); ev.Seq != 6 || ev.Text != "e6" {
		t.Errorf("live event = %+v, want seq 6 text e6", ev)
	}
	select {
	case ev := <-ch:
		t.Errorf("unexpected extra event %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestHubUnsubscribeAndClose(t *testing.T) {
	h := NewHub()
	h.Create(hubTestRunID)
	h.Publish(hubTestRunID, Event{Type: EventRunStarted})
	h.Publish(hubTestRunID, Event{Type: EventTextDelta, Text: "a"})

	replay, ch, cancel := subscribeTest(t, h, hubTestRunID, 0)
	if len(replay) != 2 {
		t.Fatalf("replay has %d events, want 2", len(replay))
	}
	h.Publish(hubTestRunID, Event{Type: EventTextDelta, Text: "b"})
	if ev := receiveEvent(t, ch); ev.Seq != 3 {
		t.Errorf("live event Seq = %d, want 3", ev.Seq)
	}

	// cancel closes the channel exactly once and unsubscribes.
	cancel()
	if _, ok := <-ch; ok {
		t.Error("channel still open after cancel")
	}
	cancel() // idempotent: must not panic or close twice

	// A cancelled subscriber no longer receives.
	h.Publish(hubTestRunID, Event{Type: EventDone}) // seq 4
	select {
	case ev, ok := <-ch:
		if ok {
			t.Errorf("cancelled subscriber received %+v", ev)
		}
	default:
	}

	// Close broadcasts closure but keeps events replayable.
	_, closedCh, cancel2 := subscribeTest(t, h, hubTestRunID, 3)
	h.Close(hubTestRunID)
	if _, ok := <-closedCh; ok {
		t.Error("channel still open after Close")
	}
	cancel2() // after Close: no panic

	replay, replayCh, cancel3 := subscribeTest(t, h, hubTestRunID, 2)
	defer cancel3()
	if len(replay) != 2 || replay[0].Seq != 3 || replay[1].Seq != 4 {
		t.Fatalf("post-Close replay = %+v, want seq 3,4", replay)
	}
	if _, ok := <-replayCh; ok {
		t.Error("post-Close subscription channel is open")
	}
}

func TestHubPublishAfterCloseRetainsForReplay(t *testing.T) {
	h := NewHub()
	h.Create(hubTestRunID)
	h.Publish(hubTestRunID, Event{Type: EventRunStarted})
	_, ch, cancel := subscribeTest(t, h, hubTestRunID, 1)
	defer cancel()
	h.Close(hubTestRunID)

	// R5: publishing after Close still assigns seq/time and retains the event
	// so a trace replay stays complete, but nobody is subscribed.
	ev := h.Publish(hubTestRunID, Event{Type: EventError, Code: "late"})
	if ev.Seq != 2 {
		t.Errorf("post-Close Publish Seq = %d, want 2", ev.Seq)
	}
	if _, err := time.Parse(time.RFC3339, ev.Time); err != nil {
		t.Errorf("post-Close Publish Time %q is not RFC3339: %v", ev.Time, err)
	}
	if got := h.Len(hubTestRunID); got != 2 {
		t.Errorf("post-Close Len = %d, want 2", got)
	}
	if _, ok := <-ch; ok {
		t.Error("post-Close Publish reached a subscriber")
	}

	replay, replayCh, cancel2 := subscribeTest(t, h, hubTestRunID, 1)
	defer cancel2()
	if len(replay) != 1 || replay[0].Seq != 2 || replay[0].Code != "late" {
		t.Fatalf("post-Close replay = %+v, want the late error event", replay)
	}
	if _, ok := <-replayCh; ok {
		t.Error("post-Close subscription channel is open")
	}
}

func TestHubSlowSubscriberDoesNotBlock(t *testing.T) {
	const published = 1000
	const subscriberBuffer = 256

	h := NewHub()
	h.Create(hubTestRunID)

	// This subscriber never reads: its 256-slot buffer fills, and it must be
	// dropped rather than blocking Publish.
	_, slowCh, slowCancel, ok := h.Subscribe(hubTestRunID, 0)
	if !ok {
		t.Fatal("slow Subscribe ok = false")
	}
	defer slowCancel()

	// This subscriber drains one event per publish, so it never falls behind.
	_, fastCh, fastCancel, ok := h.Subscribe(hubTestRunID, 0)
	if !ok {
		t.Fatal("fast Subscribe ok = false")
	}
	defer fastCancel()

	var fast []Event
	start := time.Now()
	for i := 0; i < published; i++ {
		h.Publish(hubTestRunID, Event{Type: EventTextDelta, Text: fmt.Sprintf("d%d", i)})
		select {
		case ev := <-fastCh:
			fast = append(fast, ev)
		default:
			t.Fatalf("fast subscriber had no event after publish %d", i)
		}
	}
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Errorf("%d publishes with a stuck subscriber took %v, want < 1s", published, elapsed)
	}

	if len(fast) != published {
		t.Fatalf("fast subscriber got %d events, want %d", len(fast), published)
	}
	for i, ev := range fast {
		if want := int64(i + 1); ev.Seq != want {
			t.Fatalf("fast[%d].Seq = %d, want %d", i, ev.Seq, want)
		}
	}

	// The slow subscriber was closed after buffering exactly its capacity.
	drained := 0
	for range slowCh {
		drained++
	}
	if drained != subscriberBuffer {
		t.Errorf("slow subscriber drained %d buffered events, want %d", drained, subscriberBuffer)
	}
	if got := h.Len(hubTestRunID); got != published {
		t.Errorf("Len = %d, want all %d events retained", got, published)
	}
}

func TestHubBufferKeepsStructuralEvents(t *testing.T) {
	const capacity = 10000
	const firstDeltas = 6000
	const secondDeltas = 6000

	h := NewHub()
	h.Create(hubTestRunID)
	publish := func(typ string) {
		h.Publish(hubTestRunID, Event{Type: typ})
	}

	publish(EventRunStarted) // seq 1
	for i := 0; i < firstDeltas; i++ {
		publish(EventTextDelta) // seq 2..6001
	}
	publish(EventToolCall) // seq 6002
	for i := 0; i < secondDeltas; i++ {
		publish(EventTextDelta) // seq 6003..12002
	}
	publish(EventReportSaved) // seq 12003
	publish(EventDone)        // seq 12004

	// 12004 published, 4 of them structural: 2004 of the oldest deltas are
	// evicted, leaving exactly the 10000-event capacity.
	if got := h.Len(hubTestRunID); got != capacity {
		t.Fatalf("Len = %d, want %d", got, capacity)
	}
	replay, _, cancel := subscribeTest(t, h, hubTestRunID, 0)
	defer cancel()
	if len(replay) != capacity {
		t.Fatalf("replay has %d events, want %d", len(replay), capacity)
	}

	// The oldest delta is at seq 2, so the first 2004 deltas (seq 2..2005)
	// are gone and the next retained delta is seq 2006.
	if replay[0].Type != EventRunStarted || replay[0].Seq != 1 {
		t.Errorf("replay[0] = %+v, want run_started seq 1", replay[0])
	}
	if replay[1].Type != EventTextDelta || replay[1].Seq != 2+2004 {
		t.Errorf("replay[1] = %+v, want text_delta seq %d", replay[1], 2+2004)
	}

	structural := map[string]int{
		EventRunStarted:  0,
		EventToolCall:    0,
		EventReportSaved: 0,
		EventDone:        0,
	}
	deltas := 0
	for i, ev := range replay {
		if i > 0 && ev.Seq <= replay[i-1].Seq {
			t.Fatalf("replay seq is not strictly increasing at %d: %d after %d",
				i, ev.Seq, replay[i-1].Seq)
		}
		if _, ok := structural[ev.Type]; ok {
			structural[ev.Type]++
		}
		if ev.Type == EventTextDelta {
			deltas++
		}
	}
	for typ, n := range structural {
		if n != 1 {
			t.Errorf("structural event %q retained %d times, want 1", typ, n)
		}
	}
	if want := capacity - len(structural); deltas != want {
		t.Errorf("retained deltas = %d, want %d", deltas, want)
	}
	last := replay[len(replay)-1]
	if last.Type != EventDone || last.Seq != firstDeltas+secondDeltas+4 {
		t.Errorf("last replay event = %+v, want done seq %d", last, firstDeltas+secondDeltas+4)
	}
}

func TestHubNeverDropsStructuralEvents(t *testing.T) {
	const capacity = 10000

	h := NewHub()
	h.Create(hubTestRunID)
	for i := 0; i < capacity+5; i++ {
		h.Publish(hubTestRunID, Event{Type: EventToolCall, Tool: "list_words"})
	}
	// Structural events are never evictable, so the buffer exceeds the
	// capacity rather than silently losing a tool call or a terminal event.
	if got := h.Len(hubTestRunID); got != capacity+5 {
		t.Fatalf("Len = %d, want %d structural events retained", got, capacity+5)
	}
	replay, _, cancel := subscribeTest(t, h, hubTestRunID, 0)
	defer cancel()
	if len(replay) != capacity+5 {
		t.Fatalf("replay has %d events, want %d", len(replay), capacity+5)
	}
}

func TestHubSubscribeDuringPublishLosesNothing(t *testing.T) {
	// The subscriber buffer is 256, so keep each round below it: the point is
	// the replay/live handover, not slow-consumer eviction.
	const perRound = 200

	for round := 0; round < 20; round++ {
		h := NewHub()
		h.Create(hubTestRunID)
		done := make(chan struct{})
		go func() {
			for i := 0; i < perRound; i++ {
				h.Publish(hubTestRunID, Event{Type: EventTextDelta, Text: fmt.Sprintf("e%d", i+1)})
			}
			close(done)
		}()

		// Subscribe while publishes are in flight. Every event published
		// before the snapshot is in replay; every event after it is on the
		// channel, and none is in both.
		replay, ch, cancel := subscribeTest(t, h, hubTestRunID, 0)
		liveCh := make(chan []Event, 1)
		go func() {
			var got []Event
			for ev := range ch {
				got = append(got, ev)
			}
			liveCh <- got
		}()

		<-done
		h.Close(hubTestRunID)
		live := <-liveCh
		cancel()

		got := append(append([]Event(nil), replay...), live...)
		if len(got) != perRound {
			t.Fatalf("round %d: got %d events (%d replay + %d live), want %d",
				round, len(got), len(replay), len(live), perRound)
		}
		for i, ev := range got {
			if want := int64(i + 1); ev.Seq != want {
				t.Fatalf("round %d: got[%d].Seq = %d, want %d (duplicate or gap)",
					round, i, ev.Seq, want)
			}
		}
	}
}

func TestHubAppendRetainsWithoutBroadcastAndDeliversOnce(t *testing.T) {
	h := NewHub()
	h.Create(hubTestRunID)
	h.Publish(hubTestRunID, Event{Type: EventRunStarted})
	_, ch, cancel := subscribeTest(t, h, hubTestRunID, 0)
	defer cancel()

	prepared := h.Append(hubTestRunID, Event{Type: EventDone, RunID: hubTestRunID, Status: "success"})
	if prepared.Seq != 2 {
		t.Fatalf("Append Seq = %d, want 2", prepared.Seq)
	}
	if _, err := time.Parse(time.RFC3339, prepared.Time); err != nil {
		t.Fatalf("Append Time %q is not RFC3339: %v", prepared.Time, err)
	}
	if got := h.Len(hubTestRunID); got != 2 {
		t.Fatalf("Len after Append = %d, want 2", got)
	}

	// Append retains the event but must not reach a live subscriber.
	select {
	case ev := <-ch:
		t.Fatalf("Append broadcast %+v before Broadcast", ev)
	case <-time.After(50 * time.Millisecond):
	}

	// A subscriber that joins between Append and Broadcast replays the prepared
	// event, and Broadcast must not deliver it to that subscriber a second time.
	lateReplay, lateCh, lateCancel := subscribeTest(t, h, hubTestRunID, 0)
	defer lateCancel()
	if len(lateReplay) != 2 || lateReplay[1].Seq != 2 || lateReplay[1].Type != EventDone {
		t.Fatalf("late replay = %+v, want run_started and the appended done", lateReplay)
	}

	h.Broadcast(hubTestRunID, prepared)
	if ev := receiveEvent(t, ch); ev != prepared {
		t.Fatalf("live event = %+v, want the prepared event %+v", ev, prepared)
	}
	select {
	case ev := <-ch:
		t.Fatalf("subscriber received a duplicate %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
	select {
	case ev := <-lateCh:
		t.Fatalf("late subscriber received a duplicate %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}

	// Broadcast neither re-assigns a seq nor retains a second copy.
	if got := h.Len(hubTestRunID); got != 2 {
		t.Fatalf("Len after Broadcast = %d, want 2", got)
	}
	replay, _, cancel2 := subscribeTest(t, h, hubTestRunID, 0)
	defer cancel2()
	if len(replay) != 2 || replay[1] != prepared {
		t.Fatalf("replay after Broadcast = %+v, want the prepared event retained once", replay)
	}
}

func TestHubBroadcastUnknownRunAndAfterClose(t *testing.T) {
	h := NewHub()
	// Broadcasting an unknown run is a no-op: it must not create state.
	h.Broadcast("missing", Event{Type: EventDone})
	if got := h.Len("missing"); got != 0 {
		t.Fatalf("Len(unknown) after Broadcast = %d, want 0", got)
	}
	if _, _, _, ok := h.Subscribe("missing", 0); ok {
		t.Fatal("Broadcast(unknown) created the run")
	}

	h.Create(hubTestRunID)
	h.Publish(hubTestRunID, Event{Type: EventRunStarted})
	_, ch, cancel := subscribeTest(t, h, hubTestRunID, 0)
	h.Close(hubTestRunID)
	if _, ok := <-ch; ok {
		t.Error("subscriber channel still open after Close")
	}
	cancel()
	// After Close no subscriber remains, so Broadcast reaches nobody.
	h.Broadcast(hubTestRunID, Event{Seq: 2, Type: EventDone})
	replay, replayCh, cancel2 := subscribeTest(t, h, hubTestRunID, 0)
	defer cancel2()
	if len(replay) != 1 || replay[0].Type != EventRunStarted {
		t.Fatalf("post-Close replay = %+v, want only the published event", replay)
	}
	if _, ok := <-replayCh; ok {
		t.Error("post-Close subscription channel is open")
	}
}

func TestHubUnknownRunAndRemove(t *testing.T) {
	h := NewHub()

	if got := h.Len("missing"); got != 0 {
		t.Errorf("Len(unknown) = %d, want 0", got)
	}
	replay, ch, cancel, ok := h.Subscribe("missing", 0)
	if ok {
		t.Error("Subscribe(unknown) ok = true, want false")
	}
	if replay != nil || ch != nil || cancel != nil {
		t.Errorf("Subscribe(unknown) returned replay=%v ch=%v cancel-set=%v, want nils",
			replay, ch, cancel != nil)
	}
	h.Close("missing")  // no panic
	h.Remove("missing") // no panic

	h.Create(hubTestRunID)
	h.Create(hubTestRunID) // idempotent
	if ev := h.Publish(hubTestRunID, Event{Type: EventRunStarted}); ev.Seq != 1 {
		t.Errorf("duplicate Create reset seq: got %d, want 1", ev.Seq)
	}

	_, ch, cancel = subscribeTest(t, h, hubTestRunID, 0)
	h.Remove(hubTestRunID)
	if _, open := <-ch; open {
		t.Error("Remove left the subscriber channel open")
	}
	cancel() // after Remove: no panic, no double close
	if got := h.Len(hubTestRunID); got != 0 {
		t.Errorf("Len after Remove = %d, want 0", got)
	}
	if _, _, _, ok := h.Subscribe(hubTestRunID, 0); ok {
		t.Error("Subscribe after Remove ok = true, want false")
	}
	h.Close(hubTestRunID) // closed run already removed: no panic

	// Re-creating the same run ID starts from seq 1 with an empty buffer.
	h.Create(hubTestRunID)
	if got := h.Len(hubTestRunID); got != 0 {
		t.Errorf("re-created run Len = %d, want 0", got)
	}
	if ev := h.Publish(hubTestRunID, Event{Type: EventRunStarted}); ev.Seq != 1 {
		t.Errorf("re-created run first Seq = %d, want 1", ev.Seq)
	}
}
