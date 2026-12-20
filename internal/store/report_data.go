package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ReportData is the cutoff-aware snapshot a daily report is generated from.
type ReportData struct {
	UserID     int64
	Date       string // local "2006-01-02"
	DayStart   time.Time
	Cutoff     time.Time
	DailyLogs  []ReportAnswer
	Stats      ReportDailyStats
	Candidates []ReportCandidate
	Notebooks  []ReportNotebookData
	Trend      []ReportDayTrend
}

// ReportDailyStats aggregates one day's recall answers.
type ReportDailyStats struct {
	AnswerCount       int
	KnownCount        int
	UnknownCount      int
	Accuracy          float64 // 4 decimal places
	DistinctWordCount int
}

// ReportAnswer is one answer snapshot from the report day.
type ReportAnswer struct {
	WordID                *int64
	NotebookID            *int64
	NotebookName          string
	Word                  string
	Known                 bool
	ProficiencyAtDayStart int
	ProficiencyAfter      int
	ReviewCount           int
	ReviewedAt            time.Time
}

// ReportCandidate is one word a report may recommend, reconstructed at cutoff.
type ReportCandidate struct {
	WordID                   int64
	NotebookID               int64
	Word                     string
	Phonetic                 string
	Translation              string
	Definition               string
	Proficiency              int // state at cutoff
	ProficiencyAtDayStart    int // equals Proficiency when not answered that day
	LastReviewedAt           *time.Time
	ReviewCount              int
	AnswerCountToday         int
	KnownCountToday          int
	UnknownCountToday        int
	RecentlyLearned          bool
	IsExistingRecommendation bool
}

// ReportNotebookData describes one notebook that had answers that day.
type ReportNotebookData struct {
	NotebookID                    int64
	Name                          string
	WordCount                     int
	Groups                        []ReportGroupData
	ExistingRecommendationWordIDs []int64
}

// ReportGroupData is one group inside a notebook at report time.
type ReportGroupData struct {
	GroupID       int64
	Name          string
	WordCount     int
	IsRecommended bool
}

// ReportDayTrend aggregates one past day for the report's trend chart.
type ReportDayTrend struct {
	Date                   string
	AnswerCount            int
	KnownCount             int
	UnknownCount           int
	Accuracy               float64
	DistinctWordCount      int
	NewLearningSignalCount int
}

// LoadReportData assembles the report-day snapshot ending at cutoff. Every
// read is strictly half-open: the answer window is [local day start, cutoff)
// and candidates are words added strictly before cutoff. Cutoff may be 23:00
// (scheduled) or the click time (manual). Proficiency, review counts and
// last-review times are reconstructed as of cutoff, so answers and words at or
// after it never leak into the report.
func (s *Store) LoadReportData(ctx context.Context, userID int64, reportDate time.Time, cutoff time.Time, loc *time.Location) (ReportData, error) {
	if loc == nil {
		loc = time.Local
	}
	y, m, d := reportDate.In(loc).Date()
	dayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	dayEnd := dayStart.AddDate(0, 0, 1)
	if cutoff.Before(dayStart) {
		cutoff = dayStart
	}
	if cutoff.After(dayEnd) {
		cutoff = dayEnd
	}
	trendStart := dayStart.AddDate(0, 0, -7)

	data := ReportData{
		UserID:   userID,
		Date:     dayStart.Format("2006-01-02"),
		DayStart: dayStart,
		Cutoff:   cutoff,
		Trend:    make([]ReportDayTrend, 0, 7),
	}

	logs, err := s.recallLogsBetween(ctx, userID, trendStart, cutoff)
	if err != nil {
		return ReportData{}, err
	}

	// Bucket the window's logs by local calendar day.
	byDate := make(map[string][]RecallLog)
	for _, l := range logs {
		key := l.ReviewedAt.In(loc).Format("2006-01-02")
		byDate[key] = append(byDate[key], l)
	}

	today := byDate[data.Date]
	data.Stats = statsFor(today)
	data.DailyLogs = buildDailyAnswers(today)

	// Fixed 7-day trend, oldest first, missing days zero-filled.
	for i := 7; i >= 1; i-- {
		date := dayStart.AddDate(0, 0, -i).Format("2006-01-02")
		data.Trend = append(data.Trend, trendFor(date, byDate[date]))
	}

	notebooks, err := s.ListNotebooks(ctx, userID)
	if err != nil {
		return ReportData{}, err
	}
	notebookNames := make(map[int64]string, len(notebooks))
	for _, nb := range notebooks {
		notebookNames[nb.ID] = nb.Name
	}

	// Candidate notebooks: had an answer that day and still exist.
	var candidateNotebooks []int64
	seenNotebook := make(map[int64]bool)
	for _, l := range today {
		if l.NotebookID == nil {
			continue
		}
		id := *l.NotebookID
		if _, ok := notebookNames[id]; !ok || seenNotebook[id] {
			continue
		}
		seenNotebook[id] = true
		candidateNotebooks = append(candidateNotebooks, id)
	}
	sort.Slice(candidateNotebooks, func(i, j int) bool { return candidateNotebooks[i] < candidateNotebooks[j] })

	if len(candidateNotebooks) == 0 {
		return data, nil
	}

	// Last log per word up to cutoff (reconstructed from the window), and the
	// first log after cutoff for words only answered later.
	preLast := make(map[int64]RecallLog)
	for _, l := range logs {
		if l.WordID != nil {
			preLast[*l.WordID] = l
		}
	}
	postLogs, err := s.recallLogsAfter(ctx, userID, cutoff)
	if err != nil {
		return ReportData{}, err
	}
	postFirst := make(map[int64]RecallLog)
	for _, l := range postLogs {
		if l.WordID != nil {
			if _, ok := postFirst[*l.WordID]; !ok {
				postFirst[*l.WordID] = l
			}
		}
	}

	recentSignal := make(map[int64]bool)
	for _, l := range logs {
		if l.WordID != nil && l.Known && l.ProficiencyAfter == 6 {
			recentSignal[*l.WordID] = true
		}
	}

	todayByWord := make(map[int64][]RecallLog)
	for _, l := range today {
		if l.WordID != nil {
			todayByWord[*l.WordID] = append(todayByWord[*l.WordID], l)
		}
	}
	dayStartByKey := dayStartProficiencies(today)

	existingIDs := make(map[int64]bool)
	for _, nbID := range candidateNotebooks {
		words, err := s.reportWords(ctx, nbID, cutoff)
		if err != nil {
			return ReportData{}, err
		}
		groups, existing, err := s.reportGroups(ctx, nbID)
		if err != nil {
			return ReportData{}, err
		}
		for _, id := range existing {
			existingIDs[id] = true
		}
		data.Notebooks = append(data.Notebooks, ReportNotebookData{
			NotebookID:                    nbID,
			Name:                          notebookNames[nbID],
			WordCount:                     len(words),
			Groups:                        groups,
			ExistingRecommendationWordIDs: existing,
		})
		for _, w := range words {
			state := cutoffState(w, preLast, postFirst)
			c := ReportCandidate{
				WordID:                   w.ID,
				NotebookID:               w.NotebookID,
				Word:                     w.Word,
				Phonetic:                 w.Phonetic,
				Translation:              w.Translation,
				Definition:               w.Definition,
				Proficiency:              state.proficiency,
				ProficiencyAtDayStart:    state.proficiency,
				LastReviewedAt:           state.lastReviewedAt,
				ReviewCount:              state.reviewCount,
				IsExistingRecommendation: existingIDs[w.ID],
			}
			if ls, ok := todayByWord[w.ID]; ok {
				c.AnswerCountToday = len(ls)
				for _, l := range ls {
					if l.Known {
						c.KnownCountToday++
					} else {
						c.UnknownCountToday++
					}
				}
				c.ProficiencyAtDayStart = dayStartByKey[reportLogKey(ls[0])]
			}
			if state.proficiency >= 6 && recentSignal[w.ID] {
				c.RecentlyLearned = true
			}
			data.Candidates = append(data.Candidates, c)
		}
	}
	return data, nil
}

// HasRecallLogsBetween reports whether the user answered inside the half-open
// window [after, until). A log exactly at after counts; a log exactly at until
// does not. It is false when the window is empty or inverted.
func (s *Store) HasRecallLogsBetween(ctx context.Context, userID int64, after, until time.Time) (bool, error) {
	if !after.Before(until) {
		return false, nil
	}
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return false, err
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM recall_logs
			WHERE user_id = ? AND child_id = ? AND reviewed_at >= ? AND reviewed_at < ?)`,
		userID, childID, formatTime(after), formatTime(until)).Scan(&exists); err != nil {
		return false, fmt.Errorf("check recall logs between: %w", err)
	}
	return exists == 1, nil
}

// recallLogsBetween returns the user's logs in the half-open window [from, to).
func (s *Store) recallLogsBetween(ctx context.Context, userID int64, from, to time.Time) ([]RecallLog, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+recallLogColumns+`
		FROM recall_logs
		WHERE user_id = ? AND child_id = ? AND reviewed_at >= ? AND reviewed_at < ?
		ORDER BY reviewed_at ASC, id ASC`,
		userID, childID, formatTime(from), formatTime(to))
	if err != nil {
		return nil, fmt.Errorf("load report logs: %w", err)
	}
	defer rows.Close()

	var out []RecallLog
	for rows.Next() {
		l, err := scanRecallLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// recallLogsAfter returns the user's logs at or after the cutoff instant. A log
// exactly at cutoff is post-cutoff: report windows are strictly half-open, so
// it is not part of the state at cutoff.
func (s *Store) recallLogsAfter(ctx context.Context, userID int64, after time.Time) ([]RecallLog, error) {
	childID, err := s.childFor(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+recallLogColumns+`
		FROM recall_logs
		WHERE user_id = ? AND child_id = ? AND reviewed_at >= ?
		ORDER BY reviewed_at ASC, id ASC`,
		userID, childID, formatTime(after))
	if err != nil {
		return nil, fmt.Errorf("load report logs after cutoff: %w", err)
	}
	defer rows.Close()

	var out []RecallLog
	for rows.Next() {
		l, err := scanRecallLog(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// reportWordRow is the current words row used to rebuild cutoff state.
type reportWordRow struct {
	ID             int64
	NotebookID     int64
	Word           string
	Phonetic       string
	Translation    string
	Definition     string
	Proficiency    int
	AddedAt        time.Time
	LastReviewedAt *time.Time
	ReviewCount    int
}

// reportWords returns the notebook's words added strictly before cutoff,
// matching ListWordsAtCutoff: report windows are strictly half-open, so a word
// added exactly at cutoff is invisible to the report and can never become a
// candidate or count toward WordCount.
func (s *Store) reportWords(ctx context.Context, notebookID int64, cutoff time.Time) ([]reportWordRow, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, notebook_id, word, phonetic, translation, definition,
		       proficiency, added_at, last_reviewed_at, review_count
		FROM words
		WHERE notebook_id = ? AND added_at < ?
		ORDER BY id`, notebookID, formatTime(cutoff))
	if err != nil {
		return nil, fmt.Errorf("load report words: %w", err)
	}
	defer rows.Close()

	var out []reportWordRow
	for rows.Next() {
		var (
			w        reportWordRow
			added    string
			reviewed sql.NullString
		)
		if err := rows.Scan(&w.ID, &w.NotebookID, &w.Word, &w.Phonetic, &w.Translation,
			&w.Definition, &w.Proficiency, &added, &reviewed, &w.ReviewCount); err != nil {
			return nil, fmt.Errorf("scan report word: %w", err)
		}
		if err := scanTime(&w.AddedAt, added); err != nil {
			return nil, err
		}
		if err := scanNullTime(&w.LastReviewedAt, reviewed); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// ListWordsAtCutoff returns the notebook's words added strictly before cutoff,
// ordered like ListWords' "added" sort (added_at DESC, id DESC). Proficiency,
// review count and last-review time are rebuilt at cutoff from each word's
// complete answer history: the last answer strictly before cutoff wins; when
// only later answers exist the earliest of them is inverted; words with no
// answers at all keep their current row (imports may carry progress).
func (s *Store) ListWordsAtCutoff(ctx context.Context, notebookID int64, cutoff time.Time) ([]Word, error) {
	if ctxChild, ok := childIDFromContext(ctx); ok {
		var nbChild int64
		err := s.db.QueryRowContext(ctx, `SELECT child_id FROM notebooks WHERE id = ?`, notebookID).Scan(&nbChild)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && nbChild != ctxChild) {
			return []Word{}, nil
		}
		if err != nil {
			return nil, fmt.Errorf("list words at cutoff: check notebook: %w", err)
		}
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+wordColumns+`
		FROM words
		WHERE notebook_id = ? AND added_at < ?
		ORDER BY added_at DESC, id DESC`, notebookID, formatTime(cutoff))
	if err != nil {
		return nil, fmt.Errorf("list words at cutoff: %w", err)
	}
	words := make([]Word, 0)
	for rows.Next() {
		w, err := scanWord(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		words = append(words, w)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	// The store uses a single connection; close the word rows before issuing
	// the log queries.
	rows.Close()
	if len(words) == 0 {
		return words, nil
	}

	preLast, err := s.lastRecallLogsBeforeCutoff(ctx, notebookID, cutoff)
	if err != nil {
		return nil, err
	}
	postFirst, err := s.firstRecallLogsFromCutoff(ctx, notebookID, cutoff)
	if err != nil {
		return nil, err
	}
	for i := range words {
		state := cutoffState(reportWordRow{
			ID:             words[i].ID,
			Proficiency:    words[i].Proficiency,
			ReviewCount:    words[i].ReviewCount,
			LastReviewedAt: words[i].LastReviewedAt,
		}, preLast, postFirst)
		words[i].Proficiency = state.proficiency
		words[i].ReviewCount = state.reviewCount
		words[i].LastReviewedAt = state.lastReviewedAt
	}
	return words, nil
}

// lastRecallLogsBeforeCutoff returns each word's last answer strictly before
// cutoff. It reads the notebook's full history, so a word answered long before
// the report window still gets its cutoff state instead of its current row.
// Logs are joined through the notebook's owner, so another user's logs can
// never contribute.
func (s *Store) lastRecallLogsBeforeCutoff(ctx context.Context, notebookID int64, cutoff time.Time) (map[int64]RecallLog, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+recallLogColumns+`
		FROM (
			SELECT l.id, l.user_id, l.child_id, l.notebook_id, l.notebook_name, l.word_id, l.word,
			       l.known, l.proficiency_after, l.review_count, l.reviewed_at, l.round_id,
			       ROW_NUMBER() OVER (
			           PARTITION BY l.word_id
			           ORDER BY l.reviewed_at DESC, l.id DESC
			       ) AS rn
			FROM recall_logs l
			JOIN words w ON w.id = l.word_id
			JOIN notebooks n ON n.id = w.notebook_id AND n.user_id = l.user_id AND n.child_id = l.child_id
			WHERE w.notebook_id = ? AND l.reviewed_at < ?
		) AS ranked
		WHERE rn = 1`, notebookID, formatTime(cutoff))
	return scanRecallLogsByWord(rows, err)
}

// firstRecallLogsFromCutoff returns each word's earliest answer at or after
// cutoff. A log exactly at cutoff is post-cutoff under the strictly half-open
// report windows and is inverted to recover the state at cutoff.
func (s *Store) firstRecallLogsFromCutoff(ctx context.Context, notebookID int64, cutoff time.Time) (map[int64]RecallLog, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+recallLogColumns+`
		FROM (
			SELECT l.id, l.user_id, l.child_id, l.notebook_id, l.notebook_name, l.word_id, l.word,
			       l.known, l.proficiency_after, l.review_count, l.reviewed_at, l.round_id,
			       ROW_NUMBER() OVER (
			           PARTITION BY l.word_id
			           ORDER BY l.reviewed_at ASC, l.id ASC
			       ) AS rn
			FROM recall_logs l
			JOIN words w ON w.id = l.word_id
			JOIN notebooks n ON n.id = w.notebook_id AND n.user_id = l.user_id AND n.child_id = l.child_id
			WHERE w.notebook_id = ? AND l.reviewed_at >= ?
		) AS ranked
		WHERE rn = 1`, notebookID, formatTime(cutoff))
	return scanRecallLogsByWord(rows, err)
}

// scanRecallLogsByWord collects one log per word, keyed by word ID.
func scanRecallLogsByWord(rows *sql.Rows, err error) (map[int64]RecallLog, error) {
	if err != nil {
		return nil, fmt.Errorf("load words at cutoff logs: %w", err)
	}
	defer rows.Close()

	out := make(map[int64]RecallLog)
	for rows.Next() {
		l, err := scanRecallLog(rows)
		if err != nil {
			return nil, err
		}
		if l.WordID != nil {
			out[*l.WordID] = l
		}
	}
	return out, rows.Err()
}

func (s *Store) reportGroups(ctx context.Context, notebookID int64) ([]ReportGroupData, []int64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT g.id, g.name, g.is_system,
		       (SELECT COUNT(*) FROM word_group_members m WHERE m.group_id = g.id)
		FROM word_groups g
		WHERE g.notebook_id = ?
		ORDER BY g.name COLLATE NOCASE, g.id`, notebookID)
	if err != nil {
		return nil, nil, fmt.Errorf("load report groups: %w", err)
	}
	var (
		groups                []ReportGroupData
		recommendationGroupID []int64
	)
	for rows.Next() {
		var (
			g        ReportGroupData
			isSystem int
		)
		if err := rows.Scan(&g.GroupID, &g.Name, &isSystem, &g.WordCount); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("scan report group: %w", err)
		}
		g.IsRecommended = isSystem == 1 || isReservedGroupName(g.Name)
		if isReservedGroupName(g.Name) {
			recommendationGroupID = append(recommendationGroupID, g.GroupID)
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()

	var existing []int64
	for _, groupID := range recommendationGroupID {
		ids, err := s.groupWordIDsAscending(ctx, groupID)
		if err != nil {
			return nil, nil, err
		}
		existing = append(existing, ids...)
	}
	sort.Slice(existing, func(i, j int) bool { return existing[i] < existing[j] })
	return groups, existing, nil
}

func (s *Store) groupWordIDsAscending(ctx context.Context, groupID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT word_id FROM word_group_members WHERE group_id = ? ORDER BY word_id`, groupID)
	if err != nil {
		return nil, fmt.Errorf("load report group words: %w", err)
	}
	defer rows.Close()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan report group word: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type reportWordState struct {
	proficiency    int
	reviewCount    int
	lastReviewedAt *time.Time
}

// cutoffState rebuilds a word's state at cutoff. A pre-cutoff log wins; when
// only later logs exist, the earliest one is inverted; with no logs at all the
// current row is used (imports may carry proficiency and review counts).
func cutoffState(w reportWordRow, preLast, postFirst map[int64]RecallLog) reportWordState {
	if l, ok := preLast[w.ID]; ok {
		t := l.ReviewedAt.UTC()
		return reportWordState{proficiency: l.ProficiencyAfter, reviewCount: l.ReviewCount, lastReviewedAt: &t}
	}
	if l, ok := postFirst[w.ID]; ok {
		reviewCount := l.ReviewCount - 1
		if reviewCount < 0 {
			reviewCount = 0
		}
		return reportWordState{
			proficiency: inverseAnswer(l.ProficiencyAfter, l.Known),
			reviewCount: reviewCount,
		}
	}
	return reportWordState{
		proficiency:    w.Proficiency,
		reviewCount:    w.ReviewCount,
		lastReviewedAt: w.LastReviewedAt,
	}
}

func inverseAnswer(after int, known bool) int {
	if known {
		if after > 1 {
			return after - 1
		}
		return 1
	}
	if after < 10 {
		return after + 1
	}
	return 10
}

// buildDailyAnswers returns every answer of the report day with the day-start
// proficiency replayed onto it, including answers for deleted words.
func buildDailyAnswers(today []RecallLog) []ReportAnswer {
	start := dayStartProficiencies(today)
	out := make([]ReportAnswer, 0, len(today))
	for _, l := range today {
		var wordID, notebookID *int64
		if l.WordID != nil {
			id := *l.WordID
			wordID = &id
		}
		if l.NotebookID != nil {
			id := *l.NotebookID
			notebookID = &id
		}
		out = append(out, ReportAnswer{
			WordID:                wordID,
			NotebookID:            notebookID,
			NotebookName:          l.NotebookName,
			Word:                  l.Word,
			Known:                 l.Known,
			ProficiencyAtDayStart: start[reportLogKey(l)],
			ProficiencyAfter:      l.ProficiencyAfter,
			ReviewCount:           l.ReviewCount,
			ReviewedAt:            l.ReviewedAt,
		})
	}
	return out
}

// dayStartProficiencies replays each word's answers backwards to recover the
// proficiency at the local day start. Deleted words are grouped by their
// notebook/word snapshot because their word_id is gone.
func dayStartProficiencies(logs []RecallLog) map[string]int {
	groups := make(map[string][]RecallLog)
	var order []string
	for _, l := range logs {
		key := reportLogKey(l)
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], l)
	}
	out := make(map[string]int, len(order))
	for _, key := range order {
		ls := groups[key]
		p := ls[len(ls)-1].ProficiencyAfter
		for i := len(ls) - 1; i >= 0; i-- {
			p = inverseAnswer(p, ls[i].Known)
		}
		out[key] = p
	}
	return out
}

func reportLogKey(l RecallLog) string {
	if l.WordID != nil {
		return "w:" + strconv.FormatInt(*l.WordID, 10)
	}
	return "n:" + l.NotebookName + "\x00" + strings.ToLower(strings.TrimSpace(l.Word))
}

func statsFor(logs []RecallLog) ReportDailyStats {
	var st ReportDailyStats
	words := make(map[string]bool)
	for _, l := range logs {
		st.AnswerCount++
		if l.Known {
			st.KnownCount++
		} else {
			st.UnknownCount++
		}
		words[strings.ToLower(strings.TrimSpace(l.Word))] = true
	}
	st.DistinctWordCount = len(words)
	if st.AnswerCount > 0 {
		st.Accuracy = round4(float64(st.KnownCount) / float64(st.AnswerCount))
	}
	return st
}

func trendFor(date string, logs []RecallLog) ReportDayTrend {
	st := statsFor(logs)
	signals := make(map[int64]bool)
	for _, l := range logs {
		if l.WordID != nil && l.Known && l.ProficiencyAfter == 6 {
			signals[*l.WordID] = true
		}
	}
	return ReportDayTrend{
		Date:                   date,
		AnswerCount:            st.AnswerCount,
		KnownCount:             st.KnownCount,
		UnknownCount:           st.UnknownCount,
		Accuracy:               st.Accuracy,
		DistinctWordCount:      st.DistinctWordCount,
		NewLearningSignalCount: len(signals),
	}
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
