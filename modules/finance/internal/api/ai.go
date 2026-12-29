package api

import (
	"net/http"
	"time"

	"github.com/finalfactory/finalcloud/modules/finance/internal/tagger"
)

func (s Server) tagger() *tagger.Tagger {
	if s.Tagger != nil {
		return s.Tagger
	}
	return &tagger.Tagger{Pool: s.Pool, Box: s.Box}
}

func (s Server) getAISettings(r *http.Request) (any, error) {
	return s.tagger().LoadSettings(r.Context())
}

func (s Server) saveAISettings(r *http.Request) (any, error) {
	var req tagger.AISettings
	if err := read(r, &req); err != nil {
		return nil, err
	}
	saved, err := s.tagger().SaveSettings(r.Context(), req)
	if err != nil {
		return nil, msgErr{code: 400, msg: err.Error()}
	}
	return saved, nil
}

func (s Server) aiProviders(r *http.Request) (any, error) {
	list, err := s.tagger().ListProviders(r.Context())
	if err != nil {
		return nil, msgErr{code: 502, msg: err.Error()}
	}
	return object{"providers": list}, nil
}

func (s Server) aiStatus(r *http.Request) (any, error) {
	return s.tagger().Status(r.Context())
}

func (s Server) aiModels(r *http.Request) (any, error) {
	models, err := s.tagger().ListModelsFor(r.Context(), r.URL.Query().Get("provider_id"))
	if err != nil {
		return nil, msgErr{code: 502, msg: err.Error()}
	}
	if models == nil {
		models = []string{}
	}
	return object{"models": models}, nil
}

func (s Server) aiTest(r *http.Request) (any, error) {
	var req struct {
		ProviderID string `json:"provider_id"`
		Model      string `json:"model"`
	}
	if r.ContentLength > 0 {
		if err := read(r, &req); err != nil {
			return nil, err
		}
	}
	t := s.tagger()
	pid := req.ProviderID
	model := req.Model
	if pid == "" {
		if cur, err := t.LoadSettings(r.Context()); err == nil {
			pid = cur.ProviderID
			if model == "" {
				model = cur.Model
			}
		}
	}
	if pid != "" && t.Gateway != nil && t.Gateway.Configured() {
		res, err := t.Gateway.TestProvider(r.Context(), pid, model)
		if err != nil {
			return nil, msgErr{code: 502, msg: err.Error()}
		}
		names := make([]string, 0, len(res.Models))
		for _, m := range res.Models {
			names = append(names, m.ID)
		}
		return object{
			"ok":         res.OK,
			"message":    res.Message,
			"models":     names,
			"count":      res.ModelCount,
			"elapsed_ms": res.LatencyMS,
		}, nil
	}
	start := time.Now()
	models, err := t.ListModelsFor(r.Context(), pid)
	if err != nil {
		return nil, msgErr{code: 502, msg: err.Error()}
	}
	if models == nil {
		models = []string{}
	}
	return object{
		"ok":         true,
		"models":     models,
		"count":      len(models),
		"elapsed_ms": time.Since(start).Milliseconds(),
	}, nil
}

func (s Server) aiRun(r *http.Request) (any, error) {
	var req struct {
		IncludeSkipped bool `json:"include_skipped"`
		OnlyUntagged   bool `json:"only_untagged"`
		Limit          int  `json:"limit"`
	}
	if r.ContentLength > 0 {
		if err := read(r, &req); err != nil {
			return nil, err
		}
	}
	if !req.IncludeSkipped && !req.OnlyUntagged {
		req.OnlyUntagged = true
	}
	queued, err := s.tagger().StartBatch(req.IncludeSkipped, req.OnlyUntagged, req.Limit)
	if err != nil {
		return nil, msgErr{code: 400, msg: err.Error()}
	}
	return object{"queued": queued}, nil
}

func (s Server) runRules(r *http.Request) (any, error) {
	var req struct {
		IncludeManual bool `json:"include_manual"`
	}
	if r.ContentLength > 0 {
		if err := read(r, &req); err != nil {
			return nil, err
		}
	}
	scanned, updated, err := s.tagger().RunRules(r.Context(), req.IncludeManual)
	if err != nil {
		return nil, err
	}
	return object{"scanned": scanned, "updated": updated}, nil
}
