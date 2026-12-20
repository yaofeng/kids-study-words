package toolregistry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// ListNotebooksOutput is the structured result of list_notebooks.
type ListNotebooksOutput struct {
	Notebooks []report.NotebookInfo `json:"notebooks"`
}

// ListNotebooksInput is the input of list_notebooks.
type ListNotebooksInput struct {
	ChildSelector
}

// CreateNotebookInput is the input of create_notebook.
type CreateNotebookInput struct {
	ChildSelector
	Name string `json:"name" jsonschema:"生词本名称，1-40 个字"`
}

// RenameNotebookInput is the input of rename_notebook.
type RenameNotebookInput struct {
	ChildSelector
	NotebookID int64  `json:"notebook_id" jsonschema:"生词本 ID"`
	Name       string `json:"name" jsonschema:"新的生词本名称，1-40 个字"`
}

// NotebookOutput is the structured result of create_notebook and rename_notebook.
type NotebookOutput struct {
	Notebook report.NotebookInfo `json:"notebook"`
}

func notebookInfo(nb store.Notebook) report.NotebookInfo {
	return report.NotebookInfoFrom(nb)
}

func validNotebookName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	n := utf8.RuneCountInString(name)
	if n < 1 || n > 40 {
		return "", fmt.Errorf("生词本名称需要 1 到 40 个字")
	}
	return name, nil
}

func notebookTools(cfg Config) []Tool {
	return []Tool{
		newTypedTool(typedSpec[ListNotebooksInput, ListNotebooksOutput]{
			Name:          "list_notebooks",
			Description:   "列出当前账号的全部生词本，包含词数、默认标记和创建/更新时间。",
			Access:        AccessRead,
			ProgressLabel: "正在查看生词本",
			ResultLabel:   "已查看生词本",
			Run: func(ctx context.Context, userID int64, _ ListNotebooksInput) (ListNotebooksOutput, error) {
				nbs, err := report.NewToolbox(cfg.Store, report.Scope{UserID: userID, Loc: cfg.Location}).ListNotebooks(ctx)
				if err != nil {
					return ListNotebooksOutput{}, toolError("list_notebooks", err)
				}
				return ListNotebooksOutput{Notebooks: nbs}, nil
			},
		}),
		newTypedTool(typedSpec[CreateNotebookInput, NotebookOutput]{
			Name:          "create_notebook",
			Description:   "创建一个新的生词本；名称在账号内不能重复。",
			Access:        AccessWrite,
			ProgressLabel: "正在处理",
			ResultLabel:   "已创建生词本",
			Run: func(ctx context.Context, userID int64, in CreateNotebookInput) (NotebookOutput, error) {
				name, err := validNotebookName(in.Name)
				if err != nil {
					return NotebookOutput{}, err
				}
				nb, err := cfg.Store.CreateNotebook(ctx, userID, name)
				if errors.Is(err, store.ErrDuplicate) {
					return NotebookOutput{}, fmt.Errorf("已经有同名的生词本了")
				}
				if err != nil {
					return NotebookOutput{}, toolError("create_notebook", err)
				}
				return NotebookOutput{Notebook: notebookInfo(nb)}, nil
			},
			Preview: func(ctx context.Context, userID int64, in CreateNotebookInput) (Preview, error) {
				name, err := validNotebookName(in.Name)
				if err != nil {
					return Preview{}, err
				}
				nbs, err := cfg.Store.ListNotebooks(ctx, userID)
				if err != nil {
					return Preview{}, toolError("create_notebook preview", err)
				}
				for _, nb := range nbs {
					if strings.EqualFold(nb.Name, name) {
						return Preview{}, fmt.Errorf("已经有同名的生词本了")
					}
				}
				return Preview{Subject: "生词本", Change: fmt.Sprintf("新建生词本「%s」", name), Impact: 1}, nil
			},
		}),
		newTypedTool(typedSpec[RenameNotebookInput, NotebookOutput]{
			Name:          "rename_notebook",
			Description:   "重命名当前账号的某个生词本；名称在账号内不能重复。",
			Access:        AccessWrite,
			ProgressLabel: "正在处理",
			ResultLabel:   "已重命名生词本",
			Run: func(ctx context.Context, userID int64, in RenameNotebookInput) (NotebookOutput, error) {
				name, err := validNotebookName(in.Name)
				if err != nil {
					return NotebookOutput{}, err
				}
				nb, err := cfg.Store.RenameNotebook(ctx, userID, in.NotebookID, name)
				if errors.Is(err, store.ErrNotFound) {
					return NotebookOutput{}, fmt.Errorf("生词本不存在")
				}
				if errors.Is(err, store.ErrDuplicate) {
					return NotebookOutput{}, fmt.Errorf("已经有同名的生词本了")
				}
				if err != nil {
					return NotebookOutput{}, toolError("rename_notebook", err)
				}
				return NotebookOutput{Notebook: notebookInfo(nb)}, nil
			},
			Preview: func(ctx context.Context, userID int64, in RenameNotebookInput) (Preview, error) {
				name, err := validNotebookName(in.Name)
				if err != nil {
					return Preview{}, err
				}
				nb, err := loadNotebook(ctx, cfg, userID, in.NotebookID)
				if err != nil {
					return Preview{}, err
				}
				nbs, err := cfg.Store.ListNotebooks(ctx, userID)
				if err != nil {
					return Preview{}, toolError("rename_notebook preview", err)
				}
				for _, other := range nbs {
					if other.ID != nb.ID && strings.EqualFold(other.Name, name) {
						return Preview{}, fmt.Errorf("已经有同名的生词本了")
					}
				}
				return Preview{
					Subject: fmt.Sprintf("生词本「%s」", nb.Name),
					Change:  fmt.Sprintf("重命名为「%s」", name),
					Impact:  1,
				}, nil
			},
		}),
	}
}
