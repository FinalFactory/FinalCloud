package ai

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	KindOllama       = "ollama"
	KindOpenAI       = "openai"
	KindClaude       = "claude"
	KindGemini       = "gemini"
	KindOpenRouter   = "openrouter"
	KindOpenAICompat = "openai_compat"
)

const secretScope = "core.ai"

var (
	ErrInvalid  = errors.New("invalid AI provider request")
	ErrNotFound = errors.New("AI provider not found")
	ErrUpstream = errors.New("AI provider unavailable or returned an error")
	modelNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/@-]{0,199}$`)
)

// Provider is a configured AI backend managed centrally in Core.
// Plaintext API keys are never exposed in this struct.
type Provider struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Kind         string    `json:"kind"`
	BaseURL      string    `json:"base_url"`
	DefaultModel string    `json:"default_model"`
	Enabled      bool      `json:"enabled"`
	HasAPIKey    bool      `json:"has_api_key"`
	IsLocal      bool      `json:"is_local"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// ProviderInput is the admin create/update payload for an AI provider.
type ProviderInput struct {
	Name         string  `json:"name"`
	Kind         string  `json:"kind"`
	BaseURL      string  `json:"base_url"`
	DefaultModel string  `json:"default_model"`
	Enabled      *bool   `json:"enabled,omitempty"`
	APIKey       *string `json:"api_key,omitempty"`
	ClearAPIKey  bool    `json:"clear_api_key,omitempty"`
}

type ModelInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Family        string `json:"family,omitempty"`
	ParameterSize string `json:"parameter_size,omitempty"`
	Size          int64  `json:"size,omitempty"`
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ChatRequest struct {
	ProviderID      string          `json:"provider_id"`
	Model           string          `json:"model,omitempty"`
	Messages        []ChatMessage   `json:"messages"`
	JSONMode        bool            `json:"json_mode,omitempty"`
	JSONSchema      json.RawMessage `json:"json_schema,omitempty"`
	JSONSchemaName  string          `json:"json_schema_name,omitempty"`
	DisableThinking bool            `json:"disable_thinking,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
}

type ChatResponse struct {
	Content      string `json:"content"`
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	ProviderKind string `json:"provider_kind"`
	Model        string `json:"model"`
	LatencyMS    int64  `json:"latency_ms"`
}

type TestResult struct {
	OK             bool        `json:"ok"`
	Message        string      `json:"message"`
	LatencyMS      int64       `json:"latency_ms"`
	Models         []ModelInfo `json:"models,omitempty"`
	ModelCount     int         `json:"model_count"`
	ModelInstalled *bool       `json:"model_installed,omitempty"`
}

type PullState struct {
	Active    bool      `json:"active"`
	Provider  string    `json:"provider_id,omitempty"`
	Model     string    `json:"model,omitempty"`
	Status    string    `json:"status,omitempty"`
	Completed int64     `json:"completed,omitempty"`
	Total     int64     `json:"total,omitempty"`
	Percent   int       `json:"percent,omitempty"`
	Done      bool      `json:"done,omitempty"`
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

func ValidKind(kind string) bool {
	switch kind {
	case KindOllama, KindOpenAI, KindClaude, KindGemini, KindOpenRouter, KindOpenAICompat:
		return true
	}
	return false
}

func DefaultBaseURL(kind string) string {
	switch kind {
	case KindOllama:
		return "http://host.docker.internal:11434"
	case KindOpenAI:
		return "https://api.openai.com/v1"
	case KindClaude:
		return "https://api.anthropic.com"
	case KindGemini:
		return "https://generativelanguage.googleapis.com"
	case KindOpenRouter:
		return "https://openrouter.ai/api/v1"
	default:
		return ""
	}
}

func DefaultModelForKind(kind string) string {
	switch kind {
	case KindOllama:
		return "qwen3.5:4b"
	case KindOpenAI:
		return "gpt-4o-mini"
	case KindClaude:
		return "claude-sonnet-4-6"
	case KindGemini:
		return "gemini-2.5-flash"
	case KindOpenRouter:
		return "openai/gpt-4o-mini"
	default:
		return ""
	}
}

func KindLabel(kind string) string {
	switch kind {
	case KindOllama:
		return "Ollama"
	case KindOpenAI:
		return "OpenAI"
	case KindClaude:
		return "Claude"
	case KindGemini:
		return "Gemini"
	case KindOpenRouter:
		return "OpenRouter"
	case KindOpenAICompat:
		return "OpenAI-Compatible"
	default:
		return kind
	}
}

func RequiresAPIKey(kind string) bool {
	switch kind {
	case KindOpenAI, KindClaude, KindGemini, KindOpenRouter:
		return true
	default:
		return false
	}
}

func ValidModel(model string) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}
	return modelNameRe.MatchString(model) && !strings.Contains(model, "..")
}

func ValidURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil &&
		u.Hostname() != "" &&
		u.User == nil &&
		u.RawQuery == "" &&
		u.Fragment == "" &&
		!u.ForceQuery &&
		(u.Scheme == "https" || u.Scheme == "http")
}

// IsLocalURL classifies whether a provider endpoint points to a local / private / LAN host.
func IsLocalURL(kind, rawURL string) bool {
	switch kind {
	case KindOpenAI, KindClaude, KindGemini, KindOpenRouter:
		if rawURL == "" || rawURL == DefaultBaseURL(kind) {
			return false
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return kind == KindOllama
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "localhost" || host == "host.docker.internal" || host == "ollama" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".home") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
			return true
		}
		// Tailscale CGNAT 100.64.0.0/10
		if ip4 := ip.To4(); ip4 != nil && ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	// Single-label Docker service hostname (no dots)
	if !strings.Contains(host, ".") {
		return true
	}
	return false
}

// OpenAIV1Base normalizes an OpenAI-compatible base URL so endpoints append cleanly.
func OpenAIV1Base(rawURL string) string {
	base := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if base == "" {
		return ""
	}
	if strings.HasSuffix(base, "/v1") || strings.Contains(base, "/v1/") || strings.HasSuffix(base, "/api/v1") {
		return base
	}
	return base + "/v1"
}

func secretName(providerID string) string {
	return "provider_" + providerID + "_api_key"
}
