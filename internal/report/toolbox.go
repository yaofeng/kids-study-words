package report

import (
	"errors"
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
}

// NewToolbox builds a read toolbox for one scope.
func NewToolbox(st *store.Store, scope Scope) *Toolbox {
	return &Toolbox{store: st, scope: scope}
}
