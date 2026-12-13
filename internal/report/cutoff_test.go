package report

import (
	"errors"
	"testing"
	"time"
)

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load location %q: %v", name, err)
	}
	return loc
}

func TestResolveCutoff(t *testing.T) {
	shanghai := mustLoadLocation(t, "Asia/Shanghai")
	fixed := time.FixedZone("UTC+8", 8*60*60)
	locations := []struct {
		name string
		loc  *time.Location
	}{
		{name: "Asia/Shanghai", loc: shanghai},
		{name: "UTC", loc: time.UTC},
		{name: "fixed UTC+8", loc: fixed},
	}
	for _, lc := range locations {
		t.Run(lc.name, func(t *testing.T) {
			loc := lc.loc
			manualNow := time.Date(2026, time.December, 12, 10, 30, 15, 123456789, loc)
			tests := []struct {
				name    string
				date    time.Time
				trigger Trigger
				now     time.Time
				want    time.Time
				wantErr error
			}{
				{
					name:    "scheduled before 23:00 is not due",
					date:    time.Date(2026, time.December, 12, 0, 0, 0, 0, loc),
					trigger: TriggerScheduled,
					now:     time.Date(2026, time.December, 12, 22, 59, 59, 0, loc),
					wantErr: ErrNotDue,
				},
				{
					name:    "scheduled exactly at 23:00 is due",
					date:    time.Date(2026, time.December, 12, 0, 0, 0, 0, loc),
					trigger: TriggerScheduled,
					now:     time.Date(2026, time.December, 12, 23, 0, 0, 0, loc),
					want:    time.Date(2026, time.December, 12, 23, 0, 0, 0, loc),
				},
				{
					name:    "scheduled past report day uses that day's 23:00",
					date:    time.Date(2026, time.December, 10, 0, 0, 0, 0, loc),
					trigger: TriggerScheduled,
					now:     time.Date(2026, time.December, 12, 9, 0, 0, 0, loc),
					want:    time.Date(2026, time.December, 10, 23, 0, 0, 0, loc),
				},
				{
					name:    "scheduled future report day is rejected",
					date:    time.Date(2026, time.December, 13, 0, 0, 0, 0, loc),
					trigger: TriggerScheduled,
					now:     time.Date(2026, time.December, 12, 23, 30, 0, 0, loc),
					wantErr: ErrFutureDate,
				},
				{
					name:    "manual today returns now unchanged",
					date:    time.Date(2026, time.December, 12, 0, 0, 0, 0, loc),
					trigger: TriggerManual,
					now:     manualNow,
					want:    manualNow,
				},
				{
					name:    "manual past day uses next local midnight",
					date:    time.Date(2026, time.December, 10, 0, 0, 0, 0, loc),
					trigger: TriggerManual,
					now:     manualNow,
					want:    time.Date(2026, time.December, 11, 0, 0, 0, 0, loc),
				},
				{
					name:    "manual future day is rejected",
					date:    time.Date(2026, time.December, 13, 0, 0, 0, 0, loc),
					trigger: TriggerManual,
					now:     manualNow,
					wantErr: ErrFutureDate,
				},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					got, err := ResolveCutoff(tt.date, tt.trigger, tt.now, loc)
					if tt.wantErr != nil {
						if !errors.Is(err, tt.wantErr) {
							t.Fatalf("ResolveCutoff() error = %v, want %v", err, tt.wantErr)
						}
						if !got.IsZero() {
							t.Fatalf("ResolveCutoff() = %v on error, want zero time", got)
						}
						return
					}
					if err != nil {
						t.Fatalf("ResolveCutoff() unexpected error: %v", err)
					}
					if !got.Equal(tt.want) {
						t.Fatalf("ResolveCutoff() = %v, want %v", got, tt.want)
					}
				})
			}
		})
	}
}

func TestResolveCutoffUnknownTrigger(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, time.December, 12, 12, 0, 0, 0, loc)
	if _, err := ResolveCutoff(now, Trigger("bogus"), now, loc); err == nil {
		t.Fatal("ResolveCutoff() with unknown trigger returned nil error")
	}
}

func TestResolveCutoffManualPastDayAcrossDST(t *testing.T) {
	ny := mustLoadLocation(t, "America/New_York")
	// US daylight saving time starts on 2026-03-08, so this local day is only
	// 23 hours long. The next local midnight must still be midnight.
	date := time.Date(2026, time.March, 8, 0, 0, 0, 0, ny)
	now := time.Date(2026, time.March, 10, 12, 0, 0, 0, ny)
	got, err := ResolveCutoff(date, TriggerManual, now, ny)
	if err != nil {
		t.Fatalf("ResolveCutoff() unexpected error: %v", err)
	}
	want := time.Date(2026, time.March, 9, 0, 0, 0, 0, ny)
	if !got.Equal(want) {
		t.Fatalf("ResolveCutoff() = %v, want %v", got, want)
	}
	if elapsed := got.Sub(date); elapsed != 23*time.Hour {
		t.Fatalf("cutoff is %v after local midnight, want 23h (calendar-based next day)", elapsed)
	}
}

func TestReportDateString(t *testing.T) {
	shanghai := mustLoadLocation(t, "Asia/Shanghai")
	tests := []struct {
		name string
		date time.Time
		loc  *time.Location
		want string
	}{
		{
			name: "keeps local calendar day",
			date: time.Date(2026, time.December, 12, 23, 59, 59, 999999999, shanghai),
			loc:  shanghai,
			want: "2026-12-12",
		},
		{
			name: "midnight",
			date: time.Date(2026, time.December, 12, 0, 0, 0, 0, shanghai),
			loc:  shanghai,
			want: "2026-12-12",
		},
		{
			name: "converts into location",
			date: time.Date(2026, time.December, 12, 20, 0, 0, 0, time.UTC),
			loc:  shanghai,
			want: "2026-12-13",
		},
		{
			name: "utc",
			date: time.Date(2026, time.December, 12, 23, 0, 0, 0, time.UTC),
			loc:  time.UTC,
			want: "2026-12-12",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReportDateString(tt.date, tt.loc); got != tt.want {
				t.Fatalf("ReportDateString() = %q, want %q", got, tt.want)
			}
		})
	}
}
