package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yaofeng/kids-study-words/internal/auth"
	"github.com/yaofeng/kids-study-words/internal/store"
)

const childImportTTL = 10 * time.Minute

// childImportSession is the short-lived in-memory authorization created after
// verifying the source account's username and password. It stores no
// credentials; only the account IDs and an expiry are kept.
type childImportSession struct {
	targetUserID int64
	sourceUserID int64
	expiresAt    time.Time
}

// childImportItem is one source child row on the confirmation page.
type childImportItem struct {
	Preview  store.ChildImportPreview
	Checked  bool
	Mode     string
	NewName  string
	Conflict bool
}

// childImportView feeds web/templates/import_children.html.
type childImportView struct {
	Base
	TargetUsername string
	SourceUsername string
	Token          string
	Items          []childImportItem
}

func (s *Server) storeChildImportSession(token string, sess childImportSession) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	now := s.now().UTC()
	for k, v := range s.importSessions {
		if !v.expiresAt.After(now) {
			delete(s.importSessions, k)
		}
	}
	s.importSessions[token] = sess
}

func (s *Server) childImportSession(token string) (childImportSession, bool) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	sess, ok := s.importSessions[token]
	if !ok {
		return childImportSession{}, false
	}
	if !sess.expiresAt.After(s.now().UTC()) {
		delete(s.importSessions, token)
		return childImportSession{}, false
	}
	return sess, true
}

func (s *Server) deleteChildImportSession(token string) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	delete(s.importSessions, token)
}

func importItems(previews []store.ChildImportPreview, formPosted bool, form map[string][]string) []childImportItem {
	items := make([]childImportItem, 0, len(previews))
	for _, p := range previews {
		item := childImportItem{Preview: p, Conflict: p.Conflict}
		if formPosted {
			id := strconv.FormatInt(p.Child.ID, 10)
			item.Checked = len(form["source_"+id]) > 0
			item.Mode = formValue(form, "mode_"+id)
			item.NewName = formValue(form, "name_"+id)
		}
		items = append(items, item)
	}
	return items
}

func formValue(form map[string][]string, key string) string {
	if v := form[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func (s *Server) renderImportChildren(w http.ResponseWriter, r *http.Request, status int, data childImportView, msg string) {
	base, ok := s.pageData(w, r, "导入儿童", "settings")
	if !ok {
		return
	}
	data.Base = base
	data.Error = msg
	w.Header().Set("Cache-Control", "no-store")
	_ = s.renderer.page(w, status, "import_children", data)
}

// handleChildImportPreview verifies the source account credentials for this
// request only, discards them immediately and shows the source children.
func (s *Server) handleChildImportPreview(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderSettingsError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	ip := clientIP(r)
	limitKey := "child-import:" + ip
	if !s.limiter.Allow(limitKey) {
		s.renderSettingsError(w, r, http.StatusTooManyRequests, "试了太多次，请稍后再试。")
		return
	}
	sourceUsername := strings.TrimSpace(r.PostForm.Get("source_username"))
	sourcePassword := r.PostForm.Get("source_password")
	if sourceUsername == "" || sourcePassword == "" {
		s.renderSettingsError(w, r, http.StatusOK, "请输入来源账号的用户名和密码。")
		return
	}
	sourceUser, err := s.store.UserByUsername(r.Context(), sourceUsername)
	if err != nil || !auth.CheckPassword(sourceUser.PasswordHash, sourcePassword) {
		s.limiter.Fail(limitKey)
		s.renderSettingsError(w, r, http.StatusOK, "来源账号的用户名或密码不对。")
		return
	}
	s.limiter.Reset(limitKey)

	targetUser := currentUser(r)
	if sourceUser.ID == targetUser.ID {
		s.renderSettingsError(w, r, http.StatusOK, store.ErrImportSameAccount.Error())
		return
	}
	previews, err := s.store.PreviewChildImport(r.Context(), targetUser.ID, sourceUser.ID)
	if err != nil {
		var ve *store.ChildImportError
		if errors.As(err, &ve) {
			s.renderSettingsError(w, r, http.StatusOK, ve.Message)
			return
		}
		s.fail(w, r, err)
		return
	}
	raw, _, err := auth.NewToken()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.storeChildImportSession(raw, childImportSession{
		targetUserID: targetUser.ID,
		sourceUserID: sourceUser.ID,
		expiresAt:    s.now().UTC().Add(childImportTTL),
	})
	data := childImportView{
		TargetUsername: targetUser.Username,
		SourceUsername: sourceUser.Username,
		Token:          raw,
		Items:          importItems(previews, false, nil),
	}
	s.renderImportChildren(w, r, http.StatusOK, data, "")
}

// handleChildImportConfirm imports the chosen source children in one
// transaction and reports the result back on the settings page.
func (s *Server) handleChildImportConfirm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderSettingsError(w, r, http.StatusBadRequest, "表单格式不对。")
		return
	}
	token := strings.TrimSpace(r.PostForm.Get("token"))
	sess, ok := s.childImportSession(token)
	if !ok || sess.targetUserID != currentUser(r).ID {
		s.renderSettingsError(w, r, http.StatusOK, "导入授权已过期，请重新输入来源账号的用户名和密码。")
		return
	}
	sourceUser, err := s.store.UserByID(r.Context(), sess.sourceUserID)
	if err != nil {
		s.deleteChildImportSession(token)
		s.renderSettingsError(w, r, http.StatusOK, "来源账号不存在。")
		return
	}
	previews, err := s.store.PreviewChildImport(r.Context(), sess.targetUserID, sess.sourceUserID)
	if err != nil {
		s.fail(w, r, err)
		return
	}

	selections := make([]store.ChildImportSelection, 0, len(previews))
	for _, p := range previews {
		id := strconv.FormatInt(p.Child.ID, 10)
		if len(r.PostForm["source_"+id]) == 0 {
			continue
		}
		selections = append(selections, store.ChildImportSelection{
			SourceChildID: p.Child.ID,
			Mode:          strings.TrimSpace(r.PostForm.Get("mode_" + id)),
			NewName:       strings.TrimSpace(r.PostForm.Get("name_" + id)),
		})
	}
	renderError := func(msg string) {
		data := childImportView{
			TargetUsername: currentUser(r).Username,
			SourceUsername: sourceUser.Username,
			Token:          token,
			Items:          importItems(previews, true, r.PostForm),
		}
		s.renderImportChildren(w, r, http.StatusOK, data, msg)
	}
	if len(selections) == 0 {
		renderError(store.ErrImportNoChildren.Error())
		return
	}

	stats, err := s.store.ImportChildren(r.Context(), sess.targetUserID, sess.sourceUserID, selections)
	if err != nil {
		var ve *store.ChildImportError
		if errors.As(err, &ve) {
			renderError(ve.Message)
			return
		}
		slog.Error("child import failed", "target_user_id", sess.targetUserID, "err", err)
		renderError("导入失败，请稍后重试。")
		return
	}
	s.deleteChildImportSession(token)
	setFlash(w, childImportSummary(stats))
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// childImportSummary turns import stats into the settings flash message.
func childImportSummary(stats store.ChildImportStats) string {
	var parts []string
	if stats.ChildrenCreated > 0 {
		parts = append(parts, "新建 "+strconv.Itoa(stats.ChildrenCreated)+" 个儿童")
	}
	if stats.ChildrenMerged > 0 {
		parts = append(parts, "合并 "+strconv.Itoa(stats.ChildrenMerged)+" 个儿童")
	}
	if stats.Notebooks > 0 {
		parts = append(parts, strconv.Itoa(stats.Notebooks)+" 个生词本")
	}
	if stats.Words > 0 {
		parts = append(parts, "处理 "+strconv.Itoa(stats.Words)+" 个单词")
	}
	if stats.Groups > 0 {
		parts = append(parts, strconv.Itoa(stats.Groups)+" 个分组")
	}
	if stats.Logs > 0 {
		parts = append(parts, strconv.Itoa(stats.Logs)+" 条回忆记录")
	}
	if stats.Reports > 0 {
		parts = append(parts, strconv.Itoa(stats.Reports)+" 份报告")
	}
	if len(parts) == 0 {
		return "导入完成，没有需要变更的内容。"
	}
	return "导入完成：" + strings.Join(parts, "，") + "。"
}
