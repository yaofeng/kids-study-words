package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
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
	Notice                 string
	ShowGenerate           bool
	GenerateLabel          string
	GoRecall               bool
	Live                   bool
	Autostart              bool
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
	rep, hasReport, ok := s.loadReport(w, r, dateStr)
	if !ok {
		return
	}
	if !hasReport && dateStr != s.now().In(s.loc).Format("2006-01-02") {
		s.renderError(w, r, http.StatusNotFound, "页面不存在，检查一下网址吧。")
		return
	}
	data, ok := s.buildReportDetail(w, r, dateStr, date, rep, hasReport)
	if !ok {
		return
	}
	data.Autostart = s.reportGen != nil && r.URL.Query().Get("generate") == "1"
	if data.Autostart {
		data.Live = true
		data.ShowGenerate = false
	}
	s.renderReportDetail(w, r, data)
}

// loadReport loads one report scoped to the current user. The bool reports
// whether a row exists; store errors other than ErrNotFound render themselves.
func (s *Server) loadReport(w http.ResponseWriter, r *http.Request, dateStr string) (store.Report, bool, bool) {
	rep, err := s.store.ReportByUserDate(r.Context(), currentUser(r).ID, dateStr)
	if errors.Is(err, store.ErrNotFound) {
		return store.Report{}, false, true
	}
	if err != nil {
		s.fail(w, r, err)
		return store.Report{}, false, false
	}
	return rep, true, true
}

// buildReportDetail assembles the report page data. It renders failures itself
// and reports false.
func (s *Server) buildReportDetail(w http.ResponseWriter, r *http.Request, dateStr string, date time.Time,
	rep store.Report, hasReport bool) (reportDetailData, bool) {
	today := s.now().In(s.loc).Format("2006-01-02")
	isToday := dateStr == today
	data := reportDetailData{
		Date:      dateStr,
		Weekday:   s.Weekday(date),
		HasReport: hasReport,
		AIEnabled: s.reportsAIEnabled(),
	}
	runningFresh := false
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
				return reportDetailData{}, false
			}
			data.RecGroups = groupReportRecommendations(recs)
			if isReportFailureStatus(rep.LastAttemptStatus) && rep.LastAttemptAt != nil &&
				rep.GeneratedAt != nil && rep.LastAttemptAt.After(*rep.GeneratedAt) {
				data.UpdateFailed = true
			}
		case store.ReportStatusSkipped:
			data.StatusMessage = "当天练习不足 10 个不同单词，未生成报告。"
		case store.ReportStatusRunning:
			if rep.ClaimedAt != nil && s.now().Sub(*rep.ClaimedAt) < report.ClaimLease {
				runningFresh = true
				data.StatusMessage = "正在生成…"
			} else {
				data.StatusMessage = "上次生成已中断，可重新生成。"
			}
		default:
			data.StatusMessage = reportFailureReason(rep)
		}
	}
	failure := hasReport && isReportFailureStatus(rep.Status)
	staleRunning := hasReport && rep.Status == store.ReportStatusRunning && !runningFresh
	needsReport := !hasReport || rep.Status != store.ReportStatusSuccess
	canGenerate := data.AIEnabled && !runningFresh && (failure || staleRunning || (isToday && needsReport))
	data.ShowGenerate = canGenerate
	if canGenerate {
		if failure || staleRunning {
			data.GenerateLabel = "重新生成报告"
		} else {
			data.GenerateLabel = "生成今天的报告"
		}
	}
	data.Live = canGenerate
	return data, true
}

func (s *Server) renderReportDetail(w http.ResponseWriter, r *http.Request, data reportDetailData) {
	base, ok := s.pageData(w, r, "学习报告", "reports")
	if !ok {
		return
	}
	data.Base = base
	if err := s.renderer.page(w, http.StatusOK, "report", data); err != nil {
		s.fail(w, r, err)
	}
}

// handleReportGenerate triggers the report for {date}. fetch clients asking for
// NDJSON get a stream of parsed field events; plain forms get a redirect or the
// rendered report page.
func (s *Server) handleReportGenerate(w http.ResponseWriter, r *http.Request) {
	dateStr, date, ok := s.reportDateParam(w, r)
	if !ok {
		return
	}
	rep, hasReport, ok := s.loadReport(w, r, dateStr)
	if !ok {
		return
	}
	if s.reportGen == nil {
		data, built := s.buildReportDetail(w, r, dateStr, date, rep, hasReport)
		if !built {
			return
		}
		s.renderReportDetail(w, r, data)
		return
	}
	_ = r.ParseForm()
	force := r.URL.Query().Get("force") == "1" || r.Form.Get("force") == "1"
	now := s.now()

	if strings.Contains(r.Header.Get("Accept"), "application/x-ndjson") {
		s.streamReport(w, r, dateStr, date, now, force)
		return
	}

	started := time.Now()
	out, err := s.reportGen.GenerateUserDate(r.Context(), currentUser(r).ID, date, report.Options{
		Trigger: report.TriggerManual,
		Cutoff:  now,
		Force:   force,
	})
	if err == nil && out.Status == store.ReportStatusSuccess {
		http.Redirect(w, r, "/reports/"+dateStr, http.StatusSeeOther)
		return
	}

	rep, hasReport, ok = s.loadReport(w, r, dateStr)
	if !ok {
		return
	}
	data, built := s.buildReportDetail(w, r, dateStr, date, rep, hasReport)
	if !built {
		return
	}
	if err == nil && out.Status == "insufficient" {
		need := out.RequiredWords - out.DistinctWords
		if need < 0 {
			need = 0
		}
		data.Notice = fmt.Sprintf("今天练了 %d 个词，再练 %d 个就能生成报告。", out.DistinctWords, need)
		// Regenerating now would hit the same gate, so offer practice instead.
		data.GoRecall = true
		data.ShowGenerate = false
		data.Live = false
	} else if err == nil && out.Status == store.ReportStatusTimeout {
		data.Notice = fmt.Sprintf(
			"分析超时了，已等待 %d 秒。可以把 AI_REQUEST_TIMEOUT 调大后重试。",
			int(time.Since(started).Seconds()))
	} else if msg := aiStatusMessage(out.AIStatusCode); msg != "" {
		data.Notice = msg
	} else {
		data.Notice = "分析失败了，请再试一次。"
	}
	s.renderReportDetail(w, r, data)
}

// aiStatusMessage turns an upstream AI status into actionable text for the
// page. Raw status codes stay in server logs; no response body or key is
// rendered.
func aiStatusMessage(code int) string {
	switch code {
	case http.StatusNotFound:
		return "AI 接口地址可能缺少 /v1，请检查 AI_BASE_URL。"
	case http.StatusUnauthorized, http.StatusForbidden:
		return "AI key 无效或无权限，请检查 AI_API_KEY。"
	case http.StatusTooManyRequests:
		return "AI 服务限流，稍后重试。"
	}
	return ""
}

// reportFailureMessage is the browser-visible text for a handled failure.
func reportFailureMessage(out report.Outcome) string {
	if msg := aiStatusMessage(out.AIStatusCode); msg != "" {
		return msg
	}
	return "分析失败了，请再试一次。"
}

// aiStatusFromText extracts a known upstream status from a stored failure
// text (for example "ai: service returned status 404"). Unknown text yields 0.
func aiStatusFromText(text string) int {
	for _, code := range []int{
		http.StatusNotFound, http.StatusUnauthorized,
		http.StatusForbidden, http.StatusTooManyRequests,
	} {
		if strings.Contains(text, "status "+strconv.Itoa(code)) {
			return code
		}
	}
	return 0
}

// reportFailureReason is the readable reason shown on a failed report page.
// Only known upstream statuses are mapped; the stored error text is never
// rendered verbatim.
func reportFailureReason(rep store.Report) string {
	if code := aiStatusFromText(rep.LastError); code != 0 {
		return aiStatusMessage(code)
	}
	if rep.Status == store.ReportStatusTimeout || rep.LastAttemptStatus == store.ReportStatusTimeout {
		return "分析超时了，请稍后重新生成报告。"
	}
	return "分析失败了，请重新生成报告。"
}

// streamReport writes NDJSON events as the report is generated. Model output is
// parsed incrementally server-side; raw JSON never reaches the browser.
func (s *Server) streamReport(w http.ResponseWriter, r *http.Request, dateStr string, date time.Time, now time.Time, force bool) {
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, _ := w.(http.Flusher)
	enc := json.NewEncoder(w)
	var writeMu sync.Mutex
	write := func(ev report.StreamEvent) {
		writeMu.Lock()
		defer writeMu.Unlock()
		if r.Context().Err() != nil {
			return
		}
		if err := encodeReportEvent(enc, ev); err == nil && flusher != nil {
			flusher.Flush()
		}
	}

	started := time.Now()
	// A silent stream is killed by proxies with a short read timeout. Send a
	// heartbeat while the model is thinking so the connection keeps flowing.
	interval := s.heartbeatInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	stopHeartbeat := make(chan struct{})
	var heartbeatWG sync.WaitGroup
	heartbeatWG.Add(1)
	go func() {
		defer heartbeatWG.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				write(report.StreamEvent{
					Type:     "ping",
					ElapsedS: int(time.Since(started).Seconds()),
				})
			case <-stopHeartbeat:
				return
			case <-r.Context().Done():
				return
			}
		}
	}()

	out, err := s.reportGen.GenerateUserDate(r.Context(), currentUser(r).ID, date, report.Options{
		Trigger: report.TriggerManual,
		Cutoff:  now,
		Force:   force,
		OnEvent: write,
	})
	close(stopHeartbeat)
	heartbeatWG.Wait()
	if r.Context().Err() != nil {
		return
	}
	elapsedSeconds := int(time.Since(started).Seconds())
	switch {
	case err != nil:
		write(report.StreamEvent{Type: "error", Message: reportFailureMessage(out)})
	case out.Status == store.ReportStatusSuccess:
		// The transaction is committed by now, so the client may navigate.
		write(report.StreamEvent{Type: "done", Redirect: "/reports/" + dateStr})
	case out.Status == "insufficient":
		write(report.StreamEvent{Type: "insufficient", DistinctWords: out.DistinctWords, RequiredWords: out.RequiredWords})
	case out.Status == store.ReportStatusTimeout:
		write(report.StreamEvent{Type: "error", Message: fmt.Sprintf(
			"分析超时了，已等待 %d 秒。可以把 AI_STREAM_IDLE_TIMEOUT 或 AI_STREAM_TOTAL_TIMEOUT 调大后重试。", elapsedSeconds)})
	default:
		write(report.StreamEvent{Type: "error", Message: reportFailureMessage(out)})
	}
}

// encodeReportEvent writes one NDJSON event. score and newly_learned_count
// always carry their value, because omitempty would drop a legitimate zero and
// the browser would render it as "undefined".
func encodeReportEvent(enc *json.Encoder, ev report.StreamEvent) error {
	switch ev.Type {
	case "score", "newly_learned_count":
		return enc.Encode(struct {
			Type  string `json:"type"`
			Value int    `json:"value"`
		}{Type: ev.Type, Value: ev.Value})
	default:
		return enc.Encode(ev)
	}
}
func isReportFailureStatus(status string) bool {
	switch status {
	case store.ReportStatusCanceled, store.ReportStatusParseError, store.ReportStatusTimeout,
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
