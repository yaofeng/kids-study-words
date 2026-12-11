package report

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
)

// fakeAI implements AI for generator tests. fn and blockUntilDone let tests
// script replies or hang until the request context ends.
type fakeAI struct {
	mu             sync.Mutex
	calls          int // non-streaming Complete calls
	streamCalls    int // CompleteStream calls
	fn             func(system, user string) (string, error)
	blockUntilDone bool
	started        chan struct{}
}

// result produces one reply without counting it; both entry points share it.
func (f *fakeAI) result(system, user string) (string, error) {
	if f.fn != nil {
		return f.fn(system, user)
	}
	return validResultFor(user)
}

func (f *fakeAI) Complete(ctx context.Context, system, user string) (string, error) {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.blockUntilDone {
		<-ctx.Done()
		return "", ctx.Err()
	}
	return f.result(system, user)
}

func (f *fakeAI) CompleteStream(ctx context.Context, system, user string, onDelta func(string) error) error {
	f.mu.Lock()
	f.streamCalls++
	f.mu.Unlock()
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.blockUntilDone {
		<-ctx.Done()
		return ctx.Err()
	}
	raw, err := f.result(system, user)
	if err != nil {
		return err
	}
	for _, r := range raw {
		if err := onDelta(string(r)); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeAI) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeAI) streamCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.streamCalls
}

// validResultFor builds a valid Result from the request's input JSON: every
// notebook recommends all its candidates (or 25 when it has more than 25).
func validResultFor(user string) (string, error) {
	var in Input
	// Repair requests append an instruction after the JSON document.
	if err := json.NewDecoder(strings.NewReader(user)).Decode(&in); err != nil {
		return "", err
	}
	newly := in.DailyStats.DistinctWordCount
	if newly > 2 {
		newly = 2
	}
	out := Result{
		SchemaVersion:     SchemaVersion,
		ReportDate:        in.ReportDate,
		Score:             86,
		NewlyLearnedCount: newly,
		Comment:           "今天你认识了几个新单词。",
		NextStep:          "明天先回忆推荐单词中的前 10 个。",
	}
	byNotebook := make(map[int64][]CandidateWord)
	var order []int64
	for _, c := range in.CandidateWords {
		if _, ok := byNotebook[c.NotebookID]; !ok {
			order = append(order, c.NotebookID)
		}
		byNotebook[c.NotebookID] = append(byNotebook[c.NotebookID], c)
	}
	for _, nbID := range order {
		list := byNotebook[nbID]
		count := len(list)
		if count > 25 {
			count = 25
		}
		for i := 0; i < count; i++ {
			out.Recommendations = append(out.Recommendations, ResultRecommendation{
				NotebookID: nbID, WordID: list[i].WordID, Reason: "再练一次会更牢。",
			})
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
