package report

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"

	"github.com/yaofeng/kids-study-words/internal/store"
)

// ListNotebooks returns the account's notebooks, default first.
func (t *Toolbox) ListNotebooks(ctx context.Context) ([]NotebookInfo, error) {
	nbs, err := t.store.ListNotebooks(t.scopedCtx(ctx), t.scope.UserID)
	if err != nil {
		return nil, fmt.Errorf("report: list notebooks: %w", err)
	}
	out := make([]NotebookInfo, 0, len(nbs))
	for _, nb := range nbs {
		out = append(out, NotebookInfoFrom(nb))
	}
	return out, nil
}

// ListWords lists one notebook's words, optionally filtered to a group, in
// the requested order and page. With Scope.Cutoff set, word progress and
// review state are reconstructed at the cutoff.
func (t *Toolbox) ListWords(ctx context.Context, notebookID, groupID int64, sortKey string, limit, offset int) (ListWordsPage, error) {
	nb, err := t.ownedNotebook(ctx, notebookID)
	if err != nil {
		return ListWordsPage{}, err
	}

	if sortKey == "" {
		sortKey = "added"
	}
	switch sortKey {
	case "added", "proficiency", "reviewed":
	default:
		return ListWordsPage{}, ErrInvalidSort
	}

	words, err := t.notebookWords(ctx, nb.ID, sortKey)
	if err != nil {
		return ListWordsPage{}, err
	}

	if groupID != 0 {
		g, err := t.ownedGroup(ctx, groupID)
		if err != nil {
			return ListWordsPage{}, err
		}
		if g.NotebookID != nb.ID {
			return ListWordsPage{}, ErrGroupNotebookMismatch
		}
		ids, err := t.store.GroupWordIDs(t.scopedCtx(ctx), t.scope.UserID, g.ID)
		if errors.Is(err, store.ErrNotFound) {
			return ListWordsPage{}, ErrGroupNotFound
		}
		if err != nil {
			return ListWordsPage{}, fmt.Errorf("report: list group words: %w", err)
		}
		words = filterWordsByGroup(words, ids)
	}

	memberships, err := t.store.GroupMemberships(t.scopedCtx(ctx), nb.ID)
	if err != nil {
		slog.Warn("report: list words group memberships", "notebook_id", nb.ID, "err", err)
		memberships = nil
	}

	total := len(words)
	start, end := pageBounds(total, limit, offset)
	page := words[start:end]

	out := ListWordsPage{
		Words:   make([]WordInfo, 0, len(page)),
		Total:   total,
		HasMore: end < total,
	}
	if out.HasMore {
		out.NextOffset = end
	}
	for _, w := range page {
		out.Words = append(out.Words, WordInfoFrom(w, memberships[w.ID]))
	}
	return out, nil
}

// ListGroups returns one notebook's groups, most recently viewed first.
func (t *Toolbox) ListGroups(ctx context.Context, notebookID int64) ([]GroupInfo, error) {
	nb, err := t.ownedNotebook(ctx, notebookID)
	if err != nil {
		return nil, err
	}
	groups, err := t.store.ListWordGroups(t.scopedCtx(ctx), nb.ID)
	if err != nil {
		return nil, fmt.Errorf("report: list word groups: %w", err)
	}
	out := make([]GroupInfo, 0, len(groups))
	for _, g := range groups {
		out = append(out, GroupInfoFrom(g))
	}
	return out, nil
}

// GetGroup returns one group and one page of its words in added order.
func (t *Toolbox) GetGroup(ctx context.Context, groupID int64, limit, offset int) (GroupPage, error) {
	g, err := t.ownedGroup(ctx, groupID)
	if err != nil {
		return GroupPage{}, err
	}
	ids, err := t.store.GroupWordIDs(t.scopedCtx(ctx), t.scope.UserID, g.ID)
	if errors.Is(err, store.ErrNotFound) {
		return GroupPage{}, ErrGroupNotFound
	}
	if err != nil {
		return GroupPage{}, fmt.Errorf("report: list group words: %w", err)
	}
	words, err := t.notebookWords(ctx, g.NotebookID, "added")
	if err != nil {
		return GroupPage{}, err
	}
	filtered := filterWordsByGroup(words, ids)

	memberships, err := t.store.GroupMemberships(t.scopedCtx(ctx), g.NotebookID)
	if err != nil {
		slog.Warn("report: get group memberships", "notebook_id", g.NotebookID, "err", err)
		memberships = nil
	}

	total := len(filtered)
	start, end := pageBounds(total, limit, offset)
	page := filtered[start:end]

	out := GroupPage{
		Group:   GroupInfoFrom(g),
		Words:   make([]WordInfo, 0, len(page)),
		Total:   total,
		HasMore: end < total,
	}
	if out.HasMore {
		out.NextOffset = end
	}
	for _, w := range page {
		out.Words = append(out.Words, WordInfoFrom(w, memberships[w.ID]))
	}
	return out, nil
}

// ownedNotebook resolves a notebook that belongs to Scope.UserID, mapping a
// missing or foreign notebook to the short contract error.
func (t *Toolbox) ownedNotebook(ctx context.Context, notebookID int64) (store.Notebook, error) {
	nb, err := t.store.NotebookByID(t.scopedCtx(ctx), t.scope.UserID, notebookID)
	if errors.Is(err, store.ErrNotFound) {
		return store.Notebook{}, ErrNotebookNotFound
	}
	if err != nil {
		return store.Notebook{}, fmt.Errorf("report: load notebook: %w", err)
	}
	return nb, nil
}

// ownedGroup resolves a group that belongs to Scope.UserID, mapping a missing
// or foreign group to the short contract error.
func (t *Toolbox) ownedGroup(ctx context.Context, groupID int64) (store.WordGroup, error) {
	g, err := t.store.WordGroupByID(t.scopedCtx(ctx), t.scope.UserID, groupID)
	if errors.Is(err, store.ErrNotFound) {
		return store.WordGroup{}, ErrGroupNotFound
	}
	if err != nil {
		return store.WordGroup{}, fmt.Errorf("report: load group: %w", err)
	}
	return g, nil
}

// notebookWords loads a notebook's words either at the current state or at
// Scope.Cutoff. The cutoff path is sorted in Go to reproduce ListWords' SQL
// ordering for every whitelisted key.
func (t *Toolbox) notebookWords(ctx context.Context, notebookID int64, sortKey string) ([]store.Word, error) {
	if t.scope.Cutoff == nil {
		words, err := t.store.ListWords(t.scopedCtx(ctx), notebookID, sortKey)
		if err != nil {
			return nil, fmt.Errorf("report: list words: %w", err)
		}
		return words, nil
	}
	words, err := t.store.ListWordsAtCutoff(t.scopedCtx(ctx), notebookID, *t.scope.Cutoff)
	if err != nil {
		return nil, fmt.Errorf("report: list words at cutoff: %w", err)
	}
	sortWordsAtCutoff(words, sortKey)
	return words, nil
}

// sortWordsAtCutoff reproduces store.ListWords' ORDER BY clauses in Go.
func sortWordsAtCutoff(words []store.Word, sortKey string) {
	sort.SliceStable(words, func(i, j int) bool {
		return wordAtCutoffLess(words[i], words[j], sortKey)
	})
}

// wordAtCutoffLess implements the three whitelisted SQL orderings:
// added_at DESC, id DESC; proficiency ASC, added_at DESC, id DESC; and
// last_reviewed_at IS NULL, last_reviewed_at DESC, added_at DESC, id DESC.
func wordAtCutoffLess(a, b store.Word, sortKey string) bool {
	switch sortKey {
	case "proficiency":
		if a.Proficiency != b.Proficiency {
			return a.Proficiency < b.Proficiency
		}
	case "reviewed":
		if (a.LastReviewedAt == nil) != (b.LastReviewedAt == nil) {
			return a.LastReviewedAt != nil
		}
		if a.LastReviewedAt != nil && !a.LastReviewedAt.Equal(*b.LastReviewedAt) {
			return a.LastReviewedAt.After(*b.LastReviewedAt)
		}
	}
	if !a.AddedAt.Equal(b.AddedAt) {
		return a.AddedAt.After(b.AddedAt)
	}
	return a.ID > b.ID
}

// filterWordsByGroup keeps the words whose IDs are in ids, preserving the
// input order.
func filterWordsByGroup(words []store.Word, ids []int64) []store.Word {
	keep := make(map[int64]bool, len(ids))
	for _, id := range ids {
		keep[id] = true
	}
	filtered := make([]store.Word, 0, len(keep))
	for _, w := range words {
		if keep[w.ID] {
			filtered = append(filtered, w)
		}
	}
	return filtered
}

// pageBounds clamps a page request to the shared contract and returns the
// half-open bounds of the page within total.
func pageBounds(total, limit, offset int) (start, end int) {
	if limit <= 0 {
		limit = DefaultPageLimit
	}
	if limit > MaxPageLimit {
		limit = MaxPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	start = min(offset, total)
	end = min(start+limit, total)
	return start, end
}
