package report

import (
	"regexp"
	"testing"
	"time"
)

func TestNewRunContextGeneratesUniqueSecrets(t *testing.T) {
	loc := mustLoadLocation(t, "Asia/Shanghai")
	cutoff := time.Date(2026, time.December, 12, 23, 0, 0, 0, loc)
	now := time.Date(2026, time.December, 12, 23, 0, 5, 0, loc)

	first, err := NewRunContext(7, "2026-12-12", TriggerScheduled, cutoff, loc, "model-x", now)
	if err != nil {
		t.Fatalf("NewRunContext() unexpected error: %v", err)
	}
	second, err := NewRunContext(7, "2026-12-12", TriggerScheduled, cutoff, loc, "model-x", now)
	if err != nil {
		t.Fatalf("NewRunContext() unexpected error: %v", err)
	}

	if first.UserID != 7 {
		t.Errorf("UserID = %d, want 7", first.UserID)
	}
	if first.ReportDate != "2026-12-12" {
		t.Errorf("ReportDate = %q, want %q", first.ReportDate, "2026-12-12")
	}
	if !first.CutoffAt.Equal(cutoff) {
		t.Errorf("CutoffAt = %v, want %v", first.CutoffAt, cutoff)
	}
	if first.Trigger != TriggerScheduled {
		t.Errorf("Trigger = %q, want %q", first.Trigger, TriggerScheduled)
	}
	if first.Locale != "Asia/Shanghai" {
		t.Errorf("Locale = %q, want %q", first.Locale, "Asia/Shanghai")
	}
	if first.Model != "model-x" {
		t.Errorf("Model = %q, want %q", first.Model, "model-x")
	}
	if !first.StartedAt.Equal(now) {
		t.Errorf("StartedAt = %v, want %v", first.StartedAt, now)
	}

	hex32 := regexp.MustCompile(`^[0-9a-f]{32}$`)
	seen := make(map[string]bool, 4)
	secrets := []struct {
		name  string
		value string
	}{
		{"first RunID", first.RunID},
		{"first IdempotencyKey", first.IdempotencyKey},
		{"second RunID", second.RunID},
		{"second IdempotencyKey", second.IdempotencyKey},
	}
	for _, secret := range secrets {
		if !hex32.MatchString(secret.value) {
			t.Errorf("%s = %q, want 32 lowercase hex characters", secret.name, secret.value)
		}
		if seen[secret.value] {
			t.Errorf("%s = %q was generated before", secret.name, secret.value)
		}
		seen[secret.value] = true
	}
}
