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
	"github.com/yaofeng/kids-study-words/internal/ai"
	"github.com/yaofeng/kids-study-words/internal/auth"
	"github.com/yaofeng/kids-study-words/internal/config"
	"github.com/yaofeng/kids-study-words/internal/dict"
	"github.com/yaofeng/kids-study-words/internal/report"
	"github.com/yaofeng/kids-study-words/internal/report/adkloop"
	"github.com/yaofeng/kids-study-words/internal/store"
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

// newReportGenerator builds the generator shared by the nightly scheduler and
// the manual trigger. It returns nil unless AI is fully configured.
func newReportGenerator(cfg config.Config, st *store.Store, now func() time.Time) *report.Generator {
	// No whole-request http.Client.Timeout: a report stream is long, and the
	// generator bounds it with the streaming total/idle timeouts instead.
	client := ai.NewWithOptions(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, ai.ClientOptions{
		ResponseHeaderTimeout: cfg.AIStreamHeaderTimeout,
		IdleTimeout:           cfg.AIStreamIdleTimeout,
	})
	if !client.Enabled() {
		return nil
	}
	return report.NewGeneratorWithTimeouts(st, client, cfg.Location, now,
		cfg.AIRequestTimeout, cfg.AIStreamTotalTimeout)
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

// buildWebOptions keeps the serve-time options in one testable place so the
// report generator and agent cannot be dropped from the web wiring.
func buildWebOptions(cfg config.Config, st *store.Store, d web.Dictionary, version string,
	exampleAI web.ExampleAI, reportGen web.ReportGenerator, reportAgent web.ReportRunner) web.Options {
	return web.Options{
		Store:        st,
		Dict:         d,
		AI:           exampleAI,
		ReportGen:    reportGen,
		ReportAgent:  reportAgent,
		Location:     cfg.Location,
		Version:      version,
		CookieSecure: cfg.CookieSecure,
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

	// A run left 'running' by a previous process can never finish. Fail it
	// before the scheduler or the web server can attach to it; a cleanup
	// failure is logged but must not keep the server down.
	if n, err := st.MarkInterruptedReportRuns(ctx); err != nil {
		slog.Error("report runs: mark interrupted at startup", "err", err)
	} else if n > 0 {
		slog.Info("report runs: marked interrupted at startup", "count", n)
	}

	d, err := dict.Open(cfg.DictPath)
	if err != nil {
		return fmt.Errorf("dict.db not found at %s; run \"make dict\" or use the Docker image: %w", cfg.DictPath, err)
	}
	defer d.Close()

	var exampleAI web.ExampleAI
	if client := ai.New(cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, 15*time.Second); client.Enabled() {
		exampleAI = client
	}

	// The legacy generator still backs the list page's AI-enabled notice until
	// Task 14 removes it. The nightly scheduler now uses the same Coordinator
	// as the page's run API, so both share one run lifecycle.
	reportGen := newReportGenerator(cfg, st, time.Now)
	var reportGenIface web.ReportGenerator
	if reportGen != nil {
		reportGenIface = reportGen
	}
	reportAgent, err := newReportAgent(cfg, st, time.Now)
	if err != nil {
		return fmt.Errorf("报告 Agent 初始化失败: %w", err)
	}
	if reportAgent != nil {
		go report.NewScheduler(st, reportAgent, cfg.Location, true, time.Now).Run(ctx)
	}

	app, err := web.New(buildWebOptions(cfg, st, d, version, exampleAI, reportGenIface, reportAgent))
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
