package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/config"
	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/web"
)

type noopReportGen struct{}

func (noopReportGen) GenerateUserDate(context.Context, int64, time.Time, report.Options) (report.Outcome, error) {
	return report.Outcome{}, nil
}

// noopReportAgent proves the runner reaches web.Options.
type noopReportAgent struct{}

func (noopReportAgent) Start(context.Context, report.StartParams) (report.StartResult, error) {
	return report.StartResult{}, nil
}

func (noopReportAgent) Subscribe(context.Context, int64, string, int64) ([]report.Event, <-chan report.Event, func(), error) {
	return nil, nil, nil, nil
}

func (noopReportAgent) Cancel(context.Context, int64, string) error { return nil }

func (noopReportAgent) RunStaleAfter() time.Duration { return 15 * time.Minute }

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestNewReportGeneratorDisabledWithoutAI(t *testing.T) {
	st := testStore(t)
	cfg := config.Config{Location: time.UTC}
	if got := newReportGenerator(cfg, st, time.Now); got != nil {
		t.Fatalf("generator should be nil without AI config: %+v", got)
	}
	partial := config.Config{Location: time.UTC, AIBaseURL: "http://example.com/v1", AIAPIKey: "k"}
	if got := newReportGenerator(partial, st, time.Now); got != nil {
		t.Fatalf("generator should be nil with partial AI config: %+v", got)
	}
}

func TestNewReportGeneratorEnabledWithAI(t *testing.T) {
	st := testStore(t)
	cfg := config.Config{
		Location:  time.UTC,
		AIBaseURL: "http://example.com/v1",
		AIAPIKey:  "k",
		AIModel:   "m",
	}
	if got := newReportGenerator(cfg, st, time.Now); got == nil {
		t.Fatal("generator should be built when AI is configured")
	}
}

func TestBuildWebOptionsCarriesReportGenerator(t *testing.T) {
	gen := noopReportGen{}
	agent := noopReportAgent{}
	opts := buildWebOptions(config.Config{Location: time.UTC}, nil, nil, "test", nil, gen, agent)
	if opts.ReportGen == nil {
		t.Fatal("web.Options must receive the report generator so the manual trigger works")
	}
	if opts.ReportAgent == nil {
		t.Fatal("web.Options must receive the report agent so the run API works")
	}
	if opts.Location != time.UTC || opts.Version != "test" {
		t.Fatalf("options=%+v", opts)
	}
}

func TestNewReportAgentDisabledWithoutAI(t *testing.T) {
	st := testStore(t)
	cases := map[string]config.Config{
		"no AI config":  {Location: time.UTC},
		"missing model": {Location: time.UTC, AIBaseURL: "http://example.com/v1", AIAPIKey: "k"},
		"missing key":   {Location: time.UTC, AIBaseURL: "http://example.com/v1", AIModel: "m"},
		"missing URL":   {Location: time.UTC, AIAPIKey: "k", AIModel: "m"},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := newReportAgent(cfg, st, time.Now); err != nil || got != nil {
				t.Fatalf("agent should be nil without complete AI config: %+v err=%v", got, err)
			}
		})
	}
}

func TestNewReportAgentEnabledWithAI(t *testing.T) {
	st := testStore(t)
	cfg := config.Config{
		Location:           time.UTC,
		AIBaseURL:          "http://example.com/v1",
		AIAPIKey:           "k",
		AIModel:            "m",
		ReportAgentTimeout: 10 * time.Minute,
	}
	agent, err := newReportAgent(cfg, st, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if agent == nil {
		t.Fatal("agent should be built when AI is configured")
	}
	var _ web.ReportRunner = agent
	// max(15m, 10m+5m) = 15m.
	if got := agent.RunStaleAfter(); got != 15*time.Minute {
		t.Fatalf("RunStaleAfter=%v", got)
	}
}

func TestReportRunStaleAfterWiring(t *testing.T) {
	st := testStore(t)
	cases := []struct {
		timeout time.Duration
		want    time.Duration
	}{
		{timeout: time.Minute, want: 15 * time.Minute},
		{timeout: 20 * time.Minute, want: 25 * time.Minute},
	}
	for _, tc := range cases {
		cfg := config.Config{
			Location:           time.UTC,
			AIBaseURL:          "http://example.com/v1",
			AIAPIKey:           "k",
			AIModel:            "m",
			ReportAgentTimeout: tc.timeout,
		}
		agent, err := newReportAgent(cfg, st, time.Now)
		if err != nil {
			t.Fatalf("timeout %v: %v", tc.timeout, err)
		}
		if agent == nil {
			t.Fatalf("timeout %v: agent should be built", tc.timeout)
		}
		if got := agent.RunStaleAfter(); got != tc.want {
			t.Fatalf("timeout %v: RunStaleAfter=%v, want %v", tc.timeout, got, tc.want)
		}
	}
}
