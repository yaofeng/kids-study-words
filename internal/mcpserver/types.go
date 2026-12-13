package mcpserver

import (
	"errors"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// The wire DTOs are the report package's types so MCP and the report agent
// share one schema. JSON tags and field order live in internal/report.

// NotebookInfo is the wire form of a notebook.
type NotebookInfo = report.NotebookInfo

func notebookInfo(nb store.Notebook) NotebookInfo {
	return report.NotebookInfoFrom(nb)
}

// GroupInfo is the wire form of a word group.
type GroupInfo = report.GroupInfo

func groupInfo(g store.WordGroup) GroupInfo {
	return report.GroupInfoFrom(g)
}

// ExampleInfo is the wire form of one bilingual example sentence.
type ExampleInfo = report.ExampleInfo

// WordInfo is the wire form of a vocabulary item, including its groups.
type WordInfo = report.WordInfo

func wordInfo(w store.Word, groups []store.WordGroup) WordInfo {
	return report.WordInfoFrom(w, groups)
}

// passthroughToolboxError reports whether err is a deliberate toolbox
// validation error whose short Chinese text is part of the MCP contract.
func passthroughToolboxError(err error) bool {
	return errors.Is(err, report.ErrNotebookNotFound) ||
		errors.Is(err, report.ErrGroupNotFound) ||
		errors.Is(err, report.ErrGroupNotebookMismatch) ||
		errors.Is(err, report.ErrInvalidSort)
}
