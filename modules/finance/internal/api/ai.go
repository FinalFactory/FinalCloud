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

func (s Server) aiStatus(r *http.Request) (any, error) {
	return s.tagger().Status(r.Context())
}

func (s Server) aiModels(r *http.Request) (any, error) {
	models, err := s.tagger().ListModels(r.Context())
	if err != nil {
		return nil, msgErr{code: 502, msg: err.Error()}
	}
	if models == nil {
		models = []string{}
	}
	return object{"models": models}, nil
}

func (s Server) aiTest(r *http.Request) (any, error) {
	start := time.Now()
	models, err := s.tagger().ListModels(r.Context())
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
