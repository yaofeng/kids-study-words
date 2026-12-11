package web

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// ReportGenerator generates one user's daily report. A nil value means AI is
// not configured and report generation is disabled.
type ReportGenerator interface {
	GenerateUserDate(ctx context.Context, userID int64, date time.Time, opts report.Options) (report.Outcome, error)
}

// reportsAIEnabled reports whether report generation is available.
func (s *Server) reportsAIEnabled() bool { return s.reportGen != nil }

// reportListItem is one row of the report history.
type reportListItem struct {
	Date         string
	Weekday      string
	Status       string
	Score        int
	NewlyLearned int
	Revision     int
}

type reportsListData struct {
	Base
	Reports   []reportListItem
	HasMore   bool
	Before    string
	AIEnabled bool
}

// reportBar is one horizontal notebook bar in the report charts.
type reportBar struct {
	Label   string
	Value   int
	Percent int
}

// reportTrendBar is one day in the 7-day trend chart.
type reportTrendBar struct {
	Label             string
	AnswerCount       int
	DistinctWordCount int
	Percent           int
}

// reportRecGroup is one notebook's recommended words.
type reportRecGroup struct {
	Name  string
	Link  string
	Words []store.ReportRecommendation
}

type reportDetailData struct {
	Base
	Date                   string
	Weekday                string
	HasReport              bool
	ReportStatus           string
	StatusMessage          string
	AIEnabled              bool
	Updated                bool
	UpdateFailed           bool
	Score                  int
	NewlyLearned           int
	Comment                string
	NextStep               string
	HasPayload             bool
	Percent                int
	LowProficiencyImproved int
	NotebookBars           []reportBar
	TrendBars              []reportTrendBar
	RecGroups              []reportRecGroup
}

func (s *Server) handleReportsList(w http.ResponseWriter, r *http.Request) {
	userID := currentUser(r).ID
	before := r.URL.Query().Get("before")
	reports, err := s.store.ListReports(r.Context(), userID, before, 31)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items := make([]reportListItem, 0, len(reports))
	for _, rep := range reports {
		date, _ := time.ParseInLocation("2006-01-02", rep.ReportDate, s.loc)
		item := reportListItem{
			Date:     rep.ReportDate,
			Weekday:  s.Weekday(date),
			Status:   rep.Status,
			Revision: rep.Revision,
		}
		if rep.Score != nil {
			item.Score = *rep.Score
		}
		if rep.NewlyLearnedCount != nil {
			item.NewlyLearned = *rep.NewlyLearnedCount
		}
		items = append(items, item)
	}
	data := reportsListData{
		Reports:   items,
		HasMore:   len(reports) == 31,
		AIEnabled: s.reportsAIEnabled(),
	}
	if len(reports) > 0 {
		data.Before = reports[len(reports)-1].ReportDate
	}
	base, ok := s.pageData(w, r, "学习报告", "reports")
	if !ok {
		return
	}
	data.Base = base
	if err := s.renderer.page(w, http.StatusOK, "reports", data); err != nil {
		s.fail(w, r, err)
	}
}

// reportDateParam resolves {date}: "today" means the server-local today and
// renders in place; anything else must be a canonical 2006-01-02 date.
func (s *Server) reportDateParam(w http.ResponseWriter, r *http.Request) (string, time.Time, bool) {
	raw := r.PathValue("date")
	if raw == "today" {
		now := s.now().In(s.loc)
		t := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.loc)
		return t.Format("2006-01-02"), t, true
	}
	t, err := time.ParseInLocation("2006-01-02", raw, s.loc)
	if err != nil || t.Format("2006-01-02") != raw {
		s.renderError(w, r, http.StatusNotFound, "页面不存在，检查一下网址吧。")
		return "", time.Time{}, false
	}
	return raw, t, true
}

func (s *Server) handleReportDetail(w http.ResponseWriter, r *http.Request) {
	dateStr, date, ok := s.reportDateParam(w, r)
	if !ok {
		return
	}
	userID := currentUser(r).ID
	rep, err := s.store.ReportByUserDate(r.Context(), userID, dateStr)
	hasReport := err == nil
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	if !hasReport && dateStr != s.now().In(s.loc).Format("2006-01-02") {
		s.renderError(w, r, http.StatusNotFound, "页面不存在，检查一下网址吧。")
		return
	}

	data := reportDetailData{
		Date:      dateStr,
		Weekday:   s.Weekday(date),
		HasReport: hasReport,
		AIEnabled: s.reportsAIEnabled(),
	}
	if hasReport {
		data.ReportStatus = rep.Status
		data.Updated = rep.Revision > 1
		data.Comment = rep.Comment
		data.NextStep = rep.NextStep
		if rep.Score != nil {
			data.Score = *rep.Score
		}
		if rep.NewlyLearnedCount != nil {
			data.NewlyLearned = *rep.NewlyLearnedCount
		}
		switch rep.Status {
		case store.ReportStatusSuccess:
			var payload report.Payload
			if len(rep.Payload) > 0 && json.Unmarshal(rep.Payload, &payload) == nil {
				data.HasPayload = true
				data.Percent = int(math.Round(payload.DailyStats.Accuracy * 100))
				data.LowProficiencyImproved = payload.LowProficiencyImproved
				data.NotebookBars = notebookBars(payload.Notebooks)
				data.TrendBars = trendBars(payload.Trend)
			}
			recs, err := s.store.ReportRecommendations(r.Context(), rep.ID)
			if err != nil {
				s.fail(w, r, err)
				return
			}
			data.RecGroups = groupReportRecommendations(recs)
			if isReportFailureStatus(rep.LastAttemptStatus) && rep.LastAttemptAt != nil &&
				rep.GeneratedAt != nil && rep.LastAttemptAt.After(*rep.GeneratedAt) {
				data.UpdateFailed = true
			}
		case store.ReportStatusSkipped:
			data.StatusMessage = "当天练习不足 10 个不同单词，未生成报告。"
		case store.ReportStatusRunning:
			data.StatusMessage = "正在生成…"
		default:
			data.StatusMessage = "生成失败，系统会继续重试。"
		}
	}
	base, ok := s.pageData(w, r, "学习报告", "reports")
	if !ok {
		return
	}
	data.Base = base
	if err := s.renderer.page(w, http.StatusOK, "report", data); err != nil {
		s.fail(w, r, err)
	}
}

func isReportFailureStatus(status string) bool {
	switch status {
	case store.ReportStatusParseError, store.ReportStatusTimeout,
		store.ReportStatusModelError, store.ReportStatusInternalError:
		return true
	}
	return false
}

func notebookBars(stats []report.NotebookStat) []reportBar {
	max := 0
	for _, n := range stats {
		if n.AnswerCount > max {
			max = n.AnswerCount
		}
	}
	out := make([]reportBar, 0, len(stats))
	for _, n := range stats {
		out = append(out, reportBar{Label: n.Name, Value: n.AnswerCount, Percent: percentOf(n.AnswerCount, max)})
	}
	return out
}

func trendBars(trend []report.DayTrend) []reportTrendBar {
	max := 0
	for _, d := range trend {
		if d.AnswerCount > max {
			max = d.AnswerCount
		}
	}
	out := make([]reportTrendBar, 0, len(trend))
	for _, d := range trend {
		out = append(out, reportTrendBar{
			Label:             d.Date,
			AnswerCount:       d.AnswerCount,
			DistinctWordCount: d.DistinctWordCount,
			Percent:           percentOf(d.AnswerCount, max),
		})
	}
	return out
}

func percentOf(value, max int) int {
	if max <= 0 {
		return 0
	}
	return int(math.Round(float64(value) / float64(max) * 100))
}

// groupReportRecommendations keeps the query's notebook order and groups each
// notebook's words together.
func groupReportRecommendations(recs []store.ReportRecommendation) []reportRecGroup {
	var out []reportRecGroup
	index := make(map[string]int)
	for _, rec := range recs {
		key := "deleted"
		link := ""
		name := rec.NotebookName
		if rec.NotebookID != nil {
			key = strconv.FormatInt(*rec.NotebookID, 10)
			link = "/notebooks/" + key
		}
		i, ok := index[key]
		if !ok {
			out = append(out, reportRecGroup{Name: name, Link: link})
			i = len(out) - 1
			index[key] = i
		}
		out[i].Words = append(out[i].Words, rec)
	}
	return out
}
