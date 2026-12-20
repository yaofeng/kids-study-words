package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/yaofeng/kids-study-words/internal/ai"
	"github.com/yaofeng/kids-study-words/internal/auth"
	"github.com/yaofeng/kids-study-words/internal/chat"
	"github.com/yaofeng/kids-study-words/internal/mcpserver"
	"github.com/yaofeng/kids-study-words/internal/recall"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/toolregistry"
	assets "github.com/yaofeng/kids-study-words/web"
)

// ExampleAI generates extra example sentences for a word.
type ExampleAI interface {
	Enabled() bool
	Model() string
	Host() string
	Examples(ctx context.Context, word, translation string, forms []string) ([]ai.Example, error)
}

// RoundSummaryRunner generates and caches the AI summary of one recall round.
type RoundSummaryRunner interface {
	Enabled() bool
	Generate(ctx context.Context, userID, notebookID int64, roundID string) (store.RecallSummary, error)
}

// Options configures a Server.
type Options struct {
	Store        *store.Store
	Dict         Dictionary
	AI           ExampleAI
	ReportAgent  ReportRunner
	RoundSummary RoundSummaryRunner
	Location     *time.Location
	Version      string
	CookieSecure bool
	Now          func() time.Time
	Tools        *toolregistry.Set
	Chat         *chat.Service
}

// Server owns routing, rendering, and authentication state.
type Server struct {
	store        *store.Store
	dict         Dictionary
	ai           ExampleAI
	reportAgent  ReportRunner
	roundSummary RoundSummaryRunner
	loc          *time.Location
	version      string
	cookieSecure bool
	now          func() time.Time
	limiter      *auth.LoginLimiter
	recall       *recall.Manager
	assetVersion string
	renderer     *renderer
	mcp          http.Handler
	chat         *chat.Service
	handler      http.Handler

	// heartbeatInterval is the stream heartbeat period; tests may shorten it.
	heartbeatInterval time.Duration

	// importMu guards the short-lived cross-account child import authorizations.
	importMu       sync.Mutex
	importSessions map[string]childImportSession
}

// New builds a Server and its middleware chain.
func New(opts Options) (*Server, error) {
	if opts.Store == nil {
		return nil, errors.New("web: Options.Store is required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Location == nil {
		opts.Location = time.Local
	}
	if opts.Version == "" {
		opts.Version = "dev"
	}

	staticFS, err := fs.Sub(assets.Static, "static")
	if err != nil {
		return nil, fmt.Errorf("static assets: %w", err)
	}
	tmplFS, err := fs.Sub(assets.Templates, "templates")
	if err != nil {
		return nil, fmt.Errorf("templates: %w", err)
	}

	s := &Server{
		store:             opts.Store,
		dict:              opts.Dict,
		ai:                opts.AI,
		reportAgent:       opts.ReportAgent,
		roundSummary:      opts.RoundSummary,
		loc:               opts.Location,
		version:           opts.Version,
		cookieSecure:      opts.CookieSecure,
		now:               opts.Now,
		limiter:           auth.NewLoginLimiter(5, time.Minute, opts.Now),
		recall:            recall.NewManager(),
		assetVersion:      staticVersion(staticFS),
		heartbeatInterval: 15 * time.Second,
		chat:              opts.Chat,
		importSessions:    make(map[string]childImportSession),
	}
	s.renderer = newRenderer(tmplFS, s.templateFuncs())
	if s.chat != nil {
		s.chat.AttachRecall(s.recall)
	}
	tools := opts.Tools
	if tools == nil {
		tools = toolregistry.New(toolregistry.Config{
			Store: opts.Store, Dict: opts.Dict, Location: opts.Location, Now: opts.Now,
		})
	}
	s.mcp = mcpserver.NewHandler(mcpserver.Config{
		Store:    opts.Store,
		Dict:     opts.Dict,
		Location: opts.Location,
		Version:  opts.Version,
		Now:      opts.Now,
		Tools:    tools,
	})

	mux := s.routes(staticFS)
	var h http.Handler = mux
	h = s.csrfMiddleware(h)
	h = s.childGateMiddleware(h)
	h = s.sessionMiddleware(h)
	h = s.setupGateMiddleware(h)
	h = loggingMiddleware(h)
	h = securityHeaders(h)
	h = recoverMiddleware(h)
	s.handler = h
	return s, nil
}

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler { return s.handler }

// staticVersion fingerprints the cacheable front-end assets so a new binary
// invalidates browsers' cached HTML/CSS/JS together.
func staticVersion(fsys fs.FS) string {
	h := sha256.New()
	for _, name := range []string{"app.css", "app.js", "htmx.min.js", "markdown.js", "chat.js"} {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			slog.Warn("fingerprint static asset", "file", name, "err", err)
			continue
		}
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func (s *Server) templateFuncs() template.FuncMap {
	return template.FuncMap{
		"Stars":      Stars,
		"StarLabel":  StarLabel,
		"FormatTime": s.FormatTime,
		"FormatDate": s.FormatDate,
		"Weekday":    s.Weekday,
		"FirstLine":  firstLine,
		"Lines":      Lines,
		"Tags":       Tags,
	}
}

func (s *Server) routes(staticFS fs.FS) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", s.handleRoot)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /setup", s.handleSetupPage)
	mux.HandleFunc("POST /setup", s.handleSetupPost)
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLoginPost)
	mux.HandleFunc("GET /register", s.handleRegisterPage)
	mux.HandleFunc("POST /register", s.handleRegisterPost)
	mux.HandleFunc("POST /logout", s.handleLogout)

	mux.HandleFunc("GET /children/select", s.handleSelectChildPage)
	mux.HandleFunc("POST /children/select", s.handleSelectChildPost)
	mux.HandleFunc("POST /children/switch", s.handleSwitchChild)

	mux.HandleFunc("GET /notebooks", s.handleNotebooksPage)
	mux.HandleFunc("POST /notebooks", s.handleCreateNotebook)
	mux.HandleFunc("POST /notebooks/{id}/rename", s.handleRenameNotebook)
	mux.HandleFunc("POST /notebooks/{id}/default", s.handleSetDefaultNotebook)
	mux.HandleFunc("POST /notebooks/{id}/delete", s.handleDeleteNotebook)
	mux.HandleFunc("POST /notebooks/{id}/groups", s.handleCreateGroup)
	mux.HandleFunc("GET /notebooks/{id}/groups/{groupID}", s.handleGroupPage)
	mux.HandleFunc("GET /notebooks/{id}/groups/{groupID}/edit", s.handleGroupEditPage)
	mux.HandleFunc("POST /notebooks/{id}/groups/{groupID}/rename", s.handleRenameGroup)
	mux.HandleFunc("POST /notebooks/{id}/groups/{groupID}/delete", s.handleDeleteGroup)
	mux.HandleFunc("POST /notebooks/{id}/groups/{groupID}/words", s.handleSaveGroupWords)
	mux.HandleFunc("GET /notebooks/{id}", s.handleNotebookDetail)
	mux.HandleFunc("GET /notebooks/{id}/words/{wordID}/edit", s.handleWordEditPage)
	mux.HandleFunc("POST /notebooks/{id}/words/{wordID}/edit", s.handleWordEditPost)
	mux.HandleFunc("POST /notebooks/{id}/words/{wordID}/delete", s.handleWordDelete)

	mux.HandleFunc("GET /lookup", s.handleLookupPage)
	mux.HandleFunc("GET /lookup/results", s.handleLookupResults)
	mux.HandleFunc("GET /lookup/examples", s.handleLookupExamples)
	mux.HandleFunc("POST /words", s.handleAddWord)

	mux.HandleFunc("GET /recall", s.handleRecallRedirect)
	mux.HandleFunc("GET /recall/{id}/start", s.handleRecallStartPage)
	mux.HandleFunc("POST /recall/{id}/start", s.handleRecallStartPost)
	mux.HandleFunc("GET /recall/{id}", s.handleRecallPage)
	mux.HandleFunc("POST /recall/{id}/answer", s.handleRecallAnswer)
	mux.HandleFunc("POST /recall/{id}/reveal", s.handleRecallReveal)
	mux.HandleFunc("POST /recall/{id}/next", s.handleRecallNext)
	mux.HandleFunc("POST /recall/{id}/end", s.handleRecallEnd)
	mux.HandleFunc("GET /recall/{id}/summary", s.handleRecallSummary)
	mux.HandleFunc("GET /recall/{id}/summary/ai", s.handleRecallSummaryAI)
	mux.HandleFunc("POST /recall/{id}/summary/ai", s.handleRecallSummaryAI)
	mux.HandleFunc("GET /recall/{id}/restart", s.handleRecallRestart)

	mux.HandleFunc("GET /records", s.handleRecords)

	mux.HandleFunc("GET /api/chat/sessions", s.handleChatSessions)
	mux.HandleFunc("POST /api/chat/messages", s.handleChatSend)
	mux.HandleFunc("GET /api/chat/sessions/{session_id}", s.handleChatSession)
	mux.HandleFunc("GET /api/chat/sessions/{session_id}/messages", s.handleChatSessionMessages)
	mux.HandleFunc("POST /api/chat/sessions/{session_id}/rename", s.handleChatSessionRename)
	mux.HandleFunc("POST /api/chat/sessions/{session_id}/delete", s.handleChatSessionDelete)
	mux.HandleFunc("POST /api/chat/sessions/{session_id}/runs/{run_id}/retry", s.handleChatRetry)
	mux.HandleFunc("GET /api/chat/sessions/{session_id}/runs/{run_id}/events", s.handleChatEvents)
	mux.HandleFunc("POST /api/chat/sessions/{session_id}/runs/{run_id}/cancel", s.handleChatCancel)
	mux.HandleFunc("POST /api/chat/proposals/{proposal_id}/confirm", s.handleChatProposalConfirm)
	mux.HandleFunc("POST /api/chat/proposals/{proposal_id}/cancel", s.handleChatProposalCancel)

	mux.HandleFunc("GET /reports", s.handleReportsList)
	mux.HandleFunc("GET /reports/{date}", s.handleReportDetail)
	mux.HandleFunc("POST /reports/{date}/runs", s.handleReportRunStart)
	mux.HandleFunc("GET /reports/{date}/runs/{run_id}/events", s.handleReportRunEvents)
	mux.HandleFunc("POST /reports/{date}/runs/{run_id}/cancel", s.handleReportRunCancel)

	mux.HandleFunc("GET /settings", s.handleSettingsPage)
	mux.HandleFunc("POST /settings/children", s.handleCreateChild)
	mux.HandleFunc("POST /settings/children/{id}/rename", s.handleRenameChild)
	mux.HandleFunc("POST /settings/children/{id}/delete", s.handleDeleteChild)
	mux.HandleFunc("POST /settings/children/import", s.handleChildImportPreview)
	mux.HandleFunc("POST /settings/children/import/confirm", s.handleChildImportConfirm)
	mux.HandleFunc("POST /settings/password", s.handleChangePassword)
	mux.HandleFunc("POST /settings/mcp-token/generate", s.handleGenerateMCPToken)
	mux.HandleFunc("POST /settings/mcp-token/revoke", s.handleRevokeMCPToken)
	mux.HandleFunc("GET /export", s.handleExport)
	mux.HandleFunc("POST /import", s.handleImport)

	static := http.StripPrefix("/static/", http.FileServerFS(staticFS))
	mux.Handle("GET /static/", cacheControl(static, "max-age=3600"))

	// Registered per method because a method-less "/mcp" pattern conflicts
	// with the "GET /" catch-all in Go's ServeMux. The SDK answers the
	// non-POST verbs itself (405 in stateless mode).
	mux.Handle("POST /mcp", s.mcp)
	mux.Handle("GET /mcp", s.mcp)
	mux.Handle("DELETE /mcp", s.mcp)

	mux.HandleFunc("GET /", s.handleNotFound)
	return mux
}

// cacheControl adds a Cache-Control header to successful static responses.
func cacheControl(next http.Handler, value string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", value)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/lookup", http.StatusSeeOther)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		slog.Error("health check failed", "err", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	HealthHandler(w, r)
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.renderError(w, r, http.StatusNotFound, "页面不存在，检查一下网址吧。")
}

// pageData fills Base and reports failure through the error page.
func (s *Server) pageData(w http.ResponseWriter, r *http.Request, title, active string) (Base, bool) {
	data, err := s.baseData(w, r)
	if err != nil {
		s.fail(w, r, err)
		return Base{}, false
	}
	data.Title = title
	data.Active = active
	return data, true
}

// baseData assembles the data every page template needs.
func (s *Server) baseData(w http.ResponseWriter, r *http.Request) (Base, error) {
	data := Base{
		User:          currentUser(r),
		CSRF:          csrfFrom(r),
		Flash:         popFlash(w, r),
		Version:       s.version,
		AssetVersion:  s.assetVersion,
		ChatAIEnabled: s.chatAIEnabled(),
		CurrentPath:   r.URL.RequestURI(),
	}
	if data.User.ID == 0 {
		return data, nil
	}
	children, err := s.store.ListChildren(r.Context(), data.User.ID)
	if err != nil {
		return Base{}, err
	}
	data.Children = children
	if child := currentChild(r); child.ID != 0 {
		copied := child
		data.ActiveChild = &copied
	} else {
		return data, nil
	}
	notebooks, err := s.store.ListNotebooks(r.Context(), data.User.ID)
	if err != nil {
		return Base{}, err
	}
	data.Notebooks = notebooks
	for i := range notebooks {
		if notebooks[i].IsDefault {
			data.DefaultNotebook = &notebooks[i]
		}
	}
	return data, nil
}
