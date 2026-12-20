package toolregistry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// maxGroupWords is the most word names one add/remove call accepts.
const maxGroupWords = 200

// System-group messages shown to clients.
const (
	systemGroupReadOnlyMsg = "「推荐单词」是系统推荐分组，不能手动修改。"
	reservedGroupNameMsg   = "「推荐单词」是系统分组名称，不能手动创建。"
)

// ListGroupsInput is the input of list_groups.
type ListGroupsInput struct {
	ChildSelector
	NotebookID int64 `json:"notebook_id" jsonschema:"生词本 ID"`
}

// ListGroupsOutput is the structured result of list_groups.
type ListGroupsOutput struct {
	Groups []report.GroupInfo `json:"groups"`
}

// GetGroupInput is the input of get_group.
type GetGroupInput struct {
	ChildSelector
	GroupID int64 `json:"group_id" jsonschema:"分组 ID"`
	Limit   int   `json:"limit,omitempty" jsonschema:"每页数量，默认 200，最多 500"`
	Offset  int   `json:"offset,omitempty" jsonschema:"跳过多少个单词，默认 0"`
}

// GetGroupOutput is the structured result of get_group.
type GetGroupOutput struct {
	Group      report.GroupInfo  `json:"group"`
	Words      []report.WordInfo `json:"words"`
	Total      int               `json:"total"`
	HasMore    bool              `json:"has_more"`
	NextOffset int               `json:"next_offset,omitempty"`
}

// CreateGroupInput is the input of create_group.
type CreateGroupInput struct {
	ChildSelector
	NotebookID int64  `json:"notebook_id" jsonschema:"生词本 ID"`
	Name       string `json:"name" jsonschema:"分组名称，1-40 个字"`
}

// CreateGroupOutput is the structured result of create_group.
type CreateGroupOutput struct {
	Group report.GroupInfo `json:"group"`
}

// RenameGroupInput is the input of rename_group.
type RenameGroupInput struct {
	ChildSelector
	GroupID int64  `json:"group_id" jsonschema:"分组 ID"`
	Name    string `json:"name" jsonschema:"新的分组名称，1-40 个字"`
}

// RenameGroupOutput is the structured result of rename_group.
type RenameGroupOutput struct {
	Group report.GroupInfo `json:"group"`
}

// DeleteGroupInput is the input of delete_group.
type DeleteGroupInput struct {
	ChildSelector
	GroupID int64 `json:"group_id" jsonschema:"分组 ID"`
}

// DeleteGroupOutput is the structured result of delete_group.
type DeleteGroupOutput struct {
	Deleted bool   `json:"deleted"`
	Name    string `json:"name"`
}

// GroupWordsInput is the input of add_group_words and remove_group_words.
type GroupWordsInput struct {
	ChildSelector
	GroupID int64    `json:"group_id" jsonschema:"分组 ID"`
	Words   []string `json:"words" jsonschema:"英文单词列表，一次最多 200 个"`
}

// AddGroupWordsOutput is the structured result of add_group_words.
type AddGroupWordsOutput struct {
	Added          []string `json:"added"`
	AlreadyPresent []string `json:"already_present"`
	NotFound       []string `json:"not_found"`
}

// RemoveGroupWordsOutput is the structured result of remove_group_words.
type RemoveGroupWordsOutput struct {
	Removed    []string `json:"removed"`
	NotPresent []string `json:"not_present"`
	NotFound   []string `json:"not_found"`
}

// validGroupName trims a group name and enforces its 1–40 character limit.
func validGroupName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > 40 {
		return "", fmt.Errorf("分组名称需要 1 到 40 个字")
	}
	return name, nil
}

// loadGroup resolves a group the account owns, mapping a missing or foreign
// group to the same short Chinese error.
func loadGroup(ctx context.Context, cfg Config, userID, groupID int64) (store.WordGroup, error) {
	g, err := cfg.Store.WordGroupByID(ctx, userID, groupID)
	if errors.Is(err, store.ErrNotFound) {
		return store.WordGroup{}, fmt.Errorf("分组不存在")
	}
	if err != nil {
		slog.Error("load group", "user_id", userID, "group_id", groupID, "err", err)
		return store.WordGroup{}, fmt.Errorf("读取分组失败，请稍后重试")
	}
	return g, nil
}

// normalizeGroupWordNames trims, validates and case-insensitively dedupes the
// requested word names while preserving their first-seen order.
func normalizeGroupWordNames(names []string) ([]string, error) {
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
			return nil, fmt.Errorf("单词需要 1 到 100 个字符")
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, name)
	}
	return out, nil
}

// resolveGroupWords loads a group the account owns and synchronises the
// requested names with the notebook's words and the group's current members.
func resolveGroupWords(ctx context.Context, cfg Config, userID, groupID int64, names []string) (g store.WordGroup, current map[int64]bool, found map[string]store.Word, notFound []string, err error) {
	g, err = loadGroup(ctx, cfg, userID, groupID)
	if err != nil {
		return g, nil, nil, nil, err
	}
	if g.IsSystem {
		return store.WordGroup{}, nil, nil, nil, fmt.Errorf("%s", systemGroupReadOnlyMsg)
	}
	if len(names) > maxGroupWords {
		return store.WordGroup{}, nil, nil, nil, fmt.Errorf("一次最多处理 %d 个单词", maxGroupWords)
	}

	words, err := cfg.Store.ListWords(ctx, g.NotebookID, "added")
	if err != nil {
		slog.Error("group words: list words", "user_id", userID, "group_id", g.ID, "notebook_id", g.NotebookID, "err", err)
		return store.WordGroup{}, nil, nil, nil, fmt.Errorf("读取生词失败，请稍后重试")
	}
	lookup := make(map[string]store.Word, len(words))
	for _, w := range words {
		lookup[strings.ToLower(w.Word)] = w
	}

	found = make(map[string]store.Word, len(names))
	notFound = make([]string, 0)
	for _, name := range names {
		key := strings.ToLower(name)
		if w, ok := lookup[key]; ok {
			found[key] = w
		} else {
			notFound = append(notFound, name)
		}
	}

	ids, err := cfg.Store.GroupWordIDs(ctx, userID, g.ID)
	if errors.Is(err, store.ErrNotFound) {
		return store.WordGroup{}, nil, nil, nil, fmt.Errorf("分组不存在")
	}
	if err != nil {
		slog.Error("group words: group word ids", "user_id", userID, "group_id", g.ID, "err", err)
		return store.WordGroup{}, nil, nil, nil, fmt.Errorf("读取分组单词失败，请稍后重试")
	}
	current = make(map[int64]bool, len(ids))
	for _, id := range ids {
		current[id] = true
	}
	return g, current, found, notFound, nil
}

func groupTools(cfg Config) []Tool {
	return []Tool{
		newTypedTool(typedSpec[ListGroupsInput, ListGroupsOutput]{
			Name:          "list_groups",
			Description:   "列出某个生词本里的全部分组。",
			Access:        AccessRead,
			ProgressLabel: "正在查看分组",
			ResultLabel:   "已查看分组",
			Run: func(ctx context.Context, userID int64, in ListGroupsInput) (ListGroupsOutput, error) {
				groups, err := report.NewToolbox(cfg.Store, report.Scope{UserID: userID, Loc: cfg.Location}).
					ListGroups(ctx, in.NotebookID)
				if err != nil {
					if errors.Is(err, report.ErrNotebookNotFound) {
						return ListGroupsOutput{}, err
					}
					slog.Error("list_groups", "user_id", userID, "notebook_id", in.NotebookID, "err", err)
					return ListGroupsOutput{}, fmt.Errorf("读取分组失败，请稍后重试")
				}
				return ListGroupsOutput{Groups: groups}, nil
			},
		}),
		newTypedTool(typedSpec[GetGroupInput, GetGroupOutput]{
			Name:          "get_group",
			Description:   "查看一个分组及其中的单词，支持分页。",
			Access:        AccessRead,
			ProgressLabel: "正在查看分组",
			ResultLabel:   "已查看分组",
			Run: func(ctx context.Context, userID int64, in GetGroupInput) (GetGroupOutput, error) {
				page, err := report.NewToolbox(cfg.Store, report.Scope{UserID: userID, Loc: cfg.Location}).
					GetGroup(ctx, in.GroupID, in.Limit, in.Offset)
				if err != nil {
					if passthroughToolboxError(err) {
						return GetGroupOutput{}, err
					}
					slog.Error("get_group", "user_id", userID, "group_id", in.GroupID, "err", err)
					return GetGroupOutput{}, fmt.Errorf("读取分组失败，请稍后重试")
				}
				return GetGroupOutput{
					Group:      page.Group,
					Words:      page.Words,
					Total:      page.Total,
					HasMore:    page.HasMore,
					NextOffset: page.NextOffset,
				}, nil
			},
		}),
		newTypedTool(typedSpec[CreateGroupInput, CreateGroupOutput]{
			Name:          "create_group",
			Description:   "在某个生词本里新建一个分组；同一生词本内名称不能重复（不区分大小写）。",
			Access:        AccessWrite,
			ProgressLabel: "正在处理",
			ResultLabel:   "已创建分组",
			Run: func(ctx context.Context, userID int64, in CreateGroupInput) (CreateGroupOutput, error) {
				nb, err := loadNotebook(ctx, cfg, userID, in.NotebookID)
				if err != nil {
					return CreateGroupOutput{}, err
				}
				name, err := validGroupName(in.Name)
				if err != nil {
					return CreateGroupOutput{}, err
				}
				g, err := cfg.Store.CreateWordGroup(ctx, nb.ID, name)
				if errors.Is(err, store.ErrDuplicate) {
					return CreateGroupOutput{}, fmt.Errorf("已经有同名的分组了")
				}
				if errors.Is(err, store.ErrReservedGroupName) {
					return CreateGroupOutput{}, fmt.Errorf("%s", reservedGroupNameMsg)
				}
				if err != nil {
					slog.Error("create_group", "user_id", userID, "notebook_id", nb.ID, "err", err)
					return CreateGroupOutput{}, fmt.Errorf("创建分组失败，请稍后重试")
				}
				return CreateGroupOutput{Group: groupInfo(g)}, nil
			},
			Preview: func(ctx context.Context, userID int64, in CreateGroupInput) (Preview, error) {
				nb, err := loadNotebook(ctx, cfg, userID, in.NotebookID)
				if err != nil {
					return Preview{}, err
				}
				name, err := validGroupName(in.Name)
				if err != nil {
					return Preview{}, err
				}
				if strings.EqualFold(name, store.RecommendedGroupName) {
					return Preview{}, fmt.Errorf("%s", reservedGroupNameMsg)
				}
				groups, err := cfg.Store.ListWordGroups(ctx, nb.ID)
				if err != nil {
					return Preview{}, toolError("create_group preview: list groups", err)
				}
				for _, other := range groups {
					if strings.EqualFold(other.Name, name) {
						return Preview{}, fmt.Errorf("已经有同名的分组了")
					}
				}
				return Preview{
					Subject: fmt.Sprintf("生词本「%s」", nb.Name),
					Change:  fmt.Sprintf("新建分组「%s」", name),
					Impact:  1,
				}, nil
			},
		}),
		newTypedTool(typedSpec[RenameGroupInput, RenameGroupOutput]{
			Name:          "rename_group",
			Description:   "重命名一个分组；同一生词本内名称不能重复（不区分大小写）。",
			Access:        AccessWrite,
			ProgressLabel: "正在处理",
			ResultLabel:   "已重命名分组",
			Run: func(ctx context.Context, userID int64, in RenameGroupInput) (RenameGroupOutput, error) {
				name, err := validGroupName(in.Name)
				if err != nil {
					return RenameGroupOutput{}, err
				}
				g, err := cfg.Store.RenameWordGroup(ctx, userID, in.GroupID, name)
				if errors.Is(err, store.ErrNotFound) {
					return RenameGroupOutput{}, fmt.Errorf("分组不存在")
				}
				if errors.Is(err, store.ErrDuplicate) {
					return RenameGroupOutput{}, fmt.Errorf("已经有同名的分组了")
				}
				if errors.Is(err, store.ErrSystemGroup) {
					return RenameGroupOutput{}, fmt.Errorf("%s", systemGroupReadOnlyMsg)
				}
				if errors.Is(err, store.ErrReservedGroupName) {
					return RenameGroupOutput{}, fmt.Errorf("%s", reservedGroupNameMsg)
				}
				if err != nil {
					slog.Error("rename_group", "user_id", userID, "group_id", in.GroupID, "err", err)
					return RenameGroupOutput{}, fmt.Errorf("重命名分组失败，请稍后重试")
				}
				return RenameGroupOutput{Group: groupInfo(g)}, nil
			},
			Preview: func(ctx context.Context, userID int64, in RenameGroupInput) (Preview, error) {
				name, err := validGroupName(in.Name)
				if err != nil {
					return Preview{}, err
				}
				g, err := loadGroup(ctx, cfg, userID, in.GroupID)
				if err != nil {
					return Preview{}, err
				}
				if g.IsSystem {
					return Preview{}, fmt.Errorf("%s", systemGroupReadOnlyMsg)
				}
				if strings.EqualFold(name, store.RecommendedGroupName) {
					return Preview{}, fmt.Errorf("%s", reservedGroupNameMsg)
				}
				groups, err := cfg.Store.ListWordGroups(ctx, g.NotebookID)
				if err != nil {
					return Preview{}, toolError("rename_group preview: list groups", err)
				}
				for _, other := range groups {
					if other.ID != g.ID && strings.EqualFold(other.Name, name) {
						return Preview{}, fmt.Errorf("已经有同名的分组了")
					}
				}
				return Preview{
					Subject: fmt.Sprintf("分组「%s」", g.Name),
					Change:  fmt.Sprintf("重命名为「%s」", name),
					Impact:  1,
				}, nil
			},
		}),
		newTypedTool(typedSpec[DeleteGroupInput, DeleteGroupOutput]{
			Name:          "delete_group",
			Description:   "删除一个分组；分组里的单词会保留在生词本里。",
			Access:        AccessWrite,
			ProgressLabel: "正在处理",
			ResultLabel:   "已删除分组",
			Run: func(ctx context.Context, userID int64, in DeleteGroupInput) (DeleteGroupOutput, error) {
				g, err := loadGroup(ctx, cfg, userID, in.GroupID)
				if err != nil {
					return DeleteGroupOutput{}, err
				}
				if err := cfg.Store.DeleteWordGroup(ctx, userID, g.ID); errors.Is(err, store.ErrNotFound) {
					return DeleteGroupOutput{}, fmt.Errorf("分组不存在")
				} else if errors.Is(err, store.ErrSystemGroup) {
					return DeleteGroupOutput{}, fmt.Errorf("%s", systemGroupReadOnlyMsg)
				} else if err != nil {
					slog.Error("delete_group", "user_id", userID, "group_id", g.ID, "err", err)
					return DeleteGroupOutput{}, fmt.Errorf("删除分组失败，请稍后重试")
				}
				return DeleteGroupOutput{Deleted: true, Name: g.Name}, nil
			},
			Preview: func(ctx context.Context, userID int64, in DeleteGroupInput) (Preview, error) {
				g, err := loadGroup(ctx, cfg, userID, in.GroupID)
				if err != nil {
					return Preview{}, err
				}
				if g.IsSystem {
					return Preview{}, fmt.Errorf("%s", systemGroupReadOnlyMsg)
				}
				ids, err := cfg.Store.GroupWordIDs(ctx, userID, g.ID)
				if errors.Is(err, store.ErrNotFound) {
					return Preview{}, fmt.Errorf("分组不存在")
				}
				if err != nil {
					return Preview{}, toolError("delete_group preview: group words", err)
				}
				return Preview{
					Subject: fmt.Sprintf("分组「%s」", g.Name),
					Change:  "删除分组（单词保留在生词本中）",
					Impact:  len(ids),
				}, nil
			},
		}),
		newTypedTool(typedSpec[GroupWordsInput, AddGroupWordsOutput]{
			Name:          "add_group_words",
			Description:   "把生词本里的若干单词加入分组；一次最多 200 个。",
			Access:        AccessWrite,
			ProgressLabel: "正在处理",
			ResultLabel:   "已加入分组",
			Run: func(ctx context.Context, userID int64, in GroupWordsInput) (AddGroupWordsOutput, error) {
				if len(in.Words) > maxGroupWords {
					return AddGroupWordsOutput{}, fmt.Errorf("一次最多处理 %d 个单词", maxGroupWords)
				}
				names, err := normalizeGroupWordNames(in.Words)
				if err != nil {
					return AddGroupWordsOutput{}, err
				}
				g, current, found, notFound, err := resolveGroupWords(ctx, cfg, userID, in.GroupID, names)
				if err != nil {
					return AddGroupWordsOutput{}, err
				}

				out := AddGroupWordsOutput{
					Added:          make([]string, 0, len(names)),
					AlreadyPresent: make([]string, 0),
					NotFound:       notFound,
				}
				newIDs := make([]int64, 0, len(current)+len(found))
				for id := range current {
					newIDs = append(newIDs, id)
				}
				for _, name := range names {
					w, ok := found[strings.ToLower(name)]
					if !ok {
						continue
					}
					if current[w.ID] {
						out.AlreadyPresent = append(out.AlreadyPresent, name)
						continue
					}
					out.Added = append(out.Added, name)
					newIDs = append(newIDs, w.ID)
				}

				if err := cfg.Store.SetGroupWords(ctx, userID, g.ID, newIDs); err != nil {
					if errors.Is(err, store.ErrNotFound) {
						return AddGroupWordsOutput{}, fmt.Errorf("分组不存在")
					}
					if errors.Is(err, store.ErrSystemGroup) {
						return AddGroupWordsOutput{}, fmt.Errorf("%s", systemGroupReadOnlyMsg)
					}
					slog.Error("add_group_words: set group words", "user_id", userID, "group_id", g.ID, "err", err)
					return AddGroupWordsOutput{}, fmt.Errorf("保存分组单词失败，请稍后重试")
				}
				return out, nil
			},
			Preview: func(ctx context.Context, userID int64, in GroupWordsInput) (Preview, error) {
				if len(in.Words) > maxGroupWords {
					return Preview{}, fmt.Errorf("一次最多处理 %d 个单词", maxGroupWords)
				}
				names, err := normalizeGroupWordNames(in.Words)
				if err != nil {
					return Preview{}, err
				}
				g, current, found, notFound, err := resolveGroupWords(ctx, cfg, userID, in.GroupID, names)
				if err != nil {
					return Preview{}, err
				}
				added, alreadyPresent := 0, 0
				for _, name := range names {
					w, ok := found[strings.ToLower(name)]
					if !ok {
						continue
					}
					if current[w.ID] {
						alreadyPresent++
					} else {
						added++
					}
				}
				return Preview{
					Subject: fmt.Sprintf("分组「%s」", g.Name),
					Change: fmt.Sprintf("加入 %d 个单词（%d 个已存在，%d 个不在生词本中）",
						added, alreadyPresent, len(notFound)),
					Impact: added,
				}, nil
			},
		}),
		newTypedTool(typedSpec[GroupWordsInput, RemoveGroupWordsOutput]{
			Name:          "remove_group_words",
			Description:   "把若干单词移出分组；一次最多 200 个。",
			Access:        AccessWrite,
			ProgressLabel: "正在处理",
			ResultLabel:   "已移出分组",
			Run: func(ctx context.Context, userID int64, in GroupWordsInput) (RemoveGroupWordsOutput, error) {
				if len(in.Words) > maxGroupWords {
					return RemoveGroupWordsOutput{}, fmt.Errorf("一次最多处理 %d 个单词", maxGroupWords)
				}
				names, err := normalizeGroupWordNames(in.Words)
				if err != nil {
					return RemoveGroupWordsOutput{}, err
				}
				g, current, found, notFound, err := resolveGroupWords(ctx, cfg, userID, in.GroupID, names)
				if err != nil {
					return RemoveGroupWordsOutput{}, err
				}

				out := RemoveGroupWordsOutput{
					Removed:    make([]string, 0, len(names)),
					NotPresent: make([]string, 0),
					NotFound:   notFound,
				}
				removed := make(map[int64]bool, len(names))
				for _, name := range names {
					w, ok := found[strings.ToLower(name)]
					if !ok {
						continue
					}
					if current[w.ID] {
						out.Removed = append(out.Removed, name)
						removed[w.ID] = true
					} else {
						out.NotPresent = append(out.NotPresent, name)
					}
				}

				newIDs := make([]int64, 0, len(current))
				for id := range current {
					if !removed[id] {
						newIDs = append(newIDs, id)
					}
				}
				if err := cfg.Store.SetGroupWords(ctx, userID, g.ID, newIDs); err != nil {
					if errors.Is(err, store.ErrNotFound) {
						return RemoveGroupWordsOutput{}, fmt.Errorf("分组不存在")
					}
					if errors.Is(err, store.ErrSystemGroup) {
						return RemoveGroupWordsOutput{}, fmt.Errorf("%s", systemGroupReadOnlyMsg)
					}
					slog.Error("remove_group_words: set group words", "user_id", userID, "group_id", g.ID, "err", err)
					return RemoveGroupWordsOutput{}, fmt.Errorf("保存分组单词失败，请稍后重试")
				}
				return out, nil
			},
			Preview: func(ctx context.Context, userID int64, in GroupWordsInput) (Preview, error) {
				if len(in.Words) > maxGroupWords {
					return Preview{}, fmt.Errorf("一次最多处理 %d 个单词", maxGroupWords)
				}
				names, err := normalizeGroupWordNames(in.Words)
				if err != nil {
					return Preview{}, err
				}
				g, current, found, notFound, err := resolveGroupWords(ctx, cfg, userID, in.GroupID, names)
				if err != nil {
					return Preview{}, err
				}
				removed, notPresent := 0, 0
				for _, name := range names {
					w, ok := found[strings.ToLower(name)]
					if !ok {
						continue
					}
					if current[w.ID] {
						removed++
					} else {
						notPresent++
					}
				}
				return Preview{
					Subject: fmt.Sprintf("分组「%s」", g.Name),
					Change: fmt.Sprintf("移出 %d 个单词（%d 个不在分组中，%d 个不在生词本中）",
						removed, notPresent, len(notFound)),
					Impact: removed,
				}, nil
			},
		}),
	}
}
