package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// recordsData feeds the single-day recall records view.
type recordsData struct {
	Base
	Groups  []DayGroup
	Date    string
	RunID   string
	BackURL string
}

// recordsDateLimit bounds a single-day deep link from a report.
const recordsDateLimit = 1000

func (s *Server) handleRecords(w http.ResponseWriter, r *http.Request) {
	userID := currentUser(r).ID

	date := r.URL.Query().Get("date")
	day, err := time.ParseInLocation("2006-01-02", date, s.loc)
	if err != nil || day.Format("2006-01-02") != date {
		http.Redirect(w, r, "/reports", http.StatusSeeOther)
		return
	}

	runID := strings.TrimSpace(r.URL.Query().Get("run"))
	if runID != "" {
		run, err := s.store.ReportRunByRunID(r.Context(), userID, runID)
		switch {
		case errors.Is(err, store.ErrNotFound):
			runID = ""
		case err != nil:
			s.fail(w, r, err)
			return
		case run.ReportDate != date:
			runID = ""
		}
	}

	from := day
	to := day.AddDate(0, 0, 1).Add(-time.Nanosecond)
	logs, _, err := s.store.QueryRecallLogs(r.Context(), userID, store.RecallLogFilter{
		From: &from, To: &to, Limit: recordsDateLimit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}

	backURL := "/reports/" + date
	if runID != "" {
		backURL += "?run=" + url.QueryEscape(runID)
	}
	data := recordsData{
		Groups:  GroupLogs(logs, s.loc),
		Date:    date,
		RunID:   runID,
		BackURL: backURL,
	}

	base, ok := s.pageData(w, r, "回忆记录", "reports")
	if !ok {
		return
	}
	data.Base = base

	if err := s.renderer.page(w, http.StatusOK, "records", data); err != nil {
		s.fail(w, r, err)
	}
}
