package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/config"
	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

type noopReportGen struct{}

func (noopReportGen) GenerateUserDate(context.Context, int64, time.Time, report.Options) (report.Outcome, error) {
	return report.Outcome{}, nil
}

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
	opts := buildWebOptions(config.Config{Location: time.UTC}, nil, nil, "test", nil, gen)
	if opts.ReportGen == nil {
		t.Fatal("web.Options must receive the report generator so the manual trigger works")
	}
	if opts.Location != time.UTC || opts.Version != "test" {
		t.Fatalf("options=%+v", opts)
	}
}
