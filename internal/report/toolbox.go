package report

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// Page size contract shared by the report agent and MCP read tools.
const (
	DefaultPageLimit = 200
	MaxPageLimit     = 500
)

// Short, stable errors shared by report tools and MCP clients. Their text is
// part of the tool contract and must not change.
var (
	ErrNotebookNotFound      = errors.New("生词本不存在")
	ErrGroupNotFound         = errors.New("分组不存在")
	ErrGroupNotebookMismatch = errors.New("分组不在这个生词本里")
	ErrInvalidSort           = errors.New("排序方式只能是 added、proficiency 或 reviewed")
)

// Scope is the account and, for report runs, the report window a Toolbox
// reads through. The zero-value Cutoff and Run mean a plain current-state
// read, which is what the MCP tools use.
type Scope struct {
	UserID     int64
	ChildID    int64
	ReportDate string     // 报告日 "2006-01-02"；MCP 普通调用为空
	Cutoff     *time.Time // nil = 当前状态（MCP 普通调用）
	Loc        *time.Location
	Run        *RunContext // nil = MCP 普通调用；Agent 必填
}

// Toolbox is the shared read layer over one account's notebooks, words and
// groups. Every method filters by Scope.UserID, so a foreign ID can never leak
// another account's data.
type Toolbox struct {
	store *store.Store
	scope Scope

	// Agent-only tools share one lazily loaded cutoff snapshot. sync.Once
	// caches both the data and any error for the lifetime of the Toolbox.
	reportOnce sync.Once
	snapshot   store.ReportData
	reportErr  error

	// savedMu guards the one-time OnSaved registration used by write_report.
	savedMu  sync.Mutex
	savedSet bool
	onSaved  func(WriteReportResult)
}

// NewToolbox builds a read toolbox for one scope.
func NewToolbox(st *store.Store, scope Scope) *Toolbox {
	return &Toolbox{store: st, scope: scope}
}

// errReportScopeRequired marks the agent-only tools as unavailable to plain
// MCP-style reads (no report date or cutoff).
var errReportScopeRequired = errors.New("report: 该工具仅用于日报生成，需要报告日期和截止时间")

// scopedCtx attaches the scope's child to ctx so store calls stay inside the
// child boundary even when the caller's context has none (plain MCP reads).
func (t *Toolbox) scopedCtx(ctx context.Context) context.Context {
	if t.scope.ChildID > 0 {
		return store.WithChild(ctx, t.scope.UserID, t.scope.ChildID)
	}
	return ctx
}

// location returns the scope's timezone, defaulting like the store does.
func (t *Toolbox) location() *time.Location {
	if t.scope.Loc == nil {
		return time.Local
	}
	return t.scope.Loc
}

// reportScope validates the agent-only scope and returns the parsed report
// date and effective location. It does not touch the database.
func (t *Toolbox) reportScope() (time.Time, *time.Location, error) {
	if t.scope.Cutoff == nil || strings.TrimSpace(t.scope.ReportDate) == "" {
		return time.Time{}, nil, errReportScopeRequired
	}
	loc := t.location()
	date, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(t.scope.ReportDate), loc)
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("report: invalid report date %q: %w", t.scope.ReportDate, err)
	}
	return date, loc, nil
}

// reportData lazily loads the cutoff-aware report snapshot shared by the
// agent-only tools (and by Task 7's write_report validation). The first error
// is cached, so a failed load is not retried on every tool call.
func (t *Toolbox) reportData(ctx context.Context) (store.ReportData, error) {
	t.reportOnce.Do(func() {
		date, loc, err := t.reportScope()
		if err != nil {
			t.reportErr = err
			return
		}
		data, err := t.store.LoadReportData(t.scopedCtx(ctx), t.scope.UserID, date, *t.scope.Cutoff, loc)
		if err != nil {
			t.reportErr = fmt.Errorf("report: load report data: %w", err)
			return
		}
		t.snapshot = data
	})
	return t.snapshot, t.reportErr
}
