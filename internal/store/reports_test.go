package store

import (
	"context"
	"testing"
	"time"
)

func TestReportRoundTripAndUniqueKey(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	if _, err := st.db.ExecContext(ctx, `INSERT INTO reports
		(user_id, child_id, report_date, status, score, newly_learned_count, comment, next_step,
		 payload_json, model, cutoff_at, revision, trigger, attempt_count, last_attempt_status,
		 last_error, last_attempt_at, generated_at, updated_at)
		VALUES (?, ?, '2026-12-11', 'success', 86, 4, '评语', '建议', '{"a":1}', 'm', ?, 2, 'manual', 1, 'success', '', ?, ?, ?)`,
		u.ID, nb.ChildID, formatTime(now), formatTime(now), formatTime(now), formatTime(now)); err != nil {
		t.Fatal(err)
	}
	r, err := st.ReportByUserDate(ctx, u.ID, "2026-12-11")
	if err != nil || r.Score == nil || *r.Score != 86 || r.Revision != 2 ||
		r.CutoffAt == nil || r.Trigger != ReportTriggerManual || string(r.Payload) != `{"a":1}` {
		t.Fatalf("report=%+v err=%v", r, err)
	}
	if _, err := st.db.ExecContext(ctx, `INSERT INTO reports
		(user_id, child_id, report_date, status, updated_at) VALUES (?, ?, '2026-12-11', 'success', ?)`,
		u.ID, nb.ChildID, formatTime(now)); err == nil {
		t.Fatal("duplicate (child_id, report_date) must be rejected")
	}
}

func TestListReportsOrderAndBefore(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	u, nb, err := st.CreateFirstUser(ctx, "parent", "hash", "默认生词本")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 15, 0, 0, 0, time.UTC)
	for _, d := range []string{"2026-12-08", "2026-12-09", "2026-12-10"} {
		if _, err := st.db.ExecContext(ctx, `INSERT INTO reports
			(user_id, child_id, report_date, status, updated_at) VALUES (?, ?, ?, 'success', ?)`,
			u.ID, nb.ChildID, d, formatTime(now)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.ListReports(ctx, u.ID, "", 10)
	if err != nil || len(got) != 3 ||
		got[0].ReportDate != "2026-12-10" || got[1].ReportDate != "2026-12-09" ||
		got[2].ReportDate != "2026-12-08" {
		t.Fatalf("all reports: %+v err=%v", got, err)
	}
	got, err = st.ListReports(ctx, u.ID, "2026-12-10", 10)
	if err != nil || len(got) != 2 || got[0].ReportDate != "2026-12-09" || got[1].ReportDate != "2026-12-08" {
		t.Fatalf("before 12-10: %+v err=%v", got, err)
	}
	got, err = st.ListReports(ctx, u.ID, "2026-12-09", 1)
	if err != nil || len(got) != 1 || got[0].ReportDate != "2026-12-08" {
		t.Fatalf("limit 1 before 12-09: %+v err=%v", got, err)
	}
}
