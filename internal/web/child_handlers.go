package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/auth"
	"github.com/yaofeng/kids-study-words/internal/store"
)

// selectChildView feeds the full-screen child selection page.
type selectChildView struct {
	Base
	Next            string
	SelectedChildID int64
}

func (s *Server) renderSelectChild(w http.ResponseWriter, r *http.Request, status int, next string, selected int64, msg string) {
	base, ok := s.pageData(w, r, "选择儿童", "")
	if !ok {
		return
	}
	base.HideNav = true
	base.Error = msg
	data := selectChildView{Base: base, Next: next, SelectedChildID: selected}
	if data.SelectedChildID == 0 && len(base.Children) == 1 {
		data.SelectedChildID = base.Children[0].ID
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = s.renderer.page(w, status, "select_child", data)
}

// handleSelectChildPage shows the child picker. The page script checks the
// browser's saved child id and auto-submits when it matches an existing child.
func (s *Server) handleSelectChildPage(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	children, err := s.store.ListChildren(r.Context(), user.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(children) == 0 {
		// Defensive: every account must own at least one child.
		if _, _, err := s.store.CreateChild(r.Context(), user.ID, store.DefaultChildName); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	next := safeNext(r.URL.Query().Get("next"))
	selected := currentChild(r).ID
	s.renderSelectChild(w, r, http.StatusOK, next, selected, "")
}

// handleSelectChildPost validates the chosen child, stores it on the login
// session and redirects to the original target.
func (s *Server) handleSelectChildPost(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	userID := currentUser(r).ID
	childID, ok := parseID(r.PostForm.Get("child_id"))
	if !ok {
		next := safeNext(r.PostForm.Get("next"))
		s.renderSelectChild(w, r, http.StatusBadRequest, next, 0, "请选择一个儿童。")
		return
	}
	if _, err := s.store.ChildByID(r.Context(), userID, childID); err != nil {
		next := safeNext(r.PostForm.Get("next"))
		if errors.Is(err, store.ErrNotFound) {
			s.renderSelectChild(w, r, http.StatusOK, next, 0, "这个儿童不存在，请重新选择。")
			return
		}
		s.fail(w, r, err)
		return
	}
	sess := currentSession(r)
	if sess == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err := s.store.SetSessionActiveChild(r.Context(), sess.TokenHash, userID, childID); err != nil {
		s.fail(w, r, err)
		return
	}
	next := r.PostForm.Get("next")
	redirect := "/lookup"
	if strings.TrimSpace(next) != "" {
		redirect = safeNext(next)
	}
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// handleSwitchChild switches the active child from the navigation bar or the
// settings page and returns to the page the user came from.
func (s *Server) handleSwitchChild(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	userID := currentUser(r).ID
	childID, ok := parseID(r.PostForm.Get("child_id"))
	if !ok {
		s.renderError(w, r, http.StatusBadRequest, "请选择一个儿童。")
		return
	}
	if _, err := s.store.ChildByID(r.Context(), userID, childID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "儿童不存在。")
			return
		}
		s.fail(w, r, err)
		return
	}
	sess := currentSession(r)
	if sess == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err := s.store.SetSessionActiveChild(r.Context(), sess.TokenHash, userID, childID); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect := "/settings"
	if next := strings.TrimSpace(r.PostForm.Get("next")); next != "" {
		redirect = safeNext(next)
	}
	redirect = s.childSwitchFallback(r, userID, childID, redirect)
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// childSwitchFallback sends a switch away from a child-specific detail page
// (notebook detail/subpages or a report date) to its module list when the
// newly selected child has no matching resource, instead of leaving the user
// on a 404.
func (s *Server) childSwitchFallback(r *http.Request, userID, childID int64, target string) string {
	target = safeNext(target)
	u, err := url.Parse(target)
	if err != nil {
		return "/lookup"
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	childCtx := store.WithChild(r.Context(), userID, childID)
	switch {
	case len(parts) >= 2 && parts[0] == "notebooks":
		nbID, ok := parseID(parts[1])
		if !ok {
			return "/notebooks"
		}
		nb, err := s.store.NotebookByID(childCtx, userID, nbID)
		if errors.Is(err, store.ErrNotFound) {
			return "/notebooks"
		}
		if err != nil {
			return target
		}
		if len(parts) >= 4 && parts[2] == "groups" {
			groupID, ok := parseID(parts[3])
			if !ok {
				return "/notebooks"
			}
			g, err := s.store.WordGroupByID(childCtx, userID, groupID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && g.NotebookID != nb.ID) {
				return "/notebooks"
			}
		}
		if len(parts) >= 4 && parts[2] == "words" {
			wordID, ok := parseID(parts[3])
			if !ok {
				return "/notebooks"
			}
			if _, err := s.store.WordByID(childCtx, nb.ID, wordID); errors.Is(err, store.ErrNotFound) {
				return "/notebooks"
			}
		}
	case len(parts) == 2 && parts[0] == "reports":
		date := parts[1]
		if date == "today" {
			return target
		}
		parsed, err := time.ParseInLocation("2006-01-02", date, s.loc)
		if err != nil || parsed.Format("2006-01-02") != date {
			return "/reports"
		}
		if date == s.now().In(s.loc).Format("2006-01-02") {
			return target
		}
		if _, err := s.store.ReportByUserDate(childCtx, userID, date); errors.Is(err, store.ErrNotFound) {
			return "/reports"
		}
	}
	return target
}

func (s *Server) handleCreateChild(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	name := r.PostForm.Get("name")
	if _, _, err := s.store.CreateChild(r.Context(), currentUser(r).ID, name); err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidChildName):
			s.renderSettingsError(w, r, http.StatusOK, "儿童名称需为 1–40 个字符。")
		case errors.Is(err, store.ErrDuplicate):
			s.renderSettingsError(w, r, http.StatusOK, "已经有同名的儿童了。")
		default:
			s.fail(w, r, err)
		}
		return
	}
	setFlash(w, "儿童已创建。")
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (s *Server) handleRenameChild(w http.ResponseWriter, r *http.Request) {
	childID, ok := parseID(r.PathValue("id"))
	if !ok {
		s.renderError(w, r, http.StatusNotFound, "儿童不存在。")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	if _, err := s.store.RenameChild(r.Context(), currentUser(r).ID, childID, r.PostForm.Get("name")); err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidChildName):
			s.renderSettingsError(w, r, http.StatusOK, "儿童名称需为 1–40 个字符。")
		case errors.Is(err, store.ErrDuplicate):
			s.renderSettingsError(w, r, http.StatusOK, "已经有同名的儿童了。")
		case errors.Is(err, store.ErrNotFound):
			s.renderError(w, r, http.StatusNotFound, "儿童不存在。")
		default:
			s.fail(w, r, err)
		}
		return
	}
	setFlash(w, "儿童已改名。")
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

func (s *Server) handleDeleteChild(w http.ResponseWriter, r *http.Request) {
	childID, ok := parseID(r.PathValue("id"))
	if !ok {
		s.renderError(w, r, http.StatusNotFound, "儿童不存在。")
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	userID := currentUser(r).ID
	child, err := s.store.ChildByID(r.Context(), userID, childID)
	if errors.Is(err, store.ErrNotFound) {
		s.renderError(w, r, http.StatusNotFound, "儿童不存在。")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	user, err := s.store.UserByID(r.Context(), userID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !auth.CheckPassword(user.PasswordHash, r.PostForm.Get("password")) {
		s.renderSettingsError(w, r, http.StatusOK, "密码不对，儿童没有删除。")
		return
	}
	if r.PostForm.Get("confirm") != "yes" {
		s.renderSettingsError(w, r, http.StatusOK, "删除儿童需要先勾选确认。")
		return
	}

	allChildren, err := s.store.ListChildren(r.Context(), userID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(allChildren) <= 1 {
		s.renderSettingsError(w, r, http.StatusOK, "最后一个儿童不能删除。")
		return
	}

	currentID := currentChild(r).ID
	keepID := int64(0)
	if childID == currentID {
		parsed, ok := parseID(r.PostForm.Get("keep_child_id"))
		if !ok || parsed == childID {
			s.renderSettingsError(w, r, http.StatusOK, "删除当前儿童前，请选择一个保留的儿童。")
			return
		}
		if _, err := s.store.ChildByID(r.Context(), userID, parsed); err != nil {
			s.renderSettingsError(w, r, http.StatusOK, "请选择一个有效的保留儿童。")
			return
		}
		keepID = parsed
	}

	if err := s.store.DeleteChild(r.Context(), userID, childID); err != nil {
		switch {
		case errors.Is(err, store.ErrLastChild):
			s.renderSettingsError(w, r, http.StatusOK, "最后一个儿童不能删除。")
		case errors.Is(err, store.ErrNotFound):
			s.renderError(w, r, http.StatusNotFound, "儿童不存在。")
		default:
			s.fail(w, r, err)
		}
		return
	}
	if keepID != 0 {
		if sess := currentSession(r); sess != nil {
			if err := s.store.SetSessionActiveChild(r.Context(), sess.TokenHash, userID, keepID); err != nil {
				s.fail(w, r, err)
				return
			}
			sess.ActiveChildID = keepID
		}
	}
	setFlash(w, "儿童「"+child.Name+"」已删除。")
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}
