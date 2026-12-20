package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Child import modes for one source child.
const (
	ChildImportModeMerge  = "merge"
	ChildImportModeCreate = "create"
)

// Child import validation errors carry short Chinese messages safe to show.
var (
	ErrImportSameAccount  = &ChildImportError{Message: "不能从当前账号导入儿童。"}
	ErrImportNoChildren   = &ChildImportError{Message: "请至少勾选一个要导入的儿童。"}
	ErrImportSourceChild  = &ChildImportError{Message: "来源儿童不存在或不属于来源账号。"}
	ErrImportDuplicate    = &ChildImportError{Message: "同一个来源儿童不能重复选择。"}
	ErrImportNeedsChoice  = &ChildImportError{Message: "同名儿童需要逐个选择「合并到已有儿童」或「新建并改名」。"}
	ErrImportRenameNeeded = &ChildImportError{Message: "选择新建时必须填写当前账号内唯一的新名称。"}
)

// ChildImportError is a user-facing cross-account import validation error.
type ChildImportError struct {
	Message string
}

func (e *ChildImportError) Error() string { return e.Message }

// ChildImportSelection is one chosen source child and its conflict decision.
type ChildImportSelection struct {
	SourceChildID int64
	Mode          string // "merge", "create", or "" (only allowed when names do not conflict)
	NewName       string
}

// ChildImportPreview describes one source child before importing.
type ChildImportPreview struct {
	Child           Child
	Notebooks       int
	Words           int
	Groups          int
	Logs            int
	Reports         int
	Conflict        bool
	ExistingChildID int64
}

// ChildImportStats summarises what an import changed on the target account.
type ChildImportStats struct {
	ChildrenCreated       int
	ChildrenMerged        int
	Notebooks             int
	Words                 int
	WordsCreated          int
	WordsUpdated          int
	Groups                int
	GroupMembershipsAdded int
	Logs                  int
	Reports               int
}

// PreviewChildImport lists the source account's children with data counts and
// whether each name already exists on the target account.
func (s *Store) PreviewChildImport(ctx context.Context, targetUserID, sourceUserID int64) ([]ChildImportPreview, error) {
	if targetUserID == sourceUserID {
		return nil, ErrImportSameAccount
	}
	children, err := s.ListChildren(ctx, sourceUserID)
	if err != nil {
		return nil, err
	}
	targets, err := s.ListChildren(ctx, targetUserID)
	if err != nil {
		return nil, err
	}
	targetByName := make(map[string]int64, len(targets))
	for _, c := range targets {
		targetByName[strings.ToLower(c.Name)] = c.ID
	}
	out := make([]ChildImportPreview, 0, len(children))
	for _, child := range children {
		p := ChildImportPreview{Child: child}
		if err := s.db.QueryRowContext(ctx, `
			SELECT
			  (SELECT COUNT(*) FROM notebooks WHERE child_id = ?),
			  (SELECT COUNT(*) FROM words w JOIN notebooks n ON n.id = w.notebook_id WHERE n.child_id = ?),
			  (SELECT COUNT(*) FROM word_groups g JOIN notebooks n ON n.id = g.notebook_id WHERE n.child_id = ?),
			  (SELECT COUNT(*) FROM recall_logs WHERE child_id = ?),
			  (SELECT COUNT(*) FROM reports WHERE child_id = ?)`,
			child.ID, child.ID, child.ID, child.ID, child.ID).
			Scan(&p.Notebooks, &p.Words, &p.Groups, &p.Logs, &p.Reports); err != nil {
			return nil, fmt.Errorf("preview child import: %w", err)
		}
		if id, ok := targetByName[strings.ToLower(child.Name)]; ok {
			p.Conflict = true
			p.ExistingChildID = id
		}
		out = append(out, p)
	}
	return out, nil
}

type childImportPlan struct {
	sourceChild     Child
	targetChildID   int64
	targetChildName string
	create          bool
}

// ImportChildren copies the selected source children into the target account
// in one transaction. Source data is only read; credentials are not part of
// this call. Any validation or write failure rolls the whole import back.
func (s *Store) ImportChildren(ctx context.Context, targetUserID, sourceUserID int64, selections []ChildImportSelection) (ChildImportStats, error) {
	var stats ChildImportStats
	if targetUserID == sourceUserID {
		return stats, ErrImportSameAccount
	}
	if len(selections) == 0 {
		return stats, ErrImportNoChildren
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, fmt.Errorf("import children: begin: %w", err)
	}
	defer tx.Rollback()

	// Load both accounts' children for validation and name plans.
	sourceChildren, err := listChildrenTx(ctx, tx, sourceUserID)
	if err != nil {
		return stats, err
	}
	sourceByID := make(map[int64]Child, len(sourceChildren))
	for _, c := range sourceChildren {
		sourceByID[c.ID] = c
	}
	targetChildren, err := listChildrenTx(ctx, tx, targetUserID)
	if err != nil {
		return stats, err
	}
	takenNames := make(map[string]bool, len(targetChildren)+len(selections))
	for _, c := range targetChildren {
		takenNames[strings.ToLower(strings.TrimSpace(c.Name))] = true
	}
	targetByName := make(map[string]Child, len(targetChildren))
	for _, c := range targetChildren {
		targetByName[strings.ToLower(strings.TrimSpace(c.Name))] = c
	}

	// Plan and validate everything before writing a single row.
	seenSources := make(map[int64]bool, len(selections))
	plans := make([]childImportPlan, 0, len(selections))
	plannedNewNames := make(map[string]bool, len(selections))
	for _, sel := range selections {
		if seenSources[sel.SourceChildID] {
			return stats, ErrImportDuplicate
		}
		seenSources[sel.SourceChildID] = true
		src, ok := sourceByID[sel.SourceChildID]
		if !ok {
			return stats, ErrImportSourceChild
		}
		mode := strings.ToLower(strings.TrimSpace(sel.Mode))
		existing, conflict := targetByName[strings.ToLower(strings.TrimSpace(src.Name))]
		plan := childImportPlan{sourceChild: src}
		switch {
		case !conflict:
			if mode == ChildImportModeMerge {
				return stats, ErrImportNeedsChoice
			}
			// Direct creation keeps the source name. A new name is only
			// meaningful when resolving a conflict; the UI never offers it here.
			name, err := ValidateChildName(src.Name)
			if err != nil {
				return stats, ErrImportRenameNeeded
			}
			key := strings.ToLower(name)
			if takenNames[key] || plannedNewNames[key] {
				return stats, ErrImportNeedsChoice
			}
			plan.create = true
			plan.targetChildName = name
			plannedNewNames[key] = true
			takenNames[key] = true
		case conflict:
			switch mode {
			case ChildImportModeMerge:
				plan.targetChildID = existing.ID
				plan.targetChildName = existing.Name
			case ChildImportModeCreate:
				name, err := ValidateChildName(sel.NewName)
				if err != nil {
					return stats, ErrImportRenameNeeded
				}
				key := strings.ToLower(name)
				if takenNames[key] || plannedNewNames[key] {
					return stats, &ChildImportError{Message: "儿童名称「" + name + "」在当前账号里已经存在，请换一个。"}
				}
				plan.create = true
				plan.targetChildName = name
				plannedNewNames[key] = true
				takenNames[key] = true
			default:
				return stats, ErrImportNeedsChoice
			}
		}
		plans = append(plans, plan)
	}

	// Apply the plan inside the same transaction.
	now := TimeNow()
	for _, plan := range plans {
		srcChild := plan.sourceChild
		var targetChildID int64
		if plan.create {
			stamp := formatTime(now)
			res, err := tx.ExecContext(ctx,
				`INSERT INTO children (user_id, name, created_at, updated_at) VALUES (?, ?, ?, ?)`,
				targetUserID, plan.targetChildName, stamp, stamp)
			if err != nil {
				return stats, fmt.Errorf("import children: create child: %w", err)
			}
			targetChildID, err = res.LastInsertId()
			if err != nil {
				return stats, fmt.Errorf("import children: child id: %w", err)
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO notebooks (user_id, child_id, name, is_default, created_at, updated_at)
				 VALUES (?, ?, ?, 1, ?, ?)`,
				targetUserID, targetChildID, DefaultNotebookName, stamp, stamp); err != nil {
				return stats, fmt.Errorf("import children: create default notebook: %w", err)
			}
			stats.ChildrenCreated++
		} else {
			targetChildID = plan.targetChildID
			stats.ChildrenMerged++
		}

		if err := importChildData(ctx, tx, targetUserID, targetChildID, srcChild.ID, &stats); err != nil {
			return stats, err
		}
	}

	if err := tx.Commit(); err != nil {
		return stats, fmt.Errorf("import children: commit: %w", err)
	}
	return stats, nil
}

func listChildrenTx(ctx context.Context, tx *sql.Tx, userID int64) ([]Child, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT `+childColumns+` FROM children WHERE user_id = ? ORDER BY id ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list children: %w", err)
	}
	defer rows.Close()
	var out []Child
	for rows.Next() {
		c, err := scanChild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func importChildData(ctx context.Context, tx *sql.Tx, targetUserID, targetChildID, sourceChildID int64, stats *ChildImportStats) error {
	// Source and target notebook maps.
	type notebookRow struct {
		ID        int64
		Name      string
		IsDefault bool
		CreatedAt string
		UpdatedAt string
	}
	loadNotebooks := func(childID int64) ([]notebookRow, error) {
		rows, err := tx.QueryContext(ctx,
			`SELECT id, name, is_default, created_at, updated_at FROM notebooks WHERE child_id = ? ORDER BY id ASC`, childID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []notebookRow
		for rows.Next() {
			var n notebookRow
			var isDefault int
			if err := rows.Scan(&n.ID, &n.Name, &isDefault, &n.CreatedAt, &n.UpdatedAt); err != nil {
				return nil, err
			}
			n.IsDefault = isDefault == 1
			out = append(out, n)
		}
		return out, rows.Err()
	}
	sourceNotebooks, err := loadNotebooks(sourceChildID)
	if err != nil {
		return fmt.Errorf("import children: load source notebooks: %w", err)
	}
	targetNotebooks, err := loadNotebooks(targetChildID)
	if err != nil {
		return fmt.Errorf("import children: load target notebooks: %w", err)
	}
	targetNBByName := make(map[string]int64, len(targetNotebooks))
	for _, nb := range targetNotebooks {
		targetNBByName[strings.ToLower(strings.TrimSpace(nb.Name))] = nb.ID
	}
	notebookMap := make(map[int64]int64, len(sourceNotebooks)) // source nb -> target nb
	wordMap := make(map[int64]int64)                           // source word -> target word

	for _, srcNB := range sourceNotebooks {
		key := strings.ToLower(strings.TrimSpace(srcNB.Name))
		targetNBID, ok := targetNBByName[key]
		if !ok {
			res, err := tx.ExecContext(ctx,
				`INSERT INTO notebooks (user_id, child_id, name, is_default, created_at, updated_at)
				 VALUES (?, ?, ?, 0, ?, ?)`,
				targetUserID, targetChildID, srcNB.Name, srcNB.CreatedAt, srcNB.UpdatedAt)
			if err != nil {
				return fmt.Errorf("import children: create notebook %q: %w", srcNB.Name, err)
			}
			targetNBID, err = res.LastInsertId()
			if err != nil {
				return fmt.Errorf("import children: notebook id: %w", err)
			}
			targetNBByName[key] = targetNBID
		}
		notebookMap[srcNB.ID] = targetNBID
		stats.Notebooks++

		// Copy words with the existing merge rules.
		srcWords, err := loadImportWords(ctx, tx, srcNB.ID)
		if err != nil {
			return err
		}
		for _, sw := range srcWords {
			action, err := importWord(ctx, tx, targetNBID, sw.export)
			if err != nil {
				return fmt.Errorf("import children: import word %q: %w", sw.export.Word, err)
			}
			stats.Words++
			switch action {
			case wordCreated:
				stats.WordsCreated++
			case wordUpdated:
				stats.WordsUpdated++
			}
			targetWordID, err := targetWordIDByText(ctx, tx, targetNBID, sw.export.Word)
			if err != nil {
				return err
			}
			wordMap[sw.ID] = targetWordID
		}

		if err := importChildGroups(ctx, tx, srcNB.ID, targetNBID, wordMap, stats); err != nil {
			return err
		}
	}

	if err := importChildLogs(ctx, tx, targetUserID, targetChildID, sourceChildID, notebookMap, stats); err != nil {
		return err
	}
	if err := importChildReports(ctx, tx, targetUserID, targetChildID, sourceChildID, notebookMap, wordMap, stats); err != nil {
		return err
	}
	return nil
}

type importWordSource struct {
	ID     int64
	export ExportWord
}

func loadImportWords(ctx context.Context, tx *sql.Tx, notebookID int64) ([]importWordSource, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, word, phonetic, translation, definition, examples_json,
		       proficiency, added_at, last_reviewed_at, review_count
		FROM words WHERE notebook_id = ? ORDER BY id ASC`, notebookID)
	if err != nil {
		return nil, fmt.Errorf("import children: load source words: %w", err)
	}
	defer rows.Close()
	var out []importWordSource
	for rows.Next() {
		var (
			id                  int64
			w                   ExportWord
			examplesJSON, added string
			lastReviewed        sql.NullString
		)
		if err := rows.Scan(&id, &w.Word, &w.Phonetic, &w.Translation, &w.Definition,
			&examplesJSON, &w.Proficiency, &added, &lastReviewed, &w.ReviewCount); err != nil {
			return nil, err
		}
		if err := scanTime(&w.AddedAt, added); err != nil {
			return nil, err
		}
		if err := scanNullTime(&w.LastReviewedAt, lastReviewed); err != nil {
			return nil, err
		}
		w.Examples = []Example{}
		if strings.TrimSpace(examplesJSON) != "" {
			if err := json.Unmarshal([]byte(examplesJSON), &w.Examples); err != nil {
				return nil, fmt.Errorf("import children: parse examples for %q: %w", w.Word, err)
			}
		}
		out = append(out, importWordSource{ID: id, export: w})
	}
	return out, rows.Err()
}

func targetWordIDByText(ctx context.Context, tx *sql.Tx, notebookID int64, word string) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM words WHERE notebook_id = ? AND word = ? COLLATE NOCASE`,
		notebookID, strings.TrimSpace(word)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("import children: resolve word %q: %w", word, err)
	}
	return id, nil
}

func importChildGroups(ctx context.Context, tx *sql.Tx, sourceNBID, targetNBID int64, wordMap map[int64]int64, stats *ChildImportStats) error {
	type groupRow struct {
		ID        int64
		Name      string
		IsSystem  bool
		CreatedAt string
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, name, is_system, created_at FROM word_groups WHERE notebook_id = ? ORDER BY id ASC`, sourceNBID)
	if err != nil {
		return fmt.Errorf("import children: load source groups: %w", err)
	}
	var groups []groupRow
	for rows.Next() {
		var g groupRow
		var isSystem int
		if err := rows.Scan(&g.ID, &g.Name, &isSystem, &g.CreatedAt); err != nil {
			rows.Close()
			return err
		}
		g.IsSystem = isSystem == 1
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	targetGroups := map[string]int64{}
	grows, err := tx.QueryContext(ctx, `SELECT id, name FROM word_groups WHERE notebook_id = ?`, targetNBID)
	if err != nil {
		return fmt.Errorf("import children: load target groups: %w", err)
	}
	for grows.Next() {
		var id int64
		var name string
		if err := grows.Scan(&id, &name); err != nil {
			grows.Close()
			return err
		}
		targetGroups[strings.ToLower(strings.TrimSpace(name))] = id
	}
	if err := grows.Err(); err != nil {
		grows.Close()
		return err
	}
	grows.Close()

	for _, g := range groups {
		key := strings.ToLower(strings.TrimSpace(g.Name))
		groupID, ok := targetGroups[key]
		if !ok {
			res, err := tx.ExecContext(ctx,
				`INSERT INTO word_groups (notebook_id, name, created_at, is_system) VALUES (?, ?, ?, ?)`,
				targetNBID, g.Name, g.CreatedAt, boolInt(g.IsSystem))
			if err != nil {
				return fmt.Errorf("import children: create group %q: %w", g.Name, err)
			}
			groupID, err = res.LastInsertId()
			if err != nil {
				return fmt.Errorf("import children: group id: %w", err)
			}
			targetGroups[key] = groupID
		} else if g.IsSystem {
			if _, err := tx.ExecContext(ctx,
				`UPDATE word_groups SET is_system = 1 WHERE id = ?`, groupID); err != nil {
				return fmt.Errorf("import children: mark system group: %w", err)
			}
		}
		stats.Groups++

		mrows, err := tx.QueryContext(ctx,
			`SELECT word_id FROM word_group_members WHERE group_id = ? ORDER BY word_id`, g.ID)
		if err != nil {
			return fmt.Errorf("import children: load group members: %w", err)
		}
		var sourceWordIDs []int64
		for mrows.Next() {
			var wid int64
			if err := mrows.Scan(&wid); err != nil {
				mrows.Close()
				return err
			}
			sourceWordIDs = append(sourceWordIDs, wid)
		}
		if err := mrows.Err(); err != nil {
			mrows.Close()
			return err
		}
		mrows.Close()
		for _, swid := range sourceWordIDs {
			twid, ok := wordMap[swid]
			if !ok {
				continue
			}
			res, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO word_group_members (group_id, word_id) VALUES (?, ?)`, groupID, twid)
			if err != nil {
				return fmt.Errorf("import children: add group member: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("import children: add group member: %w", err)
			}
			if n > 0 {
				stats.GroupMembershipsAdded++
			}
		}
	}
	return nil
}

func importChildLogs(ctx context.Context, tx *sql.Tx, targetUserID, targetChildID, sourceChildID int64,
	notebookMap map[int64]int64, stats *ChildImportStats) error {
	// Existing target logs dedupe keys.
	seen := map[string]bool{}
	rows, err := tx.QueryContext(ctx,
		`SELECT word, reviewed_at, known FROM recall_logs WHERE child_id = ?`, targetChildID)
	if err != nil {
		return fmt.Errorf("import children: load target logs: %w", err)
	}
	for rows.Next() {
		var word, reviewed string
		var known int
		if err := rows.Scan(&word, &reviewed, &known); err != nil {
			rows.Close()
			return err
		}
		t, err := parseTime(reviewed)
		if err != nil {
			rows.Close()
			return err
		}
		seen[logKey(word, t, known == 1)] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	type logRow struct {
		NotebookID       sql.NullInt64
		NotebookName     string
		WordID           sql.NullInt64
		Word             string
		Known            bool
		ProficiencyAfter int
		ReviewCount      int
		ReviewedAt       time.Time
	}
	lrows, err := tx.QueryContext(ctx, `
		SELECT notebook_id, notebook_name, word_id, word, known,
		       proficiency_after, review_count, reviewed_at
		FROM recall_logs WHERE child_id = ? ORDER BY id ASC`, sourceChildID)
	if err != nil {
		return fmt.Errorf("import children: load source logs: %w", err)
	}
	var logs []logRow
	for lrows.Next() {
		var l logRow
		var known int
		var reviewed string
		if err := lrows.Scan(&l.NotebookID, &l.NotebookName, &l.WordID, &l.Word, &known,
			&l.ProficiencyAfter, &l.ReviewCount, &reviewed); err != nil {
			lrows.Close()
			return err
		}
		l.Known = known == 1
		if err := scanTime(&l.ReviewedAt, reviewed); err != nil {
			lrows.Close()
			return err
		}
		logs = append(logs, l)
	}
	if err := lrows.Err(); err != nil {
		lrows.Close()
		return err
	}
	lrows.Close()

	for _, l := range logs {
		key := logKey(l.Word, l.ReviewedAt, l.Known)
		if seen[key] {
			continue
		}
		seen[key] = true
		var targetNBID any
		var targetWordID any
		if l.NotebookID.Valid {
			if mapped, ok := notebookMap[l.NotebookID.Int64]; ok {
				targetNBID = mapped
				var wid int64
				err := tx.QueryRowContext(ctx,
					`SELECT id FROM words WHERE notebook_id = ? AND word = ? COLLATE NOCASE`,
					mapped, l.Word).Scan(&wid)
				if err == nil {
					targetWordID = wid
				} else if !errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("import children: resolve log word: %w", err)
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO recall_logs
			  (user_id, child_id, notebook_id, notebook_name, word_id, word, known,
			   proficiency_after, review_count, reviewed_at, round_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '')`,
			targetUserID, targetChildID, targetNBID, l.NotebookName, targetWordID, l.Word,
			boolInt(l.Known), l.ProficiencyAfter, l.ReviewCount, formatTime(l.ReviewedAt)); err != nil {
			return fmt.Errorf("import children: insert log: %w", err)
		}
		stats.Logs++
	}
	return nil
}

func importChildReports(ctx context.Context, tx *sql.Tx, targetUserID, targetChildID, sourceChildID int64,
	notebookMap, wordMap map[int64]int64, stats *ChildImportStats) error {
	targetDates := map[string]bool{}
	drows, err := tx.QueryContext(ctx, `SELECT report_date FROM reports WHERE child_id = ?`, targetChildID)
	if err != nil {
		return fmt.Errorf("import children: load target report dates: %w", err)
	}
	for drows.Next() {
		var d string
		if err := drows.Scan(&d); err != nil {
			drows.Close()
			return err
		}
		targetDates[d] = true
	}
	if err := drows.Err(); err != nil {
		drows.Close()
		return err
	}
	drows.Close()

	type reportRow struct {
		ID                int64
		ReportDate        string
		Status            string
		Score             sql.NullInt64
		NewlyLearnedCount sql.NullInt64
		Comment           string
		NextStep          string
		PayloadJSON       string
		Model             string
		CutoffAt          sql.NullString
		Revision          int
		Trigger           string
		AttemptCount      int
		LastAttemptStatus string
		LastError         string
		LastAttemptAt     sql.NullString
		GeneratedAt       sql.NullString
		UpdatedAt         string
	}
	rrows, err := tx.QueryContext(ctx, `
		SELECT id, report_date, status, score, newly_learned_count, comment, next_step,
		       payload_json, model, cutoff_at, revision, trigger, attempt_count,
		       last_attempt_status, last_error, last_attempt_at, generated_at, updated_at
		FROM reports WHERE child_id = ? ORDER BY report_date ASC, id ASC`, sourceChildID)
	if err != nil {
		return fmt.Errorf("import children: load source reports: %w", err)
	}
	var reports []reportRow
	for rrows.Next() {
		var r reportRow
		if err := rrows.Scan(&r.ID, &r.ReportDate, &r.Status, &r.Score, &r.NewlyLearnedCount,
			&r.Comment, &r.NextStep, &r.PayloadJSON, &r.Model, &r.CutoffAt, &r.Revision,
			&r.Trigger, &r.AttemptCount, &r.LastAttemptStatus, &r.LastError,
			&r.LastAttemptAt, &r.GeneratedAt, &r.UpdatedAt); err != nil {
			rrows.Close()
			return err
		}
		reports = append(reports, r)
	}
	if err := rrows.Err(); err != nil {
		rrows.Close()
		return err
	}
	rrows.Close()

	for _, r := range reports {
		if targetDates[r.ReportDate] {
			continue // keep the target child's report and history for that date
		}
		res, err := tx.ExecContext(ctx, `
			INSERT INTO reports (user_id, child_id, report_date, status, score, newly_learned_count,
			  comment, next_step, payload_json, model, cutoff_at, revision, trigger,
			  claimed_at, attempt_count, last_attempt_status, last_error, last_attempt_at,
			  generated_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, ?, ?)`,
			targetUserID, targetChildID, r.ReportDate, r.Status, r.Score, r.NewlyLearnedCount,
			r.Comment, r.NextStep, r.PayloadJSON, r.Model, r.CutoffAt, r.Revision, r.Trigger,
			r.AttemptCount, r.LastAttemptStatus, r.LastError, r.LastAttemptAt,
			r.GeneratedAt, r.UpdatedAt)
		if err != nil {
			return fmt.Errorf("import children: insert report %s: %w", r.ReportDate, err)
		}
		newReportID, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("import children: report id: %w", err)
		}

		// Recommendations (notebook/word references remapped when present).
		type recRow struct {
			NotebookID   sql.NullInt64
			NotebookName string
			WordID       sql.NullInt64
			Word         string
			Reason       string
			Position     int
		}
		recRows, err := tx.QueryContext(ctx, `
			SELECT notebook_id, notebook_name, word_id, word, reason, position
			FROM report_recommendations WHERE report_id = ? ORDER BY id ASC`, r.ID)
		if err != nil {
			return fmt.Errorf("import children: load recommendations: %w", err)
		}
		var recs []recRow
		for recRows.Next() {
			var rec recRow
			if err := recRows.Scan(&rec.NotebookID, &rec.NotebookName, &rec.WordID, &rec.Word, &rec.Reason, &rec.Position); err != nil {
				recRows.Close()
				return err
			}
			recs = append(recs, rec)
		}
		if err := recRows.Err(); err != nil {
			recRows.Close()
			return err
		}
		recRows.Close()
		for _, rec := range recs {
			var nbID any
			var wid any
			if rec.NotebookID.Valid {
				if mapped, ok := notebookMap[rec.NotebookID.Int64]; ok {
					nbID = mapped
					if rec.WordID.Valid {
						if mappedWord, ok := wordMap[rec.WordID.Int64]; ok {
							wid = mappedWord
						} else {
							// Fall back to matching by word text in the mapped notebook.
							var id int64
							_ = tx.QueryRowContext(ctx,
								`SELECT id FROM words WHERE notebook_id = ? AND word = ? COLLATE NOCASE`,
								mapped, rec.Word).Scan(&id)
							if id != 0 {
								wid = id
							}
						}
					}
				}
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO report_recommendations
				  (report_id, notebook_id, notebook_name, word_id, word, reason, position)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				newReportID, nbID, rec.NotebookName, wid, rec.Word, rec.Reason, rec.Position); err != nil {
				return fmt.Errorf("import children: insert recommendation: %w", err)
			}
		}

		// Tips.
		type tipRow struct {
			NotebookID   sql.NullInt64
			NotebookName string
			WordID       sql.NullInt64
			Word         string
			Phonetic     string
			Translation  string
			Tip          string
			Position     int
		}
		tipRows, err := tx.QueryContext(ctx, `
			SELECT notebook_id, notebook_name, word_id, word, phonetic, translation, tip, position
			FROM report_tips WHERE report_id = ? ORDER BY id ASC`, r.ID)
		if err != nil {
			return fmt.Errorf("import children: load tips: %w", err)
		}
		var tips []tipRow
		for tipRows.Next() {
			var tip tipRow
			if err := tipRows.Scan(&tip.NotebookID, &tip.NotebookName, &tip.WordID, &tip.Word,
				&tip.Phonetic, &tip.Translation, &tip.Tip, &tip.Position); err != nil {
				tipRows.Close()
				return err
			}
			tips = append(tips, tip)
		}
		if err := tipRows.Err(); err != nil {
			tipRows.Close()
			return err
		}
		tipRows.Close()
		for _, tip := range tips {
			var nbID any
			var wid any
			if tip.NotebookID.Valid {
				if mapped, ok := notebookMap[tip.NotebookID.Int64]; ok {
					nbID = mapped
					if tip.WordID.Valid {
						if mappedWord, ok := wordMap[tip.WordID.Int64]; ok {
							wid = mappedWord
						} else {
							var id int64
							_ = tx.QueryRowContext(ctx,
								`SELECT id FROM words WHERE notebook_id = ? AND word = ? COLLATE NOCASE`,
								mapped, tip.Word).Scan(&id)
							if id != 0 {
								wid = id
							}
						}
					}
				}
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO report_tips
				  (report_id, notebook_id, notebook_name, word_id, word, phonetic, translation, tip, position)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				newReportID, nbID, tip.NotebookName, wid, tip.Word, tip.Phonetic, tip.Translation, tip.Tip, tip.Position); err != nil {
				return fmt.Errorf("import children: insert tip: %w", err)
			}
		}

		// Run history for this date (new run ids avoid global collisions).
		if err := copyReportRuns(ctx, tx, targetUserID, targetChildID, sourceChildID, r.ID, newReportID, r.ReportDate); err != nil {
			return err
		}
		stats.Reports++
	}
	return nil
}

func copyReportRuns(ctx context.Context, tx *sql.Tx, targetUserID, targetChildID, sourceChildID, sourceReportID, newReportID int64, reportDate string) error {
	var sourceUserID int64
	if err := tx.QueryRowContext(ctx, `SELECT user_id FROM children WHERE id = ?`, sourceChildID).Scan(&sourceUserID); err != nil {
		return fmt.Errorf("import children: load source owner: %w", err)
	}
	type runRow struct {
		ReportDate string
		Trigger    string
		CutoffAt   string
		Status     string
		Model      string
		StartedAt  string
		FinishedAt sql.NullString
		TraceJSON  string
		ErrorCode  string
		ResultHash string
		ReportID   sql.NullInt64
		Revision   int
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT report_date, trigger, cutoff_at, status, model, started_at, finished_at,
		       trace_json, error_code, result_hash, report_id, revision
		FROM report_agent_runs
		WHERE user_id = ? AND child_id = ? AND report_date = ?
		ORDER BY id ASC`, sourceUserID, sourceChildID, reportDate)
	if err != nil {
		return fmt.Errorf("import children: load report runs: %w", err)
	}
	var runs []runRow
	for rows.Next() {
		var run runRow
		if err := rows.Scan(&run.ReportDate, &run.Trigger, &run.CutoffAt, &run.Status, &run.Model,
			&run.StartedAt, &run.FinishedAt, &run.TraceJSON, &run.ErrorCode, &run.ResultHash,
			&run.ReportID, &run.Revision); err != nil {
			rows.Close()
			return err
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, run := range runs {
		runID, err := randomImportID("imp-")
		if err != nil {
			return err
		}
		idem, err := randomImportID("imp-")
		if err != nil {
			return err
		}
		status := run.Status
		finishedAt := run.FinishedAt
		errorCode := run.ErrorCode
		if status == RunStatusRunning {
			// A copied history must not become an active run in the target.
			status = RunStatusFailed
			errorCode = "interrupted"
			finishedAt = sql.NullString{String: formatTime(TimeNow()), Valid: true}
		}
		var reportID any
		if run.ReportID.Valid && run.ReportID.Int64 == sourceReportID {
			reportID = newReportID
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO report_agent_runs
			  (run_id, user_id, child_id, report_date, trigger, cutoff_at, idempotency_key,
			   status, model, started_at, finished_at, trace_json, error_code, result_hash,
			   report_id, revision)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			runID, targetUserID, targetChildID, run.ReportDate, run.Trigger, run.CutoffAt, idem,
			status, run.Model, run.StartedAt, finishedAt, run.TraceJSON, errorCode,
			run.ResultHash, reportID, run.Revision); err != nil {
			return fmt.Errorf("import children: insert report run: %w", err)
		}
	}
	return nil
}

func randomImportID(prefix string) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("import children: generate id: %w", err)
	}
	return prefix + hex.EncodeToString(b[:]), nil
}
