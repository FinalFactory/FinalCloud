package server

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/finalfactory/finalcloud/core/internal/ai"
	"github.com/finalfactory/finalcloud/core/internal/auth"
	"github.com/finalfactory/finalcloud/core/internal/modules"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

const aiChatLimit = 2 << 20

func (s *Server) aiRoutes(authed *http.ServeMux) {
	authed.HandleFunc("GET /api/ai/providers", s.handleListAIProviders)
	authed.HandleFunc("POST /api/ai/providers", admin(s.handleCreateAIProvider))
	authed.HandleFunc("PUT /api/ai/providers/{id}", admin(s.handleUpdateAIProvider))
	authed.HandleFunc("DELETE /api/ai/providers/{id}", admin(s.handleDeleteAIProvider))
	authed.HandleFunc("GET /api/ai/providers/{id}/models", s.handleListAIProviderModels)
	authed.HandleFunc("POST /api/ai/providers/{id}/test", admin(s.handleTestAIProvider))
	authed.HandleFunc("GET /api/ai/providers/{id}/pull", admin(s.handlePullAIModelStatus))
	authed.HandleFunc("POST /api/ai/providers/{id}/pull", admin(s.handleStartPullAIModel))
	authed.HandleFunc("DELETE /api/ai/providers/{id}/pull", admin(s.handleCancelPullAIModel))
}

func (s *Server) internalAIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/internal/ai/providers", s.requireInternal(s.handleInternalListAIProviders))
	mux.HandleFunc("GET /api/internal/ai/providers/{id}/models", s.requireInternal(s.handleInternalAIProviderModels))
	mux.HandleFunc("POST /api/internal/ai/providers/{id}/test", s.requireInternal(s.handleInternalTestAIProvider))
	mux.HandleFunc("POST /api/internal/ai/chat", s.requireInternal(s.handleInternalAIChat))
}

func (s *Server) requireInternal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || s.cfg.InternalSecret == "" {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		aiToken := modules.DeriveAIGatewayToken(s.cfg.InternalSecret)
		isMaster := subtle.ConstantTimeCompare([]byte(secret), []byte(s.cfg.InternalSecret)) == 1
		isAI := subtle.ConstantTimeCompare([]byte(secret), []byte(aiToken)) == 1
		if !isMaster && !isAI {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		next(w, r)
	}
}

func writeAIErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ai.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ai.ErrInvalid):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ai.ErrUpstream):
		writeErr(w, http.StatusBadGateway, err.Error())
	default:
		internalError(w, err)
	}
}

func (s *Server) handleListAIProviders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.UserFromContext(r.Context())
	enabledOnly := u == nil || u.Role != "admin"
	list, err := s.ai.List(r.Context(), enabledOnly)
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": list})
}

func (s *Server) handleCreateAIProvider(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in ai.ProviderInput
	if err := sdk.DecodeJSON(w, r, apiLimit, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	p, err := s.ai.Create(r.Context(), in)
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleUpdateAIProvider(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in ai.ProviderInput
	if err := sdk.DecodeJSON(w, r, apiLimit, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	p, err := s.ai.Update(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteAIProvider(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := s.ai.Delete(r.Context(), r.PathValue("id")); err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleListAIProviderModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	models, err := s.ai.ListModels(r.Context(), r.PathValue("id"))
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) handleTestAIProvider(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Model string `json:"model"`
	}
	if r.ContentLength != 0 {
		if err := sdk.DecodeJSON(w, r, apiLimit, &req); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
	}
	res, err := s.ai.Test(r.Context(), r.PathValue("id"), req.Model)
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handlePullAIModelStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.ai.PullStatus(r.PathValue("id")))
}

func (s *Server) handleStartPullAIModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Model string `json:"model"`
	}
	if r.ContentLength != 0 {
		if err := sdk.DecodeJSON(w, r, apiLimit, &req); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
	}
	st, err := s.ai.StartPull(r.Context(), r.PathValue("id"), req.Model)
	if err != nil {
		if st.Active {
			writeJSON(w, http.StatusConflict, st)
			return
		}
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (s *Server) handleCancelPullAIModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, s.ai.CancelPull(r.PathValue("id")))
}

// --- Internal Module AI Gateway -------------------------------------------

func (s *Server) handleInternalListAIProviders(w http.ResponseWriter, r *http.Request) {
	list, err := s.ai.List(r.Context(), true)
	if err != nil {
		writeAIErr(w, err)
		return
	}
	// Strip BaseURL from internal module listing to keep connection details private to Core.
	type summary struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		DefaultModel string `json:"default_model"`
		IsLocal      bool   `json:"is_local"`
		Enabled      bool   `json:"enabled"`
	}
	out := make([]summary, 0, len(list))
	for _, p := range list {
		out = append(out, summary{
			ID:           p.ID,
			Name:         p.Name,
			Kind:         p.Kind,
			DefaultModel: p.DefaultModel,
			IsLocal:      p.IsLocal,
			Enabled:      p.Enabled,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
}

func (s *Server) handleInternalAIProviderModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.ai.ListModels(r.Context(), r.PathValue("id"))
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) handleInternalTestAIProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string `json:"model"`
	}
	if r.ContentLength != 0 {
		if err := sdk.DecodeJSON(w, r, apiLimit, &req); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
	}
	res, err := s.ai.Test(r.Context(), r.PathValue("id"), req.Model)
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleInternalAIChat(w http.ResponseWriter, r *http.Request) {
	var req ai.ChatRequest
	if err := sdk.DecodeJSON(w, r, aiChatLimit, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	res, err := s.ai.Chat(r.Context(), req)
	if err != nil {
		writeAIErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
