package toolregistry

import (
	"context"
	"errors"
	"strings"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// childUnavailableMessage is the single user-facing error for every invalid,
// deleted or foreign child selector. childRequiredMessage is returned when a
// multi-child account omits the selector entirely.
const (
	childUnavailableMessage = "儿童不存在或不可用"
	childRequiredMessage    = "需要指定儿童，请传入 child_id 或 child_name"
)

// ChildSelector is embedded in every child-scoped tool input. ChildID is the
// stable identifier from list_children; ChildName is a convenience selector.
// Leaving both empty uses the bound context child (chat/web current child) or
// the account's only child; multi-child accounts must specify one.
type ChildSelector struct {
	ChildID   int64  `json:"child_id,omitempty" jsonschema:"可选：儿童 ID（来自 list_children 返回的 id），稳定首选标识；账号只有一个儿童时可省略，多个儿童时必须指定"`
	ChildName string `json:"child_name,omitempty" jsonschema:"可选：儿童名称（不区分大小写）；与 child_id 同时传入时必须指向同一儿童；账号只有一个儿童时可省略，多个儿童时必须指定"`
}

// childSelectable is implemented by all inputs embedding ChildSelector. The
// promoted value-receiver method lets both In and *In satisfy it.
type childSelectable interface {
	childSelector() ChildSelector
}

func (c ChildSelector) childSelector() ChildSelector { return c }

// ChildInfo is one child exposed by list_children.
type ChildInfo struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ListChildrenOutput is the structured result of list_children.
type ListChildrenOutput struct {
	Children []ChildInfo `json:"children"`
}

func childUnavailable() error { return errors.New(childUnavailableMessage) }
func childRequired() error    { return errors.New(childRequiredMessage) }

// resolveChildContext applies an explicit child_id/child_name selector to ctx.
// With no selector it keeps an already-bound context child (web/chat current
// child), auto-selects the account's only child, or asks the caller to choose
// when the account has multiple children. Every lookup is scoped to the
// token's userID; a missing, deleted or foreign child yields the same error.
func resolveChildContext(ctx context.Context, st *store.Store, userID int64, input any) (context.Context, error) {
	selectable, ok := input.(childSelectable)
	if !ok {
		return ctx, nil
	}
	sel := selectable.childSelector()
	rawName := sel.ChildName
	name := strings.TrimSpace(rawName)
	hasID := sel.ChildID != 0
	hasName := rawName != ""
	if !hasID && !hasName {
		if sc, ok := store.ChildFromContext(ctx); ok && sc.UserID == userID && sc.ChildID > 0 {
			if _, err := st.ChildByID(ctx, userID, sc.ChildID); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return ctx, childUnavailable()
				}
				return ctx, toolError("resolve context child", err)
			}
			return ctx, nil
		}
		children, err := st.ListChildren(ctx, userID)
		if err != nil {
			return ctx, toolError("resolve account children", err)
		}
		switch len(children) {
		case 0:
			return ctx, childUnavailable()
		case 1:
			return store.WithChild(ctx, userID, children[0].ID), nil
		default:
			return ctx, childRequired()
		}
	}
	if sel.ChildID < 0 || (hasName && name == "") {
		return ctx, childUnavailable()
	}

	var (
		byID     store.Child
		byName   store.Child
		haveID   bool
		haveName bool
	)
	if hasID {
		child, err := st.ChildByID(ctx, userID, sel.ChildID)
		switch {
		case err == nil:
			byID = child
			haveID = true
		case errors.Is(err, store.ErrNotFound):
			return ctx, childUnavailable()
		default:
			return ctx, toolError("resolve child_id", err)
		}
	}
	if hasName {
		children, err := st.ListChildren(ctx, userID)
		if err != nil {
			return ctx, toolError("resolve child_name", err)
		}
		for _, child := range children {
			if strings.EqualFold(strings.TrimSpace(child.Name), name) {
				byName = child
				haveName = true
				break
			}
		}
		if !haveName {
			return ctx, childUnavailable()
		}
	}

	var chosen store.Child
	switch {
	case haveID && haveName:
		if byID.ID != byName.ID {
			return ctx, childUnavailable()
		}
		chosen = byID
	case haveID:
		chosen = byID
	default:
		chosen = byName
	}
	return store.WithChild(ctx, userID, chosen.ID), nil
}

// withChildSelection wraps a tool so child_id/child_name resolve to a
// verified child before the tool runs or previews.
func withChildSelection(t Tool, st *store.Store) Tool {
	if st == nil {
		return t
	}
	invoke := t.Invoke
	t.Invoke = func(ctx context.Context, userID int64, input any) (any, error) {
		scoped, err := resolveChildContext(ctx, st, userID, input)
		if err != nil {
			return nil, err
		}
		return invoke(scoped, userID, input)
	}
	if t.Preview != nil {
		preview := t.Preview
		t.Preview = func(ctx context.Context, userID int64, input any) (Preview, error) {
			scoped, err := resolveChildContext(ctx, st, userID, input)
			if err != nil {
				return Preview{}, err
			}
			return preview(scoped, userID, input)
		}
	}
	return t
}

func childrenTools(cfg Config) []Tool {
	return []Tool{
		newTypedTool(typedSpec[struct{}, ListChildrenOutput]{
			Name:          "list_children",
			Description:   "列出当前访问令牌所属账号的全部儿童，返回 id 和 name。儿童范围工具可通过 child_id 或 child_name 指定目标儿童；账号只有一个儿童时可省略，多个儿童时必须指定。",
			Access:        AccessRead,
			ProgressLabel: "正在查看儿童",
			ResultLabel:   "已查看儿童",
			Run: func(ctx context.Context, userID int64, _ struct{}) (ListChildrenOutput, error) {
				children, err := cfg.Store.ListChildren(ctx, userID)
				if err != nil {
					return ListChildrenOutput{}, toolError("list_children", err)
				}
				out := ListChildrenOutput{Children: make([]ChildInfo, 0, len(children))}
				for _, child := range children {
					out.Children = append(out.Children, ChildInfo{ID: child.ID, Name: child.Name})
				}
				return out, nil
			},
		}),
	}
}

// childSelectionHint is appended to child-scoped tool descriptions so MCP
// clients discover the optional selector parameters from tools/list itself.
const childSelectionHint = "可选传 child_id 或 child_name 指定儿童（同时传入须指向同一儿童）；账号只有一个儿童时可省略，多个儿童时必须指定。"
