package mcpserver

import (
	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/toolregistry"
)

// The wire DTOs are the report package's types so MCP and the report agent
// share one schema. JSON tags and field order live in internal/report.
type (
	NotebookInfo = report.NotebookInfo
	GroupInfo    = report.GroupInfo
	ExampleInfo  = report.ExampleInfo
	WordInfo     = report.WordInfo
)

// Compatibility aliases for every DTO previously declared in this package.
type (
	ChildInfo              = toolregistry.ChildInfo
	ListChildrenOutput     = toolregistry.ListChildrenOutput
	ListNotebooksInput     = toolregistry.ListNotebooksInput
	ListNotebooksOutput    = toolregistry.ListNotebooksOutput
	CreateNotebookInput    = toolregistry.CreateNotebookInput
	RenameNotebookInput    = toolregistry.RenameNotebookInput
	NotebookOutput         = toolregistry.NotebookOutput
	ListWordsInput         = toolregistry.ListWordsInput
	ListWordsOutput        = toolregistry.ListWordsOutput
	AddWordInput           = toolregistry.AddWordInput
	AddWordOutput          = toolregistry.AddWordOutput
	RemoveWordInput        = toolregistry.RemoveWordInput
	RemoveWordOutput       = toolregistry.RemoveWordOutput
	ListGroupsInput        = toolregistry.ListGroupsInput
	ListGroupsOutput       = toolregistry.ListGroupsOutput
	GetGroupInput          = toolregistry.GetGroupInput
	GetGroupOutput         = toolregistry.GetGroupOutput
	CreateGroupInput       = toolregistry.CreateGroupInput
	CreateGroupOutput      = toolregistry.CreateGroupOutput
	RenameGroupInput       = toolregistry.RenameGroupInput
	RenameGroupOutput      = toolregistry.RenameGroupOutput
	DeleteGroupInput       = toolregistry.DeleteGroupInput
	DeleteGroupOutput      = toolregistry.DeleteGroupOutput
	GroupWordsInput        = toolregistry.GroupWordsInput
	AddGroupWordsOutput    = toolregistry.AddGroupWordsOutput
	RemoveGroupWordsOutput = toolregistry.RemoveGroupWordsOutput
	QueryRecallLogsInput   = toolregistry.QueryRecallLogsInput
	RecallLogRow           = toolregistry.RecallLogRow
	QueryRecallLogsOutput  = toolregistry.QueryRecallLogsOutput
)
