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

func TestChatAgentDefaultsAndValidation(t *testing.T) {
	cfg, err := Load(func(string) string { return "" })
	if err != nil || cfg.ChatAgentMaxLLMCalls != 100 || cfg.ChatAgentTimeout != 10*time.Minute {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	for _, env := range []map[string]string{
		{"CHAT_AGENT_MAX_LLM_CALLS": "0"},
		{"CHAT_AGENT_MAX_LLM_CALLS": "abc"},
		{"CHAT_AGENT_TIMEOUT": "-1s"},
		{"CHAT_AGENT_TIMEOUT": "soon"},
	} {
		if _, err := Load(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("expected error for %v", env)
		}
	}
}

func TestChatAgentOverrides(t *testing.T) {
	env := map[string]string{
		"CHAT_AGENT_MAX_LLM_CALLS": "150",
		"CHAT_AGENT_TIMEOUT":       "20m",
	}
	cfg, err := Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChatAgentMaxLLMCalls != 150 {
		t.Fatalf("ChatAgentMaxLLMCalls = %d, want 150", cfg.ChatAgentMaxLLMCalls)
	}
	if cfg.ChatAgentTimeout != 20*time.Minute {
		t.Fatalf("ChatAgentTimeout = %v, want 20m", cfg.ChatAgentTimeout)
	}
}
