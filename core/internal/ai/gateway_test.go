package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHelpers(t *testing.T) {
	if !IsLocalURL(KindOllama, "http://host.docker.internal:11434") {
		t.Fatal("host.docker.internal should be local")
	}
	if !IsLocalURL(KindOpenAICompat, "http://192.168.1.50:1234/v1") {
		t.Fatal("LAN IP should be local")
	}
	if !IsLocalURL(KindOllama, "http://100.80.12.5:11434") {
		t.Fatal("Tailscale CGNAT should be local")
	}
	if IsLocalURL(KindOpenAI, "https://api.openai.com/v1") {
		t.Fatal("api.openai.com should not be local")
	}
	if IsLocalURL(KindOpenRouter, "https://openrouter.ai/api/v1") {
		t.Fatal("openrouter.ai should not be local")
	}
	if got := OpenAIV1Base("https://api.openai.com"); got != "https://api.openai.com/v1" {
		t.Fatalf("unexpected v1 base: %s", got)
	}
	if got := OpenAIV1Base("https://openrouter.ai/api/v1/"); got != "https://openrouter.ai/api/v1" {
		t.Fatalf("unexpected openrouter base: %s", got)
	}
}

func TestGatewayChatAndModelsAcrossProviders(t *testing.T) {
	ctx := context.Background()
	svc := New(nil, nil)

	// 1. Ollama mock
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"qwen3.5:4b","size":2500000000,"details":{"family":"qwen3","parameter_size":"4B"}}]}`)
		case "/api/chat":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body["think"] != false {
				t.Errorf("expected think=false, got %v", body["think"])
			}
			io.WriteString(w, `{"message":{"content":"{\"ok\":true}"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ollamaSrv.Close()

	ollamaProv := Provider{ID: "p1", Name: "Local Ollama", Kind: KindOllama, BaseURL: ollamaSrv.URL, DefaultModel: "qwen3.5:4b", Enabled: true}
	models, err := svc.listModelsFor(ctx, ollamaProv, "")
	if err != nil || len(models) != 1 || models[0].ID != "qwen3.5:4b" || models[0].ParameterSize != "4B" {
		t.Fatalf("ollama models failed: %v %+v", err, models)
	}
	out, err := svc.chatOllama(ctx, ollamaProv, "", "qwen3.5:4b", ChatRequest{
		Messages:        []ChatMessage{{Role: "user", Content: "hi"}},
		JSONMode:        true,
		DisableThinking: true,
	})
	if err != nil || out != `{"ok":true}` {
		t.Fatalf("ollama chat failed: %v %q", err, out)
	}

	// 2. OpenRouter / OpenAI mock with json_schema fallback
	var attempts int
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("missing auth header")
		}
		if r.Header.Get("X-Title") != "FinalCloud" {
			t.Errorf("missing openrouter X-Title")
		}
		switch r.URL.Path {
		case "/api/v1/models":
			io.WriteString(w, `{"data":[{"id":"openai/gpt-4o-mini","name":"GPT-4o mini"}]}`)
		case "/api/v1/chat/completions":
			attempts++
			if attempts == 1 {
				w.WriteHeader(http.StatusBadRequest)
				io.WriteString(w, `{"error":"json_schema unsupported"}`)
				return
			}
			io.WriteString(w, `{"choices":[{"message":{"content":"{\"category\":\"invoice\"}"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer openAISrv.Close()

	orProv := Provider{ID: "p2", Name: "OpenRouter", Kind: KindOpenRouter, BaseURL: openAISrv.URL + "/api/v1", Enabled: true}
	orModels, err := svc.listModelsFor(ctx, orProv, "sk-test")
	if err != nil || len(orModels) != 1 || orModels[0].ID != "openai/gpt-4o-mini" {
		t.Fatalf("openrouter models failed: %v %+v", err, orModels)
	}
	orOut, err := svc.chatOpenAI(ctx, orProv, "sk-test", "openai/gpt-4o-mini", ChatRequest{
		Messages:   []ChatMessage{{Role: "user", Content: "classify"}},
		JSONSchema: json.RawMessage(`{"type":"object","properties":{"category":{"type":"string"}}}`),
	})
	if err != nil || orOut != `{"category":"invoice"}` || attempts != 2 {
		t.Fatalf("openrouter chat fallback failed: err=%v out=%q attempts=%d", err, orOut, attempts)
	}

	// 3. Claude mock
	claudeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "ant-key" {
			t.Errorf("missing anthropic key")
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1/models"):
			io.WriteString(w, `{"data":[{"id":"claude-sonnet-4-6","display_name":"Claude Sonnet 4.6"}]}`)
		case r.URL.Path == "/v1/messages":
			io.WriteString(w, `{"content":[{"type":"text","text":"Hello from Claude"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer claudeSrv.Close()

	claudeProv := Provider{ID: "p3", Name: "Claude", Kind: KindClaude, BaseURL: claudeSrv.URL, Enabled: true}
	cModels, err := svc.listModelsFor(ctx, claudeProv, "ant-key")
	if err != nil || len(cModels) != 1 || cModels[0].ID != "claude-sonnet-4-6" {
		t.Fatalf("claude models failed: %v %+v", err, cModels)
	}
	cOut, err := svc.chatClaude(ctx, claudeProv, "ant-key", "claude-sonnet-4-6", ChatRequest{
		Messages: []ChatMessage{{Role: "system", Content: "be brief"}, {Role: "user", Content: "hi"}},
	})
	if err != nil || cOut != "Hello from Claude" {
		t.Fatalf("claude chat failed: %v %q", err, cOut)
	}

	// 4. Gemini mock
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "gem-key" {
			t.Errorf("missing gemini key")
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/v1beta/models") && r.Method == http.MethodGet:
			io.WriteString(w, `{"models":[{"name":"models/gemini-2.5-flash","displayName":"Gemini 2.5 Flash","supportedGenerationMethods":["generateContent"]},{"name":"models/embedding-001","supportedGenerationMethods":["embedContent"]}]}`)
		case r.URL.Path == "/v1beta/models/gemini-2.5-flash:generateContent":
			io.WriteString(w, `{"candidates":[{"content":{"parts":[{"text":"thinking","thought":true},{"text":"Hello from Gemini"}]}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer geminiSrv.Close()

	gemProv := Provider{ID: "p4", Name: "Gemini", Kind: KindGemini, BaseURL: geminiSrv.URL, Enabled: true}
	gModels, err := svc.listModelsFor(ctx, gemProv, "gem-key")
	if err != nil || len(gModels) != 1 || gModels[0].ID != "gemini-2.5-flash" {
		t.Fatalf("gemini models failed: %v %+v", err, gModels)
	}
	gOut, err := svc.chatGemini(ctx, gemProv, "gem-key", "gemini-2.5-flash", ChatRequest{
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil || gOut != "Hello from Gemini" {
		t.Fatalf("gemini chat failed: %v %q", err, gOut)
	}
}
