package report

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// RunContext is the immutable, server-generated context of one agent report
// run. Its RunID and IdempotencyKey are random secrets created here; no field
// can be constructed from model input or overridden by a tool call.
type RunContext struct {
	RunID          string
	IdempotencyKey string
	UserID         int64
	ChildID        int64
	ReportDate     string
	CutoffAt       time.Time
	Trigger        Trigger
	Locale         string
	Model          string
	StartedAt      time.Time
}

// runSecretBytes is the entropy of RunID and IdempotencyKey: 128 bits, rendered
// as 32 lowercase hex characters.
const runSecretBytes = 16

// NewRunContext builds the context for one run, generating fresh secrets for
// RunID and IdempotencyKey. date is the canonical report date (YYYY-MM-DD).
func NewRunContext(userID int64, date string, trigger Trigger, cutoff time.Time,
	loc *time.Location, model string, now time.Time) (RunContext, error) {
	if loc == nil {
		loc = time.Local
	}
	runID, err := newRunSecret()
	if err != nil {
		return RunContext{}, fmt.Errorf("report: generate run id: %w", err)
	}
	idempotencyKey, err := newRunSecret()
	if err != nil {
		return RunContext{}, fmt.Errorf("report: generate idempotency key: %w", err)
	}
	return RunContext{
		RunID:          runID,
		IdempotencyKey: idempotencyKey,
		UserID:         userID,
		ReportDate:     date,
		CutoffAt:       cutoff,
		Trigger:        trigger,
		Locale:         loc.String(),
		Model:          model,
		StartedAt:      now,
	}, nil
}

// newRunSecret returns a 128-bit random value as 32 lowercase hex characters.
func newRunSecret() (string, error) {
	var b [runSecretBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
