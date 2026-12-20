package report

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// Recall log paging contract, matching the MCP query_recall_logs tool.
const (
	defaultRecallLogLimit = 200
	maxRecallLogLimit     = 1000
)

// RecallLogQuery is the input of the agent's query_recall_logs tool. The
// From/To strings accept YYYY-MM-DD (local, To = end of day) or RFC3339,
// exactly like the MCP tool.
type RecallLogQuery struct {
	From           string `json:"from,omitempty"`
	To             string `json:"to,omitempty"`
	Word           string `json:"word,omitempty"`
	NotebookID     int64  `json:"notebook_id,omitempty"`
	GroupID        int64  `json:"group_id,omitempty"`
	Known          *bool  `json:"known,omitempty"`
	ProficiencyMin int    `json:"proficiency_min,omitempty"`
	ProficiencyMax int    `json:"proficiency_max,omitempty"`
	ReviewCountMin int    `json:"review_count_min,omitempty"`
	ReviewCountMax int    `json:"review_count_max,omitempty"`
	Order          string `json:"order,omitempty"`
	Limit          int    `json:"limit,omitempty"`
	Offset         int    `json:"offset,omitempty"`
}

// RecallLogItem is the wire form of one raw recall log record.
type RecallLogItem struct {
	ID               int64     `json:"id"`
	ReviewedAt       time.Time `json:"reviewed_at"`
	Word             string    `json:"word"`
	WordID           *int64    `json:"word_id"`
	NotebookID       *int64    `json:"notebook_id"`
	NotebookName     string    `json:"notebook_name"`
	Known            bool      `json:"known"`
	ProficiencyAfter int       `json:"proficiency_after"`
	ReviewCount      int       `json:"review_count"`
}

// RecallLogPage is one page of raw recall logs, capped at the run cutoff.
type RecallLogPage struct {
	CutoffAt   string          `json:"cutoff_at"`
	Logs       []RecallLogItem `json:"logs"`
	Total      int             `json:"total"`
	Returned   int             `json:"returned"`
	HasMore    bool            `json:"has_more"`
	NextOffset int             `json:"next_offset,omitempty"`
}

// QueryRecallLogs returns raw recall logs for the report run, never including
// a log at or after the run cutoff. When the requested To is later than the
// cutoff the bound is clamped to the last representable instant strictly
// before it; an earlier requested To keeps its inclusive MCP semantics.
func (t *Toolbox) QueryRecallLogs(ctx context.Context, q RecallLogQuery) (RecallLogPage, error) {
	// Agent-only: this also warms the shared cutoff snapshot.
	if _, err := t.reportData(ctx); err != nil {
		return RecallLogPage{}, err
	}
	cutoff := *t.scope.Cutoff
	loc := t.location()

	from, err := parseRecallTimeBound(q.From, loc, false)
	if err != nil {
		return RecallLogPage{}, err
	}
	to, err := parseRecallTimeBound(q.To, loc, true)
	if err != nil {
		return RecallLogPage{}, err
	}
	if from != nil && to != nil && from.After(*to) {
		return RecallLogPage{}, fmt.Errorf("起始时间不能晚于结束时间")
	}

	if q.NotebookID != 0 {
		if _, err := t.ownedNotebook(ctx, q.NotebookID); err != nil {
			return RecallLogPage{}, err
		}
	}
	if q.GroupID != 0 {
		if _, err := t.ownedGroup(ctx, q.GroupID); err != nil {
			return RecallLogPage{}, err
		}
	}

	// RecallLogFilter.To is inclusive; capping it one nanosecond below the
	// cutoff yields the strict [.., cutoff) window. Timestamps are stored as
	// fixed-width RFC3339Nano, so this bound is exact.
	if to == nil || !to.Before(cutoff) {
		bound := cutoff.Add(-time.Nanosecond)
		to = &bound
	}

	filter := store.RecallLogFilter{
		From:           from,
		To:             to,
		Word:           q.Word,
		NotebookID:     optionalID(q.NotebookID),
		GroupID:        optionalID(q.GroupID),
		Known:          q.Known,
		Limit:          clampRecallLimit(q.Limit),
		Offset:         clampRecallOffset(q.Offset),
		ReviewCountMin: optionalCount(q.ReviewCountMin),
		ReviewCountMax: optionalCount(q.ReviewCountMax),
	}
	if err := applyRecallBounds(&filter, q); err != nil {
		return RecallLogPage{}, err
	}

	switch order := strings.ToLower(strings.TrimSpace(q.Order)); order {
	case "", "desc":
	case "asc":
		filter.Ascending = true
	default:
		return RecallLogPage{}, fmt.Errorf("排序方式只能是 desc 或 asc")
	}

	logs, total, err := t.store.QueryRecallLogs(t.scopedCtx(ctx), t.scope.UserID, filter)
	if err != nil {
		return RecallLogPage{}, fmt.Errorf("report: query recall logs: %w", err)
	}

	out := RecallLogPage{
		CutoffAt: cutoff.In(loc).Format(time.RFC3339),
		Logs:     make([]RecallLogItem, 0, len(logs)),
		Total:    total,
		Returned: len(logs),
	}
	for _, l := range logs {
		out.Logs = append(out.Logs, RecallLogItem{
			ID:               l.ID,
			ReviewedAt:       l.ReviewedAt,
			Word:             l.Word,
			WordID:           l.WordID,
			NotebookID:       l.NotebookID,
			NotebookName:     l.NotebookName,
			Known:            l.Known,
			ProficiencyAfter: l.ProficiencyAfter,
			ReviewCount:      l.ReviewCount,
		})
	}
	out.HasMore = filter.Offset+len(logs) < total
	if out.HasMore {
		out.NextOffset = filter.Offset + len(logs)
	}
	return out, nil
}

// parseRecallTimeBound parses a query bound exactly like the MCP tool: an
// empty string yields nil, YYYY-MM-DD is interpreted in loc (endOfDay widens
// it to the end of that local day), otherwise RFC3339 is required. The result
// is always UTC.
func parseRecallTimeBound(raw string, loc *time.Location, endOfDay bool) (*time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	if loc == nil {
		loc = time.Local
	}
	if t, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
		if endOfDay {
			t = t.AddDate(0, 0, 1).Add(-time.Nanosecond)
		}
		u := t.UTC()
		return &u, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, fmt.Errorf("时间格式应为 YYYY-MM-DD 或 RFC3339：%q", raw)
	}
	u := t.UTC()
	return &u, nil
}

// optionalID converts the zero "not set" convention to a filter pointer.
func optionalID(id int64) *int64 {
	if id == 0 {
		return nil
	}
	return &id
}

// optionalCount converts the zero "not set" convention to a filter pointer.
func optionalCount(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

// clampRecallLimit applies the tool contract: default 200, maximum 1000.
func clampRecallLimit(limit int) int {
	if limit <= 0 {
		return defaultRecallLogLimit
	}
	if limit > maxRecallLogLimit {
		return maxRecallLogLimit
	}
	return limit
}

// clampRecallOffset treats a negative offset as 0.
func clampRecallOffset(offset int) int {
	if offset < 0 {
		return 0
	}
	return offset
}

// applyRecallBounds validates the proficiency and review-count ranges with the
// same error texts as the MCP tool. It copies the proficiency bounds into the
// filter; the review-count bounds are wired into the filter by the caller with
// optionalCount (zero means "not set"), exactly like MCP.
func applyRecallBounds(f *store.RecallLogFilter, in RecallLogQuery) error {
	if in.ProficiencyMin != 0 {
		if in.ProficiencyMin < 1 || in.ProficiencyMin > 10 {
			return fmt.Errorf("熟练度下限需要在 1 到 10 之间")
		}
		f.ProficiencyMin = &in.ProficiencyMin
	}
	if in.ProficiencyMax != 0 {
		if in.ProficiencyMax < 1 || in.ProficiencyMax > 10 {
			return fmt.Errorf("熟练度上限需要在 1 到 10 之间")
		}
		f.ProficiencyMax = &in.ProficiencyMax
	}
	if f.ProficiencyMin != nil && f.ProficiencyMax != nil && *f.ProficiencyMin > *f.ProficiencyMax {
		return fmt.Errorf("熟练度下限不能大于上限")
	}
	if in.ReviewCountMin < 0 || in.ReviewCountMax < 0 {
		return fmt.Errorf("复习次数不能为负数")
	}
	if in.ReviewCountMin != 0 && in.ReviewCountMax != 0 && in.ReviewCountMin > in.ReviewCountMax {
		return fmt.Errorf("复习次数下限不能大于上限")
	}
	return nil
}
