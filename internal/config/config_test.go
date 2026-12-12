package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "8080" || cfg.DataDir != "./data" || cfg.DictPath != "./data/dict.db" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.Location.String() != "Asia/Shanghai" {
		t.Fatalf("tz = %s", cfg.Location)
	}
	if cfg.CookieSecure {
		t.Fatal("cookie secure should default false")
	}
	if cfg.AIBaseURL != "" || cfg.AIAPIKey != "" || cfg.AIModel != "" {
		t.Fatalf("ai should default empty: %+v", cfg)
	}
}

func TestLoadRejectsBadTimezone(t *testing.T) {
	if _, err := Load(func(k string) string {
		if k == "TZ" {
			return "Mars/Base"
		}
		return ""
	}); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoadReadsEnv(t *testing.T) {
	env := map[string]string{
		"PORT":          "9090",
		"DATA_DIR":      "/data",
		"DICT_PATH":     "/app/dict.db",
		"TZ":            "UTC",
		"COOKIE_SECURE": "true",
		"AI_BASE_URL":   "https://api.example.com/v1",
		"AI_API_KEY":    "secret",
		"AI_MODEL":      "model-x",
	}
	cfg, err := Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "9090" || cfg.DataDir != "/data" || cfg.DictPath != "/app/dict.db" {
		t.Fatalf("unexpected values: %+v", cfg)
	}
	if cfg.Location.String() != "UTC" || !cfg.CookieSecure {
		t.Fatalf("unexpected location/cookie: %+v", cfg)
	}
	if cfg.AIBaseURL != "https://api.example.com/v1" || cfg.AIAPIKey != "secret" || cfg.AIModel != "model-x" {
		t.Fatalf("unexpected ai: %+v", cfg)
	}
}

func TestLoadAITimeoutDefaults(t *testing.T) {
	cfg, err := Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AIRequestTimeout != 90*time.Second ||
		cfg.AIStreamHeaderTimeout != 120*time.Second ||
		cfg.AIStreamIdleTimeout != 120*time.Second ||
		cfg.AIStreamTotalTimeout != 10*time.Minute {
		t.Fatalf("unexpected AI timeout defaults: %+v", cfg)
	}
}

func TestLoadAITimeoutOverrides(t *testing.T) {
	env := map[string]string{
		"AI_REQUEST_TIMEOUT":       "2m",
		"AI_STREAM_HEADER_TIMEOUT": "10s",
		"AI_STREAM_IDLE_TIMEOUT":   "2m30s",
		"AI_STREAM_TOTAL_TIMEOUT":  "10m",
	}
	cfg, err := Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AIRequestTimeout != 2*time.Minute ||
		cfg.AIStreamHeaderTimeout != 10*time.Second ||
		cfg.AIStreamIdleTimeout != 150*time.Second ||
		cfg.AIStreamTotalTimeout != 10*time.Minute {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

func TestLoadRejectsBadAITimeout(t *testing.T) {
	for _, key := range []string{
		"AI_REQUEST_TIMEOUT", "AI_STREAM_HEADER_TIMEOUT",
		"AI_STREAM_IDLE_TIMEOUT", "AI_STREAM_TOTAL_TIMEOUT",
	} {
		if _, err := Load(func(k string) string {
			if k == key {
				return "soon"
			}
			return ""
		}); err == nil {
			t.Fatalf("%s: expected error", key)
		}
	}
}

func TestLoadReportAgentDefaults(t *testing.T) {
	cfg, err := Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ReportAgentMaxLLMCalls != 24 {
		t.Fatalf("ReportAgentMaxLLMCalls = %d, want 24", cfg.ReportAgentMaxLLMCalls)
	}
	if cfg.ReportAgentTimeout != 10*time.Minute {
		t.Fatalf("ReportAgentTimeout = %v, want 10m", cfg.ReportAgentTimeout)
	}
}

func TestLoadReportAgentOverrides(t *testing.T) {
	env := map[string]string{
		"REPORT_AGENT_MAX_LLM_CALLS": "48",
		"REPORT_AGENT_TIMEOUT":       "25m",
	}
	cfg, err := Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ReportAgentMaxLLMCalls != 48 {
		t.Fatalf("ReportAgentMaxLLMCalls = %d, want 48", cfg.ReportAgentMaxLLMCalls)
	}
	if cfg.ReportAgentTimeout != 25*time.Minute {
		t.Fatalf("ReportAgentTimeout = %v, want 25m", cfg.ReportAgentTimeout)
	}
}

func TestLoadRejectsBadReportAgentConfig(t *testing.T) {
	cases := map[string]map[string]string{
		"zero calls":        {"REPORT_AGENT_MAX_LLM_CALLS": "0"},
		"negative calls":    {"REPORT_AGENT_MAX_LLM_CALLS": "-3"},
		"non-integer calls": {"REPORT_AGENT_MAX_LLM_CALLS": "many"},
		"zero timeout":      {"REPORT_AGENT_TIMEOUT": "0s"},
		"bad timeout":       {"REPORT_AGENT_TIMEOUT": "soon"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(func(k string) string { return env[k] }); err == nil {
				t.Fatalf("expected error for %v", env)
			}
		})
	}
}

func TestLoadRejectsBadCookieSecure(t *testing.T) {
	if _, err := Load(func(k string) string {
		if k == "COOKIE_SECURE" {
			return "sometimes"
		}
		return ""
	}); err == nil {
		t.Fatal("expected error")
	}
}
