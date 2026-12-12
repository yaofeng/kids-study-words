// Package config loads runtime configuration from environment variables.
package config

import (
	"fmt"
	"strconv"
	"time"
)

// Config holds every runtime setting the server needs.
type Config struct {
	Port         string
	DataDir      string
	DictPath     string
	Location     *time.Location
	CookieSecure bool
	AIBaseURL    string
	AIAPIKey     string
	AIModel      string

	// AI timeouts. Non-streaming requests are bounded by AIRequestTimeout.
	// Streaming requests are bounded by AIStreamTotalTimeout, with
	// AIStreamHeaderTimeout for the response headers and AIStreamIdleTimeout
	// for the gap between chunks.
	AIRequestTimeout      time.Duration
	AIStreamHeaderTimeout time.Duration
	AIStreamIdleTimeout   time.Duration
	AIStreamTotalTimeout  time.Duration
}

// Default AI timeouts. They are generous because a report is a long JSON
// document; slow or reasoning models may need AI_STREAM_TOTAL_TIMEOUT raised.
const (
	defaultAIRequestTimeout      = 90 * time.Second
	defaultAIStreamHeaderTimeout = 120 * time.Second
	defaultAIStreamIdleTimeout   = 120 * time.Second
	defaultAIStreamTotalTimeout  = 10 * time.Minute
)

// Load reads configuration through getenv, applying defaults. An invalid TZ,
// COOKIE_SECURE or AI timeout value is a startup error rather than a silent
// fallback.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		Port:      valueOr(getenv, "PORT", "8080"),
		DataDir:   valueOr(getenv, "DATA_DIR", "./data"),
		DictPath:  valueOr(getenv, "DICT_PATH", "./data/dict.db"),
		AIBaseURL: getenv("AI_BASE_URL"),
		AIAPIKey:  getenv("AI_API_KEY"),
		AIModel:   getenv("AI_MODEL"),
	}

	var err error
	if cfg.AIRequestTimeout, err = durationOr(getenv, "AI_REQUEST_TIMEOUT", defaultAIRequestTimeout); err != nil {
		return Config{}, err
	}
	if cfg.AIStreamHeaderTimeout, err = durationOr(getenv, "AI_STREAM_HEADER_TIMEOUT", defaultAIStreamHeaderTimeout); err != nil {
		return Config{}, err
	}
	if cfg.AIStreamIdleTimeout, err = durationOr(getenv, "AI_STREAM_IDLE_TIMEOUT", defaultAIStreamIdleTimeout); err != nil {
		return Config{}, err
	}
	if cfg.AIStreamTotalTimeout, err = durationOr(getenv, "AI_STREAM_TOTAL_TIMEOUT", defaultAIStreamTotalTimeout); err != nil {
		return Config{}, err
	}

	tz := valueOr(getenv, "TZ", "Asia/Shanghai")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return Config{}, fmt.Errorf("invalid TZ: %w", err)
	}
	cfg.Location = loc

	if raw := getenv("COOKIE_SECURE"); raw != "" {
		secure, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid COOKIE_SECURE: %w", err)
		}
		cfg.CookieSecure = secure
	}

	return cfg, nil
}

func valueOr(getenv func(string) string, key, fallback string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return fallback
}

// durationOr parses a positive Go duration, falling back when unset.
func durationOr(getenv func(string) string, key string, fallback time.Duration) (time.Duration, error) {
	raw := getenv(key)
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid %s: %q", key, raw)
	}
	return d, nil
}
