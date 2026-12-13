package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/summary"
)

// summaryErrorText is the fixed copy shown when generation failed; a manual
// retry stays available but nothing retries on its own.
const summaryErrorText = "这次总结没生成出来，可以再试一次。"

// roundSummaryView is the stored AI summary both the page and the fragment
// render through the round_summary_ai partial.
type roundSummaryView struct {
	Comment string
	Tips    []store.RecallSummaryTip
}

// roundSummaryData feeds the round_summary_ai fragment. Base carries the CSRF
// token so the retry form works in a fragment swapped outside layout.html.
type roundSummaryData struct {
	Base
	Summary         *roundSummaryView
	SummaryError    string
	SummaryPollURL  string
	SummaryRetryURL string
}

// summaryAIURL is the fragment endpoint for one round.
func summaryAIURL(notebookID int64, roundID string) string {
	return "/recall/" + strconv.FormatInt(notebookID, 10) + "/summary/ai?round=" + url.QueryEscape(roundID)
}

// handleRecallSummaryAI renders the AI summary fragment and triggers
// generation when no cached row exists. GET reads the cache or starts a
// generation; POST is the explicit retry after a failure. Every access is
// scoped to the current user's notebook.
func (s *Server) handleRecallSummaryAI(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	roundID := strings.TrimSpace(r.URL.Query().Get("round"))
	if s.roundSummary == nil || !s.roundSummary.Enabled() || roundID == "" {
		w.WriteHeader(http.StatusOK)
		return
	}

	userID := currentUser(r).ID
	nb, err := s.store.NotebookByID(r.Context(), userID, id)
	if errors.Is(err, store.ErrNotFound) {
		// A foreign or deleted notebook gets an empty 200: never reveal that
		// the notebook or round exists for someone else.
		w.WriteHeader(http.StatusOK)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hasLogs, err := s.store.RoundHasLogs(r.Context(), userID, nb.ID, roundID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !hasLogs {
		s.renderError(w, r, http.StatusNotFound, "页面不存在，检查一下网址吧。")
		return
	}

	result, err := s.roundSummary.Generate(r.Context(), userID, nb.ID, roundID)
	data := roundSummaryData{Base: Base{CSRF: csrfFrom(r), User: currentUser(r)}}
	switch {
	case err == nil:
		data.Summary = &roundSummaryView{Comment: result.Comment, Tips: result.Tips}
	case errors.Is(err, summary.ErrBusy):
		// Another request holds a fresh lease: poll again in two seconds.
		data.SummaryPollURL = summaryAIURL(nb.ID, roundID)
	case errors.Is(err, summary.ErrDisabled), errors.Is(err, summary.ErrEmptyRound):
		// Nothing to summarize: htmx removes the block.
		w.WriteHeader(http.StatusOK)
		return
	default:
		data.SummaryError = summaryErrorText
		data.SummaryRetryURL = summaryAIURL(nb.ID, roundID)
	}
	_ = s.renderer.fragment(w, http.StatusOK, "round_summary_ai", data)
}
