package report

import (
	"testing"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

func TestBuildPayloadLowProficiencyImproved(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	cutoff := time.Date(2026, 12, 11, 23, 0, 0, 0, loc)
	data := store.ReportData{
		Date:   "2026-12-11",
		Cutoff: cutoff,
		Stats:  store.ReportDailyStats{AnswerCount: 2, KnownCount: 1, UnknownCount: 1, DistinctWordCount: 2},
		DailyLogs: []store.ReportAnswer{
			{WordID: int64Ptr(1), NotebookID: int64Ptr(7), NotebookName: "Unit 3", Word: "apple",
				Known: true, ProficiencyAtDayStart: 5, ProficiencyAfter: 6},
			{WordID: int64Ptr(2), NotebookID: int64Ptr(7), NotebookName: "Unit 3", Word: "pear",
				Known: false, ProficiencyAtDayStart: 6, ProficiencyAfter: 5},
		},
		Candidates: []store.ReportCandidate{
			{WordID: 3, NotebookID: 7, Word: "cat", Proficiency: 5, ProficiencyAtDayStart: 5},
		},
		Trend: []store.ReportDayTrend{{Date: "2026-12-10", AnswerCount: 1}},
	}
	p := BuildPayload(data)
	if p.LowProficiencyImproved != 1 {
		t.Fatalf("improved=%d", p.LowProficiencyImproved)
	}
	if len(p.Notebooks) != 1 || p.Notebooks[0].Name != "Unit 3" ||
		p.Notebooks[0].AnswerCount != 2 || p.Notebooks[0].DistinctWordCount != 2 {
		t.Fatalf("notebooks=%+v", p.Notebooks)
	}
	if len(p.Trend) != 1 || p.Trend[0].Date != "2026-12-10" {
		t.Fatalf("trend=%+v", p.Trend)
	}
}

func int64Ptr(v int64) *int64 { return &v }
