package web

import (
	"net/http"
	"strconv"
	"time"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// recordsData feeds the history page and its append fragment.
type recordsData struct {
	Base
	Groups     []DayGroup
	Filter     string
	Date       string
	HasMore    bool
	NextBefore int64
}

const recordsPageSize = 200

// recordsDateLimit bounds a single-day deep link from a report.
const recordsDateLimit = 1000

func (s *Server) handleRecords(w http.ResponseWriter, r *http.Request) {
	userID := currentUser(r).ID

	filter := ""
	var notebookID *int64
	if raw := r.URL.Query().Get("notebook"); raw != "" {
		if id, ok := parseID(raw); ok {
			if nb, err := s.store.NotebookByID(r.Context(), userID, id); err == nil {
				notebookID = &nb.ID
				filter = strconv.FormatInt(nb.ID, 10)
			}
		}
	}

	var logs []store.RecallLog
	dateFilter := ""
	if raw := r.URL.Query().Get("date"); raw != "" {
		if day, err := time.ParseInLocation("2006-01-02", raw, s.loc); err == nil &&
			day.Format("2006-01-02") == raw {
			from := day
			to := day.AddDate(0, 0, 1).Add(-time.Nanosecond)
			logs, _, err = s.store.QueryRecallLogs(r.Context(), userID, store.RecallLogFilter{
				From: &from, To: &to, NotebookID: notebookID, Limit: recordsDateLimit,
			})
			if err != nil {
				s.fail(w, r, err)
				return
			}
			dateFilter = raw
		}
	}

	data := recordsData{Filter: filter, Date: dateFilter}
	if dateFilter == "" {
		var before int64
		if raw := r.URL.Query().Get("before"); raw != "" {
			if id, ok := parseID(raw); ok {
				before = id
			}
		}
		var err error
		logs, err = s.store.ListRecallLogs(r.Context(), userID, notebookID, before, recordsPageSize)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data.HasMore = len(logs) == recordsPageSize
		if len(logs) > 0 {
			data.NextBefore = logs[len(logs)-1].ID
		}
	}
	data.Groups = GroupLogs(logs, s.loc)

	base, ok := s.pageData(w, r, "回忆记录", "records")
	if !ok {
		return
	}
	data.Base = base

	if isHtmx(r) {
		_ = s.renderer.fragment(w, http.StatusOK, "records_fragment", data)
		return
	}
	if err := s.renderer.page(w, http.StatusOK, "records", data); err != nil {
		s.fail(w, r, err)
	}
}
