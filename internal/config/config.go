// Package config reads runtime settings from the environment.
package config

import (
	"fmt"
	"os"
	"strconv"
)

type Config struct {
	Addr          string
	DatabaseURL   string
	StaticDir     string // built frontend; empty disables static serving
	SecureCookies bool
	IPHashSalt    string

	AnthropicKey   string
	AnthropicModel string
	LLMURL         string // OpenAI-compatible /chat/completions endpoint
	LLMKey         string
	LLMModel       string
	LLMFreeKey     string // key of a project without billing; same endpoint. Empty: no free account
	LLMFreeModel   string
	EmbedURL       string // OpenAI-compatible /v1/embeddings endpoint
	EmbedKey       string
	EmbedModel     string
	EmbedMinSim    float64 // similarity that counts as evidence; depends on the model

	TrustedProxy       string // CIDRs of the reverse proxy, comma separated
	RetentionDays      int    // chat logs and page views older than this are deleted
	SurveyEnabled      bool   // the visitor questionnaire and its reports; off until the project needs it
	EvalEnabled        bool   // the AI research tools (question sets, runs, scores); off like the survey
	ChatPerMinute      int    // per client
	ChatDailyCap       int    // global LLM calls per day, cost control
	ChatPerClientDaily int    // LLM answers per visitor per day

	BootstrapAdminEmail    string
	BootstrapAdminPassword string
}

func Load() (Config, error) {
	c := Config{
		Addr:                   listenAddr(),
		DatabaseURL:            os.Getenv("DATABASE_URL"),
		StaticDir:              os.Getenv("STATIC_DIR"),
		SecureCookies:          env("SECURE_COOKIES", "true") == "true",
		IPHashSalt:             os.Getenv("IP_HASH_SALT"),
		AnthropicKey:           os.Getenv("ANTHROPIC_API_KEY"),
		AnthropicModel:         env("ANTHROPIC_MODEL", "claude-sonnet-5-5"),
		LLMURL:                 env("LLM_URL", "https://api.groq.com/openai/v1/chat/completions"),
		LLMKey:                 os.Getenv("LLM_KEY"),
		LLMModel:               env("LLM_MODEL", "openai/gpt-oss-120b"),
		LLMFreeKey:             os.Getenv("LLM_FREE_KEY"),
		LLMFreeModel:           env("LLM_FREE_MODEL", "gemini-3.5-flash-lite"),
		EmbedURL:               os.Getenv("EMBED_URL"),
		EmbedKey:               os.Getenv("EMBED_API_KEY"),
		EmbedModel:             env("EMBED_MODEL", "text-embedding-3-small"),
		EmbedMinSim:            envFloat("EMBED_MIN_SIM", 0.30),
		TrustedProxy:           os.Getenv("TRUSTED_PROXY"),
		RetentionDays:          envInt("RETENTION_DAYS", 180),
		SurveyEnabled:          env("SURVEY_ENABLED", "false") == "true",
		EvalEnabled:            env("EVAL_ENABLED", "false") == "true",
		ChatPerMinute:          envInt("CHAT_PER_MINUTE", 10),
		ChatDailyCap:           envInt("CHAT_DAILY_CAP", 2000),
		ChatPerClientDaily:     envInt("CHAT_PER_CLIENT_DAILY", 30),
		BootstrapAdminEmail:    os.Getenv("BOOTSTRAP_ADMIN_EMAIL"),
		BootstrapAdminPassword: os.Getenv("BOOTSTRAP_ADMIN_PASSWORD"),
	}
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is required")
	}
	if len(c.IPHashSalt) < 16 {
		return c, fmt.Errorf("IP_HASH_SALT must be at least 16 characters")
	}
	return c, nil
}

// listenAddr honours ADDR, then PORT (set by hosts such as Railway), then :8080.
func listenAddr() string {
	if a := os.Getenv("ADDR"); a != "" {
		return a
	}
	if p := os.Getenv("PORT"); p != "" {
		return ":" + p
	}
	return ":8080"
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil && v > 0 {
		return v
	}
	return def
}
