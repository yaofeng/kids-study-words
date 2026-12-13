package web

import (
	"errors"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/recall"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// recallView feeds both the recall page and its htmx fragments.
type recallView struct {
	Base
	Notebook       store.Notebook
	Word           *store.Word
	State          recall.State
	Log            *store.RecallLog
	ScopeLabel     string
	ChangeScopeURL string
	// NotebookEmpty distinguishes a notebook with no words at all from a
	// non-empty notebook whose selected scope happens to be empty.
	NotebookEmpty bool
}

// summaryData feeds the end-of-round summary. The four AI fields are shared
// with the round_summary_ai partial.
type summaryData struct {
	Base
	Notebook        store.Notebook
	Known           int
	Unknown         int
	Total           int
	ScopeLabel      string
	RestartURL      string
	ChangeScopeURL  string
	Summary         *roundSummaryView
	SummaryError    string
	SummaryPollURL  string
	SummaryRetryURL string
}

func (s *Server) handleRecallSelect(w http.ResponseWriter, r *http.Request) {
	base, ok := s.pageData(w, r, "回忆单词", "recall")
	if !ok {
		return
	}
	_ = s.renderer.page(w, http.StatusOK, "recall_select", base)
}

// loadRecallNotebook validates {id} belongs to the current user.
func (s *Server) loadRecallNotebook(w http.ResponseWriter, r *http.Request) (store.Notebook, bool) {
	id, ok := s.pathID(w, r)
	if !ok {
		return store.Notebook{}, false
	}
	nb, err := s.store.NotebookByID(r.Context(), currentUser(r).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		s.renderError(w, r, http.StatusNotFound, "生词本不存在。")
		return store.Notebook{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return store.Notebook{}, false
	}
	return nb, true
}

// pickWord selects the next card, excluding the current one when possible.
func (s *Server) pickWord(words []store.Word, excludeID int64) *store.Word {
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	w, ok := recall.Pick(words, s.now().UTC(), excludeID, rng)
	if !ok {
		return nil
	}
	return &w
}

// summaryRedirectURL builds the summary redirect for a finished round, carrying
// counts, scope, goal, mode and the round id so later steps can scope the
// round summary to the answers of this round.
func summaryRedirectURL(nb store.Notebook, st recall.State) string {
	return "/recall/" + strconv.FormatInt(nb.ID, 10) + "/summary?known=" +
		strconv.Itoa(st.Known) + "&unknown=" + strconv.Itoa(st.Unknown) +
		"&goal=" + strconv.Itoa(st.Goal) + "&mode=" + strconv.Itoa(st.Mode) +
		"&round=" + st.RoundID +
		"&" + scopeQuery(st.Scope).Encode()
}

// redirectToSummary ends a round by pointing the client at the summary. An
// htmx request gets 200 + HX-Redirect; anything else gets a 303. Both must
// never be set together: an XHR follows the 303 transparently, and only the
// final response's headers are visible to JS — htmx would never see
// HX-Redirect and would swap the summary into the card slot instead of
// navigating.
func (s *Server) redirectToSummary(w http.ResponseWriter, r *http.Request, url string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", url)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// nextWord picks the next card for an active round, recording it as the last
// word. Reports false after rendering a failure response.
func (s *Server) nextWord(w http.ResponseWriter, r *http.Request, nb store.Notebook, userID int64) (*store.Word, recall.State, bool) {
	state := s.recall.Begin(userID, nb.ID)
	words, err := s.store.ListRecallWords(r.Context(), nb.ID, state.Scope)
	if err != nil {
		s.fail(w, r, err)
		return nil, recall.State{}, false
	}
	var word *store.Word
	if len(words) > 0 {
		word = s.pickWord(words, state.LastWordID)
		if word != nil {
			s.recall.SetLastWord(userID, word.ID)
			state = s.recall.Snapshot(userID)
		}
	}
	return word, state, true
}

func (s *Server) handleRecallPage(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	userID := currentUser(r).ID
	state := s.recall.Begin(userID, nb.ID)
	// A round that already hit its goal (e.g. answered the last card, then
	// navigated away) ends here instead of serving more cards.
	if state.GoalReached() {
		s.recall.Reset(userID)
		http.Redirect(w, r, summaryRedirectURL(nb, state), http.StatusSeeOther)
		return
	}
	words, err := s.store.ListRecallWords(r.Context(), nb.ID, state.Scope)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var word *store.Word
	if len(words) > 0 {
		word = s.pickWord(words, state.LastWordID)
		if word != nil {
			s.recall.SetLastWord(userID, word.ID)
			state = s.recall.Snapshot(userID)
		}
	}
	groups, err := s.store.ListWordGroups(r.Context(), nb.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	base, ok := s.pageData(w, r, nb.Name, "recall")
	if !ok {
		return
	}
	_ = s.renderer.page(w, http.StatusOK, "recall", recallView{
		Base:           base,
		Notebook:       nb,
		Word:           word,
		State:          state,
		ScopeLabel:     scopeLabel(state.Scope, groups),
		ChangeScopeURL: changeScopeURL(nb.ID, state.Scope),
		NotebookEmpty:  nb.WordCount == 0,
	})
}

func (s *Server) handleRecallAnswer(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	wordID, ok := parseID(r.PostForm.Get("word_id"))
	if !ok {
		http.Error(w, "缺少单词", http.StatusBadRequest)
		return
	}
	known := r.PostForm.Get("known") == "1" || r.PostForm.Get("known") == "true"

	userID := currentUser(r).ID
	state, err := s.recall.Answer(userID, nb.ID, wordID, known)
	if errors.Is(err, recall.ErrAlreadyAnswered) {
		http.Error(w, "这道题已经答过啦", http.StatusConflict)
		return
	}
	if errors.Is(err, recall.ErrWrongNotebook) {
		http.Error(w, "回忆会话已失效，请重新选本。", http.StatusConflict)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}

	word, log, err := s.store.AnswerWordInRound(r.Context(), nb.ID, wordID, known, state.RoundID, s.now().UTC())
	if err != nil {
		s.recall.UndoAnswer(userID, wordID)
		s.fail(w, r, err)
		return
	}
	// Mode 2 (reveal first): the answer click itself advances — straight to
	// the next card, or to the summary when this answer hit the goal.
	if state.RevealMode() {
		if state.GoalReached() {
			s.recall.Reset(userID)
			s.redirectToSummary(w, r, summaryRedirectURL(nb, state))
			return
		}
		next, st, ok := s.nextWord(w, r, nb, userID)
		if !ok {
			return
		}
		_ = s.renderer.fragment(w, http.StatusOK, "recall_card", recallView{
			Notebook:       nb,
			Word:           next,
			State:          st,
			ChangeScopeURL: changeScopeURL(nb.ID, st.Scope),
			NotebookEmpty:  nb.WordCount == 0,
		})
		return
	}
	_ = s.renderer.fragment(w, http.StatusOK, "recall_answer", recallView{
		Notebook: nb,
		Word:     &word,
		State:    state,
		Log:      &log,
	})
}

// handleRecallReveal shows the meaning for a reveal-mode card without
// counting an answer.
func (s *Server) handleRecallReveal(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	wordID, ok := parseID(r.PostForm.Get("word_id"))
	if !ok {
		http.Error(w, "缺少单词", http.StatusBadRequest)
		return
	}
	word, err := s.store.WordByID(r.Context(), nb.ID, wordID)
	if errors.Is(err, store.ErrNotFound) {
		s.renderError(w, r, http.StatusNotFound, "单词不存在。")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	state := s.recall.Snapshot(currentUser(r).ID)
	_ = s.renderer.fragment(w, http.StatusOK, "recall_reveal", recallView{
		Notebook: nb,
		Word:     &word,
		State:    state,
	})
}

func (s *Server) handleRecallNext(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	userID := currentUser(r).ID
	state := s.recall.Snapshot(userID)
	// The goal is checked on "next": the card just answered keeps its answer
	// page (mode 1 needs to show the meaning), then the round ends.
	if state.GoalReached() {
		s.recall.Reset(userID)
		s.redirectToSummary(w, r, summaryRedirectURL(nb, state))
		return
	}
	word, st, ok := s.nextWord(w, r, nb, userID)
	if !ok {
		return
	}
	_ = s.renderer.fragment(w, http.StatusOK, "recall_card", recallView{
		Notebook:       nb,
		Word:           word,
		State:          st,
		ChangeScopeURL: changeScopeURL(nb.ID, st.Scope),
		NotebookEmpty:  nb.WordCount == 0,
	})
}

func (s *Server) handleRecallEnd(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	userID := currentUser(r).ID
	state := s.recall.Snapshot(userID)
	s.recall.Reset(userID)
	http.Redirect(w, r, summaryRedirectURL(nb, state), http.StatusSeeOther)
}

func parseCount(raw string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 || n > 1000000 {
		return 0, false
	}
	return n, true
}

// parseGoal whitelists the recall count choices from the start form and URLs.
// "0" means unlimited; anything else invalid or empty falls back to 20.
func parseGoal(raw string) int {
	switch strings.TrimSpace(raw) {
	case "0":
		return 0
	case "20", "40", "60":
		n, _ := strconv.Atoi(strings.TrimSpace(raw))
		return n
	default:
		return 20
	}
}

// parseMode whitelists the recall mode; anything else falls back to mode 1.
func parseMode(raw string) int {
	if strings.TrimSpace(raw) == "2" {
		return 2
	}
	return 1
}

func (s *Server) handleRecallSummary(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	known, okKnown := parseCount(r.URL.Query().Get("known"))
	unknown, okUnknown := parseCount(r.URL.Query().Get("unknown"))
	if !okKnown || !okUnknown {
		s.renderError(w, r, http.StatusBadRequest, "统计数字不正确。")
		return
	}
	scope, err := parseRecallScope(r.URL.Query())
	if errors.Is(err, store.ErrInvalidScope) {
		s.renderError(w, r, http.StatusBadRequest, "范围参数不对。")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// scopeLabel only needs group names for a group scope.
	var groups []store.WordGroup
	if scope.Kind == store.ScopeGroups {
		groups, err = s.store.ListWordGroups(r.Context(), nb.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	base, ok := s.pageData(w, r, "本轮小结", "recall")
	if !ok {
		return
	}
	// Carry goal/mode through so「再来一轮」restarts with the same setup.
	goal := parseGoal(r.URL.Query().Get("goal"))
	mode := parseMode(r.URL.Query().Get("mode"))
	data := summaryData{
		Base:           base,
		Notebook:       nb,
		Known:          known,
		Unknown:        unknown,
		Total:          known + unknown,
		ScopeLabel:     scopeLabel(scope, groups),
		RestartURL:     "/recall/" + strconv.FormatInt(nb.ID, 10) + "/restart?" + scopeQuery(scope).Encode() + "&goal=" + strconv.Itoa(goal) + "&mode=" + strconv.Itoa(mode),
		ChangeScopeURL: changeScopeURL(nb.ID, scope),
	}

	// The AI block appears only for a round that actually stored answers and
	// only when a summary runner is configured. A success row renders inline
	// with no poll URL, so refreshing the page never calls the model again.
	userID := currentUser(r).ID
	roundID := strings.TrimSpace(r.URL.Query().Get("round"))
	if s.roundSummary != nil && s.roundSummary.Enabled() && roundID != "" {
		hasLogs, err := s.store.RoundHasLogs(r.Context(), userID, nb.ID, roundID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if hasLogs {
			aiURL := summaryAIURL(nb.ID, roundID)
			cached, err := s.store.RecallSummaryByRound(r.Context(), userID, roundID)
			switch {
			case err == nil:
				switch cached.Status {
				case store.RecallSummarySuccess:
					data.Summary = &roundSummaryView{Comment: cached.Comment, Tips: cached.Tips}
				case store.RecallSummaryRunning:
					data.SummaryPollURL = aiURL
				case store.RecallSummaryError:
					data.SummaryError = summaryErrorText
					data.SummaryRetryURL = aiURL
				default:
					data.SummaryPollURL = aiURL
				}
			case errors.Is(err, store.ErrNotFound):
				// No cached row yet: the placeholder generates it on load.
				data.SummaryPollURL = aiURL
			default:
				s.fail(w, r, err)
				return
			}
		}
	}
	_ = s.renderer.page(w, http.StatusOK, "summary", data)
}

func (s *Server) handleRecallRestart(w http.ResponseWriter, r *http.Request) {
	nb, ok := s.loadRecallNotebook(w, r)
	if !ok {
		return
	}
	userID := currentUser(r).ID
	scope, err := parseRecallScope(r.URL.Query())
	if errors.Is(err, store.ErrInvalidScope) {
		s.renderError(w, r, http.StatusBadRequest, "范围参数不对。")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	startURL := "/recall/" + strconv.FormatInt(nb.ID, 10) + "/start?" + scopeQuery(scope).Encode()
	groupsOK, err := s.scopeGroupsExist(r.Context(), nb.ID, scope)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !groupsOK {
		s.recall.Reset(userID)
		setFlash(w, "这个范围里还没有单词，先换个范围吧。")
		http.Redirect(w, r, startURL, http.StatusSeeOther)
		return
	}
	words, err := s.store.ListRecallWords(r.Context(), nb.ID, scope)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(words) == 0 {
		s.recall.Reset(userID)
		setFlash(w, "这个范围里还没有单词，先换个范围吧。")
		http.Redirect(w, r, startURL, http.StatusSeeOther)
		return
	}
	s.recall.Start(userID, nb.ID, scope, parseGoal(r.URL.Query().Get("goal")), parseMode(r.URL.Query().Get("mode")))
	http.Redirect(w, r, "/recall/"+strconv.FormatInt(nb.ID, 10), http.StatusSeeOther)
}
