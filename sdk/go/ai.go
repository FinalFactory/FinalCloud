package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// AIProvider describes an enabled AI backend configured centrally in Core.
// Modules only reference providers by ID; credentials stay inside Core's vault.
type AIProvider struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	DefaultModel string `json:"default_model"`
	IsLocal      bool   `json:"is_local"`
	Enabled      bool   `json:"enabled"`
}

// AIModel describes one model reported by a Core-managed AI provider.
type AIModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Family        string `json:"family,omitempty"`
	ParameterSize string `json:"parameter_size,omitempty"`
	Size          int64  `json:"size,omitempty"`
}

type AIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type AIChatRequest struct {
	ProviderID      string          `json:"provider_id"`
	Model           string          `json:"model,omitempty"`
	Messages        []AIMessage     `json:"messages"`
	JSONMode        bool            `json:"json_mode,omitempty"`
	JSONSchema      json.RawMessage `json:"json_schema,omitempty"`
	JSONSchemaName  string          `json:"json_schema_name,omitempty"`
	DisableThinking bool            `json:"disable_thinking,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
}

type AIChatResponse struct {
	Content      string `json:"content"`
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	ProviderKind string `json:"provider_kind"`
	Model        string `json:"model"`
	LatencyMS    int64  `json:"latency_ms"`
}

type AITestResult struct {
	OK             bool      `json:"ok"`
	Message        string    `json:"message"`
	LatencyMS      int64     `json:"latency_ms"`
	Models         []AIModel `json:"models,omitempty"`
	ModelCount     int       `json:"model_count"`
	ModelInstalled *bool     `json:"model_installed,omitempty"`
}

// AIClient calls Core's internal AI gateway so modules never manage API keys or endpoints.
type AIClient struct {
	CoreURL string
	Secret  string
	HTTP    *http.Client
}

func NewAIClient(coreURL, internalSecret string) *AIClient {
	return &AIClient{
		CoreURL: strings.TrimRight(strings.TrimSpace(coreURL), "/"),
		Secret:  strings.TrimSpace(internalSecret),
		HTTP: &http.Client{
			Timeout:       120 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (c *AIClient) Configured() bool {
	return c != nil && c.CoreURL != "" && c.Secret != ""
}

func (c *AIClient) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{
		Timeout:       120 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *AIClient) do(ctx context.Context, method, path string, in, out any) error {
	if !c.Configured() {
		return errors.New("Core AI gateway is not configured")
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.CoreURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Secret)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("Core AI gateway unavailable: %w", err)
	}
	defer resp.Body.Close()
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(rawResp, &errBody) == nil && errBody.Error != "" {
			return errors.New(errBody.Error)
		}
		return fmt.Errorf("Core AI gateway HTTP %d", resp.StatusCode)
	}
	if out != nil && len(rawResp) > 0 {
		return json.Unmarshal(rawResp, out)
	}
	return nil
}

func (c *AIClient) ListProviders(ctx context.Context) ([]AIProvider, error) {
	var res struct {
		Providers []AIProvider `json:"providers"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/internal/ai/providers", nil, &res); err != nil {
		return nil, err
	}
	if res.Providers == nil {
		res.Providers = []AIProvider{}
	}
	return res.Providers, nil
}

func (c *AIClient) ListModels(ctx context.Context, providerID string) ([]AIModel, error) {
	if strings.TrimSpace(providerID) == "" {
		return nil, errors.New("provider_id required")
	}
	var res struct {
		Models []AIModel `json:"models"`
	}
	path := "/api/internal/ai/providers/" + url.PathEscape(providerID) + "/models"
	if err := c.do(ctx, http.MethodGet, path, nil, &res); err != nil {
		return nil, err
	}
	if res.Models == nil {
		res.Models = []AIModel{}
	}
	return res.Models, nil
}

func (c *AIClient) TestProvider(ctx context.Context, providerID, model string) (AITestResult, error) {
	if strings.TrimSpace(providerID) == "" {
		return AITestResult{}, errors.New("provider_id required")
	}
	var res AITestResult
	path := "/api/internal/ai/providers/" + url.PathEscape(providerID) + "/test"
	if err := c.do(ctx, http.MethodPost, path, map[string]string{"model": model}, &res); err != nil {
		return AITestResult{}, err
	}
	return res, nil
}

func (c *AIClient) Chat(ctx context.Context, req AIChatRequest) (AIChatResponse, error) {
	var res AIChatResponse
	if err := c.do(ctx, http.MethodPost, "/api/internal/ai/chat", req, &res); err != nil {
		return AIChatResponse{}, err
	}
	return res, nil
}
