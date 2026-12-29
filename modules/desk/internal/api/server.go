package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/finalfactory/finalcloud/modules/desk/internal/ai"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/discord"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/email"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	"github.com/finalfactory/finalcloud/modules/desk/internal/ui"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/finalfactory/finalcloud/sdk/go/moduleui"
)

type Server struct {
	Service  *channel.IngestService
	Mail     *email.Adapter
	Discord  *discord.Adapter
	Settings *config.Manager
	AI       *sdk.AIClient
}
type object = map[string]any
type handler func(http.ResponseWriter, *http.Request) (any, error)

func (s Server) Routes(keys *sdk.PublicKeyProvider) http.Handler {
	mux := http.NewServeMux()
	moduleui.Mount(mux, ui.Assets)
	for pattern, fn := range map[string]handler{
		"GET /healthz": func(http.ResponseWriter, *http.Request) (any, error) { return object{"status": "ok"}, nil },
		"GET /widget":  s.widget, "GET /search": s.search,
		"GET /conversations": s.list, "GET /conversations/{id}": s.detail, "PATCH /conversations/{id}": s.patch,
		"POST /conversations/{id}/messages": s.send, "POST /conversations/{id}/spam": s.spam,
		"GET /attachments/{id}": s.download,
		"GET /contacts":         s.contacts, "GET /contacts/{id}": s.contacts, "PATCH /contacts/{id}": s.contacts,
		"POST /contacts/{id}/merge": s.merge, "POST /contacts/{id}/identities": s.link,
		"GET /settings": s.settings, "PUT /settings": s.settings, "GET /mail-sources": s.sources,
		"GET /intake-rules": s.rules, "POST /intake-rules": s.rules, "DELETE /intake-rules/{id}": s.rules,
		"GET /canned-responses": s.canned, "POST /canned-responses": s.canned, "PUT /canned-responses/{id}": s.canned, "DELETE /canned-responses/{id}": s.canned,
		"POST /discord/reconnect": s.reconnect, "POST /mail/import": s.importMail,
		"GET /ai/providers": s.aiProviders, "GET /ai/models": s.models, "POST /ai/test": s.testAI,
		"POST /conversations/{id}/ai/summarize": s.assist, "POST /messages/{id}/ai/translate": s.assist, "POST /conversations/{id}/ai/draft": s.assist,
	} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(pattern, "/ai/") && sdk.ClaimsFromContext(r.Context()).Subject == "" {
				http.Error(w, `{"error":"user required"}`, 403)
				return
			}
			if (pattern == "PUT /settings" || pattern == "POST /discord/reconnect") && !sdk.ClaimsFromContext(r.Context()).IsAdmin() {
				http.Error(w, `{"error":"admin required"}`, 403)
				return
			}
			res, e := fn(w, r)
			if e != nil {
				code := 502
				msg := "Desk operation failed"
				switch {
				case errors.Is(e, db.ErrInvalid):
					code = 400
					msg = e.Error()
				case errors.Is(e, db.ErrMissing):
					code = 404
					msg = "Not found"
				case errors.Is(e, db.ErrConflict):
					code = 409
					msg = "Already exists"
				default:
					log.Printf("Desk %s: %v", pattern, e)
				}
				w.WriteHeader(code)
				res = object{"error": msg}
			}
			if res != nil {
				json.NewEncoder(w).Encode(res)
			}
		})
	}
	return sdk.RequireModuleEd25519(keys, "core.desk", sdk.ServiceRoutes(mux, nil))
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	if err := sdk.DecodeJSON(w, r, 1<<20, v); err != nil {
		return db.ErrInvalid
	}
	return nil
}
func (s Server) page(ctx context.Context, f db.Filter) (db.Page, error) {
	return db.Read(ctx, s.Service.Store, func(q db.Queries) (db.Page, error) { return q.List(f) })
}
func (s Server) list(_ http.ResponseWriter, r *http.Request) (any, error) {
	v := r.URL.Query()
	n, _ := strconv.Atoi(v.Get("limit"))
	if n <= 0 {
		n = 60
	}
	off, _ := strconv.Atoi(v.Get("offset"))
	q := v.Get("q")
	ticketNum := channel.ExtractSearchTicketNumber(s.Settings.Get().AutoReply.TicketPrefix, q)
	return s.page(r.Context(), db.Filter{Status: v.Get("status"), Channel: v.Get("channel"), Tag: v.Get("tag"), Query: q, TicketNumber: ticketNum, Limit: min(n, 200), Offset: max(0, off)})
}
func (s Server) search(_ http.ResponseWriter, r *http.Request) (any, error) {
	term := strings.TrimSpace(r.URL.Query().Get("q"))
	out := sdk.SearchResponse{Query: term, Results: []sdk.SearchResult{}}
	if term == "" {
		return out, nil
	}
	prefix := s.Settings.Get().AutoReply.TicketPrefix
	ticketNum := channel.ExtractSearchTicketNumber(prefix, term)
	page, e := s.page(r.Context(), db.Filter{Query: term, TicketNumber: ticketNum, Limit: 30})
	if e != nil {
		return nil, e
	}
	for _, c := range page.Conversations {
		title := c.Subject
		if tid := channel.FormatTicket(prefix, c.TicketNumber); tid != "" {
			title = tid + " · " + title
		}
		out.Results = append(out.Results, sdk.SearchResult{ModuleID: "core.desk", ItemID: c.ID, Title: title, Subtitle: c.Name, Snippet: c.Preview, DeepLink: "finalcloud://desk/conv/" + c.ID, Timestamp: c.Last, Score: 1})
	}
	contacts, e := db.Read(r.Context(), s.Service.Store, func(q db.Queries) ([]db.Contact, error) { return q.Contacts(term) })
	if e != nil {
		return nil, e
	}
	for _, p := range contacts[:min(len(contacts), 10)] {
		out.Results = append(out.Results, sdk.SearchResult{ModuleID: "core.desk", ItemID: p.ID, Title: p.Name, Subtitle: "Contact", DeepLink: "finalcloud://desk/contact/" + p.ID, Timestamp: p.Updated, Score: 0.8})
	}
	return out, nil
}
func (s Server) widget(_ http.ResponseWriter, r *http.Request) (any, error) {
	p, e := s.page(r.Context(), db.Filter{Status: "open", Limit: 3})
	if e != nil {
		return nil, e
	}
	st := s.Discord.Status()
	w := sdk.ModuleWidget{ModuleID: "core.desk", Title: "Desk", Icon: "headphones", Status: "ok", StatusText: "Discord · " + st.State, ActionPath: "/m/core.desk/ui/", ActionLabel: "Open Desk", UpdatedAt: time.Now()}
	for _, k := range []string{"open", "waiting", "snoozed"} {
		w.Metrics = append(w.Metrics, sdk.WidgetMetric{Label: strings.ToUpper(k[:1]) + k[1:], Value: strconv.Itoa(p.Counts[k])})
	}
	recent := []object{}
	for _, c := range p.Conversations {
		recent = append(recent, object{"title": c.Subject, "contact": c.Name, "deep_link": "finalcloud://desk/conv/" + c.ID})
	}
	if len(p.Conversations) > 0 {
		w.Summary = p.Conversations[0].Name + " · " + p.Conversations[0].Subject
	}
	return struct {
		sdk.ModuleWidget
		Recent  []object              `json:"recent"`
		Discord channel.AdapterStatus `json:"discord"`
	}{w, recent, st}, nil
}
func (s Server) detail(_ http.ResponseWriter, r *http.Request) (any, error) {
	return db.Read(r.Context(), s.Service.Store, func(q db.Queries) (object, error) {
		c, e := q.Conversation(r.PathValue("id"))
		if e != nil {
			return nil, e
		}
		d, e := profile(q, c.ContactID, c.ID)
		if e != nil {
			return nil, e
		}
		d["conversation"] = c
		d["messages"], e = q.Messages(c.ID)
		return d, e
	})
}
func (s Server) patch(w http.ResponseWriter, r *http.Request) (any, error) {
	var p channel.Patch
	if e := decode(w, r, &p); e != nil {
		return nil, e
	}
	return s.Service.Patch(r.Context(), r.PathValue("id"), p)
}
func (s Server) spam(w http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		Domain bool `json:"domain"`
	}
	if r.ContentLength != 0 && decode(w, r, &p) != nil {
		return nil, db.ErrInvalid
	}
	return object{"muted": true}, s.Service.Spam(r.Context(), r.PathValue("id"), p.Domain, func(ctx context.Context, msgID string) error {
		return s.Mail.Flag(ctx, msgID)
	}, func(ctx context.Context, kind, value string) error {
		return s.Mail.BlockSpam(ctx, kind, value)
	})
}
func (s Server) send(w http.ResponseWriter, r *http.Request) (any, error) {
	var b struct {
		Type  string         `json:"type"`
		Text  string         `json:"body_text"`
		Files []channel.File `json:"attachments"`
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, channel.MaxFilesSize+(1<<20))
		reader, e := r.MultipartReader()
		if e != nil {
			return nil, db.ErrInvalid
		}
		left := int64(channel.MaxFilesSize)
		for {
			p, e := reader.NextPart()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, db.ErrInvalid
			}
			if p.FileName() != "" {
				data, e := channel.ReadFile(p, left)
				if e != nil {
					return nil, db.ErrInvalid
				}
				left -= int64(len(data))
				b.Files = append(b.Files, channel.File{Filename: p.FileName(), ContentType: p.Header.Get("Content-Type"), Data: data})
			} else {
				data, e := channel.ReadFile(p, 100000)
				if e != nil {
					return nil, db.ErrInvalid
				}
				switch p.FormName() {
				case "type":
					b.Type = string(data)
				case "body_text":
					b.Text = string(data)
				default:
					return nil, db.ErrInvalid
				}
			}
		}
	} else if sdk.DecodeJSON(w, r, 29<<20, &b) != nil {
		return nil, db.ErrInvalid
	}
	return s.Service.Send(r.Context(), r.PathValue("id"), b.Type, b.Text, sdk.ClaimsFromContext(r.Context()).Subject, b.Files)
}
func (s Server) download(w http.ResponseWriter, r *http.Request) (any, error) {
	a, e := db.Read(r.Context(), s.Service.Store, func(q db.Queries) (db.Attachment, error) { return q.Attachment(r.PathValue("id")) })
	if e != nil {
		return nil, e
	}
	f, e := s.Service.Blobs.Open(a.SHA)
	if e != nil {
		return nil, db.ErrMissing
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, e := f.Read(buf)
	if e != nil {
		return nil, e
	}
	if _, e = f.Seek(0, 0); e != nil {
		return nil, e
	}
	ct := http.DetectContentType(buf[:n])
	disp := "attachment"
	if slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, ct) {
		disp = "inline"
	} else {
		ct = "application/octet-stream"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": a.Filename}))
	w.Header().Set("Content-Type", ct)
	http.ServeContent(w, r, a.Filename, a.Created, f)
	return nil, nil
}
func (s Server) aiProviders(_ http.ResponseWriter, r *http.Request) (any, error) {
	if s.AI == nil || !s.AI.Configured() {
		return object{"providers": []sdk.AIProvider{}}, nil
	}
	list, err := s.AI.ListProviders(r.Context())
	if err != nil {
		return nil, err
	}
	return object{"providers": list}, nil
}
func (s Server) models(_ http.ResponseWriter, r *http.Request) (any, error) {
	models, e := (ai.Client{Config: s.Settings, Gateway: s.AI}).ModelsFor(r.Context(), r.URL.Query().Get("provider_id"))
	return object{"models": models, "ok": e == nil}, e
}
func (s Server) testAI(w http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		ProviderID string `json:"provider_id"`
		Model      string `json:"model"`
	}
	if r.ContentLength != 0 && decode(w, r, &in) != nil {
		return nil, db.ErrInvalid
	}
	res, e := (ai.Client{Config: s.Settings, Gateway: s.AI}).Test(r.Context(), in.ProviderID, in.Model)
	if e != nil {
		return nil, e
	}
	names := make([]string, 0, len(res.Models))
	for _, m := range res.Models {
		names = append(names, m.ID)
	}
	return object{
		"ok":         res.OK,
		"message":    res.Message,
		"latency_ms": res.LatencyMS,
		"models":     names,
		"count":      res.ModelCount,
	}, nil
}
func (s Server) assist(w http.ResponseWriter, r *http.Request) (any, error) {
	var in ai.Request
	if r.ContentLength != 0 && decode(w, r, &in) != nil {
		return nil, db.ErrInvalid
	}
	task := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	id := r.PathValue("id")
	msgs, e := db.Read(r.Context(), s.Service.Store, func(q db.Queries) ([]db.Message, error) {
		if task == "translate" {
			m, err := q.Message(id)
			return []db.Message{m}, err
		}
		if _, err := q.Conversation(id); err != nil {
			return nil, err
		}
		return q.Messages(id)
	})
	if e != nil {
		return nil, e
	}
	return (ai.Client{Config: s.Settings, Gateway: s.AI}).Assist(r.Context(), task, in, msgs)
}
