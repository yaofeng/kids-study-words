// Command server runs the 少儿背单词 web application.
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	studywords "github.com/yaofeng/kids-study-words"
	"github.com/yaofeng/kids-study-words/internal/agentruntime"
	"github.com/yaofeng/kids-study-words/internal/ai"
	"github.com/yaofeng/kids-study-words/internal/auth"
	"github.com/yaofeng/kids-study-words/internal/chat"
	"github.com/yaofeng/kids-study-words/internal/config"
	"github.com/yaofeng/kids-study-words/internal/dict"
	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/report/adkloop"
	"github.com/yaofeng/kids-study-words/internal/store"
	"github.com/yaofeng/kids-study-words/internal/summary"
	"github.com/yaofeng/kids-study-words/internal/toolregistry"
	"github.com/yaofeng/kids-study-words/internal/web"
	"golang.org/x/term"
)

// version comes from the .version file embedded at build time.
var version = studywords.Version

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "version":
			fmt.Println(version)
			return nil
		case "healthcheck":
			return healthcheck()
		case "reset-password":
			return resetPassword(args[1:])
		default:
			return fmt.Errorf("unknown command %q", args[0])
		}
	}
	return serve()
}

func healthcheck() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + cfg.Port + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: unexpected status %d", resp.StatusCode)
	}
	return nil
}

func resetPassword(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: study-words reset-password <username>")
	}
	username := strings.TrimSpace(args[0])
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(cfg.DataDir, "study.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	user, err := st.UserByUsername(ctx, username)
	if err != nil {
		return fmt.Errorf("user %q: %w", username, err)
	}

	pw, err := readPassword("新密码（至少 6 位）: ")
	if err != nil {
		return err
	}
	if !auth.ValidPassword(pw) {
		return errors.New("密码长度需为 6–72 字节")
	}
	confirm, err := readPassword("再次输入新密码: ")
	if err != nil {
		return err
	}
	if pw != confirm {
		return errors.New("两次输入的密码不一致")
	}

	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	if err := st.UpdatePassword(ctx, user.ID, hash); err != nil {
		return err
	}
	if err := st.DeleteSessionsForUser(ctx, user.ID); err != nil {
		return err
	}
	fmt.Println("密码已更新，所有已登录会话已失效。")
	return nil
}

// readPassword reads one line without echo when stdin is a terminal.
func readPassword(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(b), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	fmt.Fprintln(os.Stderr)
	return strings.TrimRight(line, "\r\n"), nil
}

// Report agent defaults. The run timeout is configurable through
// REPORT_AGENT_TIMEOUT; a run is considered stale after max(15m, timeout+5m).
const (
	minReportRunStaleAfter   = 15 * time.Minute
	reportRunStaleAfterSlack = 5 * time.Minute
)

// newReportAgent builds the Coordinator shared by the report page and the
// nightly scheduler. It returns nil unless AI is fully configured; constructing
// the ADK loop never contacts the provider.
func newReportAgent(cfg config.Config, st *store.Store, now func() time.Time) (web.ReportRunner, error) {
	if cfg.AIBaseURL == "" || cfg.AIAPIKey == "" || cfg.AIModel == "" {
		return nil, nil
	}
	loop, err := adkloop.New(adkloop.Config{
		BaseURL:     cfg.AIBaseURL,
		APIKey:      cfg.AIAPIKey,
		Model:       cfg.AIModel,
		Location:    cfg.Location,
		MaxLLMCalls: cfg.ReportAgentMaxLLMCalls,
	})
	if err != nil {
		return nil, err
	}
	timeout := cfg.ReportAgentTimeout
	staleAfter := minReportRunStaleAfter
	if candidate := timeout + reportRunStaleAfterSlack; candidate > staleAfter {
		staleAfter = candidate
	}
	return report.NewCoordinator(st, loop, cfg.Location, now, report.CoordinatorOptions{
		Model:         cfg.AIModel,
		Timeout:       timeout,
		RunStaleAfter: staleAfter,
	}), nil
}

// newToolRegistry builds the single tool registry shared by MCP and chat.
func newToolRegistry(cfg config.Config, st *store.Store, d toolregistry.Dictionary, now func() time.Time) *toolregistry.Set {
	return toolregistry.New(toolregistry.Config{
		Store: st, Dict: d, Location: cfg.Location, Now: now,
	})
}

// newChatService builds the chat assistant service. It always returns a
// non-nil service: without complete AI configuration history remains readable
// and deletable while sending is disabled.
func newChatService(cfg config.Config, st *store.Store, d toolregistry.Dictionary,
	tools *toolregistry.Set, now func() time.Time) (*chat.Service, error) {
	opts := chat.Options{
		Store: st, Tools: tools, Location: cfg.Location, Now: now, Model: cfg.AIModel,
		ProposalTTL: 10 * time.Minute,
	}
	if cfg.AIBaseURL == "" || cfg.AIAPIKey == "" || cfg.AIModel == "" {
		return chat.New(opts), nil
	}
	engine, err := agentruntime.New(agentruntime.Config{
		BaseURL:     cfg.AIBaseURL,
		APIKey:      cfg.AIAPIKey,
		Model:       cfg.AIModel,
		MaxLLMCalls: cfg.ChatAgentMaxLLMCalls,
		AppName:     "kids-study-words",
	})
	if err != nil {
		return nil, err
	}
	classifier := chat.NewClassifier(ai.New(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, 15*time.Second))
	timeout := cfg.ChatAgentTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	staleAfter := 15 * time.Minute
	if candidate := timeout + 5*time.Minute; candidate > staleAfter {
		staleAfter = candidate
	}
	opts.Agent = engine
	opts.Topics = classifier
	opts.Timeout = timeout
	opts.RunStaleAfter = staleAfter
	opts.MaxModelCalls = cfg.ChatAgentMaxLLMCalls
	return chat.New(opts), nil
}

// recoverInterruptedRuns fails runs left running by a previous process. Errors
// are logged and never block startup.
func recoverInterruptedRuns(ctx context.Context, st *store.Store, now time.Time) {
	if n, err := st.MarkInterruptedReportRuns(ctx); err != nil {
		slog.Error("report runs: mark interrupted at startup", "err", err)
	} else if n > 0 {
		slog.Info("report runs: marked interrupted at startup", "count", n)
	}
	if n, err := st.MarkInterruptedChatRuns(ctx, now); err != nil {
		slog.Error("chat runs: mark interrupted at startup", "err", err)
	} else if n > 0 {
		slog.Info("chat runs: marked interrupted at startup", "count", n)
	}
}

// buildWebOptions keeps the serve-time options in one testable place so the
// report agent, round summary, chat service and shared tools cannot be dropped
// from the web wiring.
func buildWebOptions(cfg config.Config, st *store.Store, d web.Dictionary, version string,
	exampleAI web.ExampleAI, reportAgent web.ReportRunner, roundSummary web.RoundSummaryRunner,
	chatService *chat.Service, tools *toolregistry.Set) web.Options {
	return web.Options{
		Store:        st,
		Dict:         d,
		AI:           exampleAI,
		ReportAgent:  reportAgent,
		RoundSummary: roundSummary,
		Location:     cfg.Location,
		Version:      version,
		CookieSecure: cfg.CookieSecure,
		Chat:         chatService,
		Tools:        tools,
	}
}

func serve() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbPath := filepath.Join(cfg.DataDir, "study.db")
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		return fmt.Errorf("打开数据库 %s 失败（检查数据目录是否可写）: %w", dbPath, err)
	}
	defer st.Close()

	// Runs left 'running' by a previous process can never finish. Fail them
	// before the scheduler or the web server can attach to them; cleanup
	// failures are logged but must not keep the server down.
	recoverInterruptedRuns(ctx, st, time.Now())

	d, err := dict.Open(cfg.DictPath)
	if err != nil {
		return fmt.Errorf("dict.db not found at %s; run \"make dict\" or use the Docker image: %w", cfg.DictPath, err)
	}
	defer d.Close()

	var aiClient *ai.Client
	var exampleAI web.ExampleAI
	if client := ai.New(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, 15*time.Second); client.Enabled() {
		aiClient = client
		exampleAI = client
	}

	// Round summaries reuse the same AI client and stay entirely hidden when
	// no provider is configured.
	var roundSummary web.RoundSummaryRunner
	if aiClient != nil {
		roundSummary = summary.NewService(st, aiClient, summary.Options{Now: time.Now})
	}

	// The nightly scheduler and the page's run API share one Coordinator, so
	// both use the same run lifecycle.
	reportAgent, err := newReportAgent(cfg, st, time.Now)
	if err != nil {
		return fmt.Errorf("报告 Agent 初始化失败: %w", err)
	}
	if reportAgent != nil {
		go report.NewScheduler(st, reportAgent, cfg.Location, true, time.Now).Run(ctx)
	}

	tools := newToolRegistry(cfg, st, d, time.Now)
	chatService, err := newChatService(cfg, st, d, tools, time.Now)
	if err != nil {
		return fmt.Errorf("AI 助理初始化失败: %w", err)
	}

	app, err := web.New(buildWebOptions(cfg, st, d, version, exampleAI, reportAgent, roundSummary, chatService, tools))
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
