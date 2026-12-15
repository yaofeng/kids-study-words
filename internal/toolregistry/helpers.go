package toolregistry

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/yaofeng/kids-study-words/internal/report"
)

// toolError logs an unexpected store or dependency failure and returns a short
// message safe to show the client. Deliberate validation errors keep their own
// specific text and must not use this helper.
func toolError(action string, err error) error {
	slog.Error(action, "err", err)
	return fmt.Errorf("操作失败，请稍后重试")
}

// passthroughToolboxError reports whether err is a deliberate toolbox
// validation error whose short Chinese text is part of the MCP contract.
func passthroughToolboxError(err error) bool {
	return errors.Is(err, report.ErrNotebookNotFound) ||
		errors.Is(err, report.ErrGroupNotFound) ||
		errors.Is(err, report.ErrGroupNotebookMismatch) ||
		errors.Is(err, report.ErrInvalidSort)
}
