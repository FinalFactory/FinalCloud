package sdk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAIClientGateway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer top-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":"unauthorized"}`)
			return
		}
		switch r.URL.Path {
		case "/api/internal/ai/providers":
			io.WriteString(w, `{"providers":[{"id":"p1","name":"Local Ollama","kind":"ollama","default_model":"qwen3.5:4b","is_local":true,"enabled":true}]}`)
		case "/api/internal/ai/providers/p1/models":
			io.WriteString(w, `{"models":[{"id":"qwen3.5:4b","name":"qwen3.5:4b","parameter_size":"4B"}]}`)
		case "/api/internal/ai/providers/p1/test":
			io.WriteString(w, `{"ok":true,"message":"Connected","latency_ms":12,"model_count":1}`)
		case "/api/internal/ai/chat":
			var req AIChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ProviderID != "p1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			io.WriteString(w, `{"content":"ok","provider_id":"p1","provider_name":"Local Ollama","provider_kind":"ollama","model":"qwen3.5:4b","latency_ms":30}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cli := NewAIClient(srv.URL, "top-secret")
	ctx := context.Background()

	provs, err := cli.ListProviders(ctx)
	if err != nil || len(provs) != 1 || provs[0].Name != "Local Ollama" {
		t.Fatalf("ListProviders failed: %v %+v", err, provs)
	}
	mods, err := cli.ListModels(ctx, "p1")
	if err != nil || len(mods) != 1 || mods[0].ID != "qwen3.5:4b" {
		t.Fatalf("ListModels failed: %v %+v", err, mods)
	}
	res, err := cli.TestProvider(ctx, "p1", "qwen3.5:4b")
	if err != nil || !res.OK {
		t.Fatalf("TestProvider failed: %v %+v", err, res)
	}
	chat, err := cli.Chat(ctx, AIChatRequest{
		ProviderID: "p1",
		Model:      "qwen3.5:4b",
		Messages:   []AIMessage{{Role: "user", Content: "ping"}},
	})
	if err != nil || chat.Content != "ok" {
		t.Fatalf("Chat failed: %v %+v", err, chat)
	}
}
