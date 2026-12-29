package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

var fallbackClaudeModels = []ModelInfo{
	{ID: "claude-opus-4-6", Name: "claude-opus-4-6"},
	{ID: "claude-sonnet-4-6", Name: "claude-sonnet-4-6"},
	{ID: "claude-haiku-4-5-20251001", Name: "claude-haiku-4-5-20251001"},
	{ID: "claude-sonnet-4-20250514", Name: "claude-sonnet-4-20250514"},
}

func (s *Service) ListModels(ctx context.Context, providerID string) ([]ModelInfo, error) {
	p, key, err := s.ResolveCredentials(ctx, providerID)
	if err != nil {
		return nil, err
	}
	return s.listModelsFor(ctx, p, key)
}

func (s *Service) listModelsFor(ctx context.Context, p Provider, key string) ([]ModelInfo, error) {
	switch p.Kind {
	case KindOllama:
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+"/api/tags", nil)
		if err != nil {
			return nil, err
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		resp, err := s.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUpstream, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, fmt.Errorf("%w: Ollama HTTP %d: %s", ErrUpstream, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var out struct {
			Models []struct {
				Name    string `json:"name"`
				Size    int64  `json:"size"`
				Details struct {
					Family        string `json:"family"`
					ParameterSize string `json:"parameter_size"`
				} `json:"details"`
			} `json:"models"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
			return nil, fmt.Errorf("%w: invalid Ollama models response", ErrUpstream)
		}
		models := make([]ModelInfo, 0, len(out.Models))
		for _, m := range out.Models {
			if m.Name == "" {
				continue
			}
			models = append(models, ModelInfo{
				ID:            m.Name,
				Name:          m.Name,
				Family:        m.Details.Family,
				ParameterSize: m.Details.ParameterSize,
				Size:          m.Size,
			})
		}
		sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
		return models, nil

	case KindClaude:
		if key == "" {
			return nil, fmt.Errorf("%w: API key required", ErrInvalid)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+"/v1/models?limit=100", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
		resp, err := s.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUpstream, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("%w: Anthropic authentication failed (HTTP %d)", ErrUpstream, resp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK {
			return append([]ModelInfo(nil), fallbackClaudeModels...), nil
		}
		var out struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil || len(out.Data) == 0 {
			return append([]ModelInfo(nil), fallbackClaudeModels...), nil
		}
		models := make([]ModelInfo, 0, len(out.Data))
		for _, m := range out.Data {
			if m.ID == "" {
				continue
			}
			label := m.DisplayName
			if label == "" {
				label = m.ID
			}
			models = append(models, ModelInfo{ID: m.ID, Name: label})
		}
		return models, nil

	case KindGemini:
		if key == "" {
			return nil, fmt.Errorf("%w: API key required", ErrInvalid)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+"/v1beta/models?pageSize=200", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("x-goog-api-key", key)
		resp, err := s.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUpstream, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, fmt.Errorf("%w: Gemini HTTP %d: %s", ErrUpstream, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var out struct {
			Models []struct {
				Name                       string   `json:"name"`
				DisplayName                string   `json:"displayName"`
				SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
			return nil, fmt.Errorf("%w: invalid Gemini models response", ErrUpstream)
		}
		models := make([]ModelInfo, 0, len(out.Models))
		for _, m := range out.Models {
			supportsGen := false
			for _, method := range m.SupportedGenerationMethods {
				if method == "generateContent" {
					supportsGen = true
					break
				}
			}
			if !supportsGen {
				continue
			}
			id := strings.TrimPrefix(m.Name, "models/")
			if id == "" {
				continue
			}
			label := m.DisplayName
			if label == "" {
				label = id
			}
			models = append(models, ModelInfo{ID: id, Name: label})
		}
		sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
		return models, nil

	default:
		// OpenAI, OpenRouter, OpenAI-Compatible
		if RequiresAPIKey(p.Kind) && key == "" {
			return nil, fmt.Errorf("%w: API key required", ErrInvalid)
		}
		endpoint := OpenAIV1Base(p.BaseURL) + "/models"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if p.Kind == KindOpenRouter {
			req.Header.Set("HTTP-Referer", "https://finalcloud.local")
			req.Header.Set("X-Title", "FinalCloud")
		}
		resp, err := s.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUpstream, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			return nil, fmt.Errorf("%w: HTTP %d: %s", ErrUpstream, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var out struct {
			Data []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"data"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
			return nil, fmt.Errorf("%w: invalid models response", ErrUpstream)
		}
		models := make([]ModelInfo, 0, len(out.Data))
		for _, m := range out.Data {
			if m.ID == "" {
				continue
			}
			label := m.Name
			if label == "" {
				label = m.ID
			}
			models = append(models, ModelInfo{ID: m.ID, Name: label})
		}
		sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
		return models, nil
	}
}

func (s *Service) Test(ctx context.Context, providerID, modelOverride string) (TestResult, error) {
	p, key, err := s.ResolveCredentials(ctx, providerID)
	if err != nil {
		return TestResult{}, err
	}
	start := time.Now()
	models, err := s.listModelsFor(ctx, p, key)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		return TestResult{
			OK:        false,
			Message:   err.Error(),
			LatencyMS: elapsed,
		}, nil
	}
	targetModel := strings.TrimSpace(modelOverride)
	if targetModel == "" {
		targetModel = p.DefaultModel
	}
	res := TestResult{
		OK:         true,
		Message:    fmt.Sprintf("Connected · %d models available", len(models)),
		LatencyMS:  elapsed,
		Models:     models,
		ModelCount: len(models),
	}
	if p.Kind == KindOllama && targetModel != "" {
		installed := false
		want := strings.TrimSuffix(targetModel, ":latest")
		for _, m := range models {
			if strings.TrimSuffix(m.ID, ":latest") == want || m.ID == targetModel {
				installed = true
				break
			}
		}
		res.ModelInstalled = &installed
		if installed {
			res.Message = fmt.Sprintf("Connected · %s installed (%d models)", targetModel, len(models))
		} else {
			res.OK = false
			res.Message = fmt.Sprintf("Connected to Ollama, but model %q is not installed", targetModel)
		}
	}
	return res, nil
}

// Chat runs a unified non-tool chat completion across any configured provider kind.
func (s *Service) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if strings.TrimSpace(req.ProviderID) == "" || len(req.Messages) == 0 {
		return ChatResponse{}, fmt.Errorf("%w: provider_id and messages are required", ErrInvalid)
	}
	p, key, err := s.ResolveCredentials(ctx, req.ProviderID)
	if err != nil {
		return ChatResponse{}, err
	}
	if !p.Enabled {
		return ChatResponse{}, fmt.Errorf("%w: provider %q is disabled", ErrInvalid, p.Name)
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = p.DefaultModel
	}
	if !ValidModel(model) {
		return ChatResponse{}, fmt.Errorf("%w: valid model name required", ErrInvalid)
	}
	if RequiresAPIKey(p.Kind) && key == "" {
		return ChatResponse{}, fmt.Errorf("%w: API key is not configured for %s", ErrUpstream, p.Name)
	}

	start := time.Now()
	var content string
	switch p.Kind {
	case KindOllama:
		content, err = s.chatOllama(ctx, p, key, model, req)
	case KindClaude:
		content, err = s.chatClaude(ctx, p, key, model, req)
	case KindGemini:
		content, err = s.chatGemini(ctx, p, key, model, req)
	default:
		content, err = s.chatOpenAI(ctx, p, key, model, req)
	}
	if err != nil {
		return ChatResponse{}, err
	}
	return ChatResponse{
		Content:      content,
		ProviderID:   p.ID,
		ProviderName: p.Name,
		ProviderKind: p.Kind,
		Model:        model,
		LatencyMS:    time.Since(start).Milliseconds(),
	}, nil
}

func (s *Service) chatOllama(ctx context.Context, p Provider, key, model string, req ChatRequest) (string, error) {
	msgs := make([]map[string]string, 0, len(req.Messages))
	for _, m := range req.Messages {
		msgs = append(msgs, map[string]string{"role": m.Role, "content": m.Content})
	}
	payload := map[string]any{
		"model":    model,
		"stream":   false,
		"messages": msgs,
	}
	if len(req.JSONSchema) > 0 {
		var schemaObj any
		if json.Unmarshal(req.JSONSchema, &schemaObj) == nil {
			payload["format"] = schemaObj
		} else {
			payload["format"] = "json"
		}
	} else if req.JSONMode {
		payload["format"] = "json"
	}
	if req.DisableThinking {
		payload["think"] = false
	}
	if req.Temperature != nil || req.MaxTokens > 0 {
		opts := map[string]any{}
		if req.Temperature != nil {
			opts["temperature"] = *req.Temperature
		}
		if req.MaxTokens > 0 {
			opts["num_predict"] = req.MaxTokens
		}
		payload["options"] = opts
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/api/chat", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := s.http.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if resp.StatusCode == http.StatusNotFound {
			return "", fmt.Errorf("%w: model %q not found in Ollama (%s) — pull it in Settings → AI", ErrUpstream, model, p.Name)
		}
		return "", fmt.Errorf("%w: Ollama HTTP %d: %s", ErrUpstream, resp.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var out struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("%w: invalid Ollama response", ErrUpstream)
	}
	return out.Message.Content, nil
}

func (s *Service) chatOpenAI(ctx context.Context, p Provider, key, model string, req ChatRequest) (string, error) {
	doReq := func(useSchema, useJSONObj bool) (int, string, error) {
		msgs := make([]map[string]string, 0, len(req.Messages))
		for _, m := range req.Messages {
			msgs = append(msgs, map[string]string{"role": m.Role, "content": m.Content})
		}
		payload := map[string]any{
			"model":    model,
			"messages": msgs,
		}
		if req.Temperature != nil {
			payload["temperature"] = *req.Temperature
		}
		if req.MaxTokens > 0 {
			payload["max_tokens"] = req.MaxTokens
		}
		if useSchema && len(req.JSONSchema) > 0 {
			schemaName := req.JSONSchemaName
			if schemaName == "" {
				schemaName = "response"
			}
			var schemaObj any
			if json.Unmarshal(req.JSONSchema, &schemaObj) == nil {
				payload["response_format"] = map[string]any{
					"type": "json_schema",
					"json_schema": map[string]any{
						"name":   schemaName,
						"strict": true,
						"schema": schemaObj,
					},
				}
			}
		} else if useJSONObj {
			payload["response_format"] = map[string]string{"type": "json_object"}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, "", err
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, OpenAIV1Base(p.BaseURL)+"/chat/completions", bytes.NewReader(raw))
		if err != nil {
			return 0, "", err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if key != "" {
			httpReq.Header.Set("Authorization", "Bearer "+key)
		}
		if p.Kind == KindOpenRouter {
			httpReq.Header.Set("HTTP-Referer", "https://finalcloud.local")
			httpReq.Header.Set("X-Title", "FinalCloud")
		}
		resp, err := s.http.Do(httpReq)
		if err != nil {
			return 0, "", fmt.Errorf("%w: %v", ErrUpstream, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode != http.StatusOK {
			snippet := strings.TrimSpace(string(body))
			if len(snippet) > 400 {
				snippet = snippet[:400]
			}
			return resp.StatusCode, "", fmt.Errorf("%w: HTTP %d: %s", ErrUpstream, resp.StatusCode, snippet)
		}
		var out struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(body, &out); err != nil || len(out.Choices) == 0 {
			return resp.StatusCode, "", fmt.Errorf("%w: empty choices from %s", ErrUpstream, p.Name)
		}
		return resp.StatusCode, out.Choices[0].Message.Content, nil
	}

	// Prefer structured json_schema when provided (only for object root schemas, since OpenAI strict json_schema requires root type=object).
	rootIsObject := false
	if len(req.JSONSchema) > 0 {
		var meta struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(req.JSONSchema, &meta) == nil && meta.Type == "object" {
			rootIsObject = true
		}
	}

	if rootIsObject {
		code, content, err := doReq(true, false)
		if err == nil {
			return content, nil
		}
		// Some OpenAI-compatible or OpenRouter models reject json_schema with HTTP 400; fall back gracefully.
		if code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
			code2, content2, err2 := doReq(false, true)
			if err2 == nil {
				return content2, nil
			}
			if code2 == http.StatusBadRequest || code2 == http.StatusUnprocessableEntity {
				_, content3, err3 := doReq(false, false)
				return content3, err3
			}
			return "", err2
		}
		return "", err
	}
	if req.JSONMode {
		code, content, err := doReq(false, true)
		if err == nil {
			return content, nil
		}
		if code == http.StatusBadRequest || code == http.StatusUnprocessableEntity {
			_, content2, err2 := doReq(false, false)
			return content2, err2
		}
		return "", err
	}
	_, content, err := doReq(false, false)
	return content, err
}

func (s *Service) chatClaude(ctx context.Context, p Provider, key, model string, req ChatRequest) (string, error) {
	var sysParts []string
	var msgs []map[string]any
	for _, m := range req.Messages {
		if m.Role == "system" {
			sysParts = append(sysParts, m.Content)
			continue
		}
		role := m.Role
		if role != "assistant" {
			role = "user"
		}
		msgs = append(msgs, map[string]any{"role": role, "content": m.Content})
	}
	if len(req.JSONSchema) > 0 {
		sysParts = append(sysParts, "Return ONLY raw valid JSON matching this JSON schema (no markdown fences, no commentary): "+string(req.JSONSchema))
	} else if req.JSONMode {
		sysParts = append(sysParts, "Return ONLY raw valid JSON (no markdown fences, no commentary).")
	}
	if len(msgs) == 0 {
		msgs = append(msgs, map[string]any{"role": "user", "content": "Respond."})
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	payload := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages":   msgs,
	}
	if len(sysParts) > 0 {
		payload["system"] = strings.Join(sysParts, "\n\n")
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-api-key", key)
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	resp, err := s.http.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: Claude HTTP %d: %s", ErrUpstream, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("%w: invalid Claude response", ErrUpstream)
	}
	var b strings.Builder
	for _, blk := range out.Content {
		if blk.Type == "text" {
			b.WriteString(blk.Text)
		}
	}
	return b.String(), nil
}

func (s *Service) chatGemini(ctx context.Context, p Provider, key, model string, req ChatRequest) (string, error) {
	var sysParts []string
	var contents []map[string]any
	for _, m := range req.Messages {
		if m.Role == "system" {
			sysParts = append(sysParts, m.Content)
			continue
		}
		role := "user"
		if m.Role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{
			"role":  role,
			"parts": []map[string]string{{"text": m.Content}},
		})
	}
	if len(contents) == 0 {
		contents = append(contents, map[string]any{"role": "user", "parts": []map[string]string{{"text": "Respond."}}})
	}
	payload := map[string]any{"contents": contents}
	if len(sysParts) > 0 {
		payload["systemInstruction"] = map[string]any{
			"parts": []map[string]string{{"text": strings.Join(sysParts, "\n\n")}},
		}
	}
	genCfg := map[string]any{}
	if req.Temperature != nil {
		genCfg["temperature"] = *req.Temperature
	}
	if req.MaxTokens > 0 {
		genCfg["maxOutputTokens"] = req.MaxTokens
	}
	if len(req.JSONSchema) > 0 {
		genCfg["responseMimeType"] = "application/json"
		var schemaObj any
		if json.Unmarshal(req.JSONSchema, &schemaObj) == nil {
			genCfg["responseJsonSchema"] = schemaObj
		}
	} else if req.JSONMode {
		genCfg["responseMimeType"] = "application/json"
	}
	if len(genCfg) > 0 {
		payload["generationConfig"] = genCfg
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	endpoint := strings.TrimRight(p.BaseURL, "/") + "/v1beta/models/" + model + ":generateContent"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-key", key)
	resp, err := s.http.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrUpstream, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: Gemini HTTP %d: %s", ErrUpstream, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.Candidates) == 0 {
		return "", fmt.Errorf("%w: empty Gemini response", ErrUpstream)
	}
	var b strings.Builder
	for _, part := range out.Candidates[0].Content.Parts {
		if !part.Thought {
			b.WriteString(part.Text)
		}
	}
	return b.String(), nil
}

// --- Ollama Model Pull Management -----------------------------------------

func (s *Service) PullStatus(providerID string) PullState {
	s.pullMu.Lock()
	defer s.pullMu.Unlock()
	return s.pulls[providerID]
}

func (s *Service) CancelPull(providerID string) PullState {
	s.pullMu.Lock()
	cancel := s.pullCancel[providerID]
	s.pullMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return s.PullStatus(providerID)
}

func (s *Service) StartPull(ctx context.Context, providerID, model string) (PullState, error) {
	p, key, err := s.ResolveCredentials(ctx, providerID)
	if err != nil {
		return PullState{}, err
	}
	if p.Kind != KindOllama {
		return PullState{}, fmt.Errorf("%w: model pull is only supported for Ollama providers", ErrInvalid)
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = p.DefaultModel
	}
	if !ValidModel(model) {
		return PullState{}, fmt.Errorf("%w: valid model name required", ErrInvalid)
	}

	s.pullMu.Lock()
	if st := s.pulls[providerID]; st.Active {
		s.pullMu.Unlock()
		return st, errors.New("pull already in progress")
	}
	pullCtx, cancel := context.WithCancel(context.Background())
	s.pullCancel[providerID] = cancel
	st := PullState{
		Active:    true,
		Provider:  providerID,
		Model:     model,
		Status:    "Starting download…",
		UpdatedAt: time.Now().UTC(),
	}
	s.pulls[providerID] = st
	s.pullMu.Unlock()

	go func() {
		defer cancel()
		err := s.runOllamaPull(pullCtx, p, key, model, func(status string, completed, total int64) {
			s.pullMu.Lock()
			defer s.pullMu.Unlock()
			cur := s.pulls[providerID]
			if !cur.Active {
				return
			}
			if status != "" {
				cur.Status = status
			}
			if total > 0 {
				cur.Total = total
				cur.Completed = completed
				pct := int((completed * 100) / total)
				if pct < 0 {
					pct = 0
				} else if pct > 100 {
					pct = 100
				}
				cur.Percent = pct
			}
			cur.UpdatedAt = time.Now().UTC()
			s.pulls[providerID] = cur
		})
		s.pullMu.Lock()
		defer s.pullMu.Unlock()
		cur := s.pulls[providerID]
		cur.Active = false
		delete(s.pullCancel, providerID)
		cur.UpdatedAt = time.Now().UTC()
		switch {
		case err == nil:
			cur.Done = true
			cur.Percent = 100
			cur.Status = "Model installed"
			cur.Error = ""
		case errors.Is(err, context.Canceled):
			cur.Done = false
			cur.Status = "Download canceled"
			cur.Error = ""
		default:
			cur.Done = false
			cur.Status = "Download failed"
			cur.Error = err.Error()
		}
		s.pulls[providerID] = cur
	}()

	return st, nil
}

func (s *Service) runOllamaPull(ctx context.Context, p Provider, key, model string, onProgress func(status string, completed, total int64)) error {
	raw, err := json.Marshal(map[string]any{"name": model, "stream": true})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/api/pull", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	pullClient := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := pullClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("Ollama pull HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64<<10), 2<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var evt struct {
			Status    string `json:"status"`
			Completed int64  `json:"completed"`
			Total     int64  `json:"total"`
			Error     string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &evt) != nil {
			continue
		}
		if evt.Error != "" {
			return errors.New(evt.Error)
		}
		if onProgress != nil {
			onProgress(evt.Status, evt.Completed, evt.Total)
		}
	}
	return scanner.Err()
}
