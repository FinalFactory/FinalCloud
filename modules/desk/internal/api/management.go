package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/discord"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/email"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

func profile(q db.Queries, id, exclude string) (object, error) {
	p, e := q.Contact(id)
	if e != nil {
		return nil, e
	}
	ids, e := q.Identities(id)
	if e != nil {
		return nil, e
	}
	page, e := q.List(db.Filter{Contact: id, Limit: 100})
	if e != nil {
		return nil, e
	}
	past := slices.DeleteFunc(page.Conversations, func(c db.Conversation) bool { return c.ID == exclude })
	return object{"contact": p, "identities": ids, "past_conversations": past}, nil
}
func (s Server) contacts(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	id := r.PathValue("id")
	store := s.Service.Store
	if id == "" {
		p, e := db.Read(ctx, store, func(q db.Queries) ([]db.Contact, error) { return q.Contacts(r.URL.Query().Get("q")) })
		return object{"contacts": p}, e
	}
	if r.Method == "GET" {
		return db.Read(ctx, store, func(q db.Queries) (object, error) { return profile(q, id, "") })
	}
	var b struct {
		Name  *string   `json:"display_name"`
		Notes *string   `json:"notes"`
		Tags  *[]string `json:"tags"`
	}
	if decode(w, r, &b) != nil {
		return nil, db.ErrInvalid
	}
	var p db.Contact
	e := store.Update(ctx, func(q db.Queries) error {
		var err error
		p, err = q.Contact(id)
		if err != nil {
			return err
		}
		if b.Name != nil {
			p.Name = strings.TrimSpace(*b.Name)
			if p.Name == "" {
				return db.ErrInvalid
			}
		}
		if b.Notes != nil {
			p.Notes = *b.Notes
		}
		if b.Tags != nil {
			p.Tags = *b.Tags
		}
		p.Updated = time.Now()
		return q.SaveContact(p)
	})
	return p, e
}
func (s Server) merge(w http.ResponseWriter, r *http.Request) (any, error) {
	var b struct {
		Source string `json:"source_contact_id"`
	}
	target := r.PathValue("id")
	if decode(w, r, &b) != nil || b.Source == "" || b.Source == target {
		return nil, db.ErrInvalid
	}
	return object{"id": target}, s.Service.Store.Update(r.Context(), func(q db.Queries) error { return q.Merge(target, b.Source) })
}
func (s Server) link(w http.ResponseWriter, r *http.Request) (any, error) {
	var b struct {
		Channel  string `json:"channel"`
		External string `json:"external_id"`
		Handle   string `json:"display_handle"`
	}
	if decode(w, r, &b) != nil {
		return nil, db.ErrInvalid
	}
	switch b.Channel {
	case "email":
		b.External = email.Address(b.External)
		if b.External == "" {
			return nil, db.ErrInvalid
		}
	case "discord":
		if !discord.ID.MatchString(b.External) {
			return nil, db.ErrInvalid
		}
	default:
		return nil, db.ErrInvalid
	}
	if b.Handle == "" {
		b.Handle = b.External
	}
	i := db.Identity{ID: uuid.NewString(), ContactID: r.PathValue("id"), Channel: b.Channel, External: b.External, Handle: b.Handle, Metadata: map[string]any{}, Created: time.Now()}
	return i, s.Service.Store.Update(r.Context(), func(q db.Queries) error {
		if _, e := q.Contact(i.ContactID); e != nil {
			return e
		}
		return q.Link(i)
	})
}
func (s Server) settings(w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Method == "PUT" {
		old := s.Settings.Get()
		v := old
		if e := decode(w, r, &v); e != nil {
			return nil, e
		}
		if e := s.Settings.Save(r.Context(), v); e != nil {
			return nil, e
		}
		if old.Discord.Enabled != v.Discord.Enabled || old.Discord.AllowDMs != v.Discord.AllowDMs || old.Discord.Archive != v.Discord.Archive || v.Discord.Token != "" {
			s.Discord.Reconnect()
		}
	}
	return object{"settings": s.Settings.Get(), "discord_status": s.Discord.Status(), "admin": sdk.ClaimsFromContext(r.Context()).IsAdmin()}, nil
}
func (s Server) reconnect(_ http.ResponseWriter, r *http.Request) (any, error) {
	s.Discord.Reconnect()
	return object{"reconnecting": true}, nil
}
func (s Server) sources(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.Mail.Sources(r.Context())
}
func (s Server) importMail(w http.ResponseWriter, r *http.Request) (any, error) {
	var v struct {
		ID string `json:"message_id"`
	}
	if decode(w, r, &v) != nil || v.ID == "" {
		return nil, db.ErrInvalid
	}
	raw, _ := json.Marshal(v)
	return object{"processed": true}, s.Mail.Handle(r.Context(), sdk.SubjectMailReceived, raw, true)
}
func (s Server) rules(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	store := s.Service.Store
	if r.Method == "GET" {
		items, e := db.Read(ctx, store, db.Queries.Rules)
		return object{"rules": items}, e
	}
	if r.Method == "DELETE" {
		return object{"deleted": true}, store.Update(ctx, func(q db.Queries) error { return q.DeleteRule(r.PathValue("id")) })
	}
	b := db.Rule{Enabled: true}
	if e := decode(w, r, &b); e != nil {
		return nil, e
	}
	b.ID = uuid.NewString()
	b.Created = time.Now()
	b.Value = strings.TrimSpace(b.Value)
	switch b.Kind {
	case "email_alias", "email_blocklist_sender":
		b.Value = email.Address(b.Value)
	case "email_blocklist_domain":
		b.Value = strings.ToLower(strings.TrimPrefix(b.Value, "@"))
		if strings.ContainsAny(b.Value, " @/") {
			return nil, db.ErrInvalid
		}
	case "discord_channel":
		if !discord.ID.MatchString(b.Value) {
			return nil, db.ErrInvalid
		}
	case "email_mailbox", "email_label":
	default:
		return nil, db.ErrInvalid
	}
	if b.Value == "" || len(b.Value) > 512 {
		return nil, db.ErrInvalid
	}
	if b.Tags == nil {
		b.Tags = []string{}
	}
	cleaned := make([]string, 0, len(b.Tags))
	seen := map[string]bool{}
	for _, t := range b.Tags {
		t = strings.TrimSpace(t)
		if t == "" || len([]rune(t)) > 48 {
			continue
		}
		k := strings.ToLower(t)
		if !seen[k] {
			seen[k] = true
			cleaned = append(cleaned, t)
		}
	}
	b.Tags = cleaned
	e := store.Update(ctx, func(q db.Queries) error {
		if e := q.SetRule(b); e != nil {
			return e
		}
		items, e := q.Rules()
		for _, v := range items {
			if v.Kind == b.Kind && v.Value == b.Value {
				b = v
				break
			}
		}
		return e
	})
	return b, e
}

var shortcut = regexp.MustCompile(`^/[[:alnum:]_-]{1,60}$`)

func (s Server) canned(w http.ResponseWriter, r *http.Request) (any, error) {
	ctx := r.Context()
	store := s.Service.Store
	if r.Method == "GET" {
		items, e := db.Read(ctx, store, db.Queries.Canned)
		return object{"responses": items}, e
	}
	id := r.PathValue("id")
	if r.Method == "DELETE" {
		return object{"deleted": true}, store.Update(ctx, func(q db.Queries) error { return q.DeleteCanned(id) })
	}
	var c db.Canned
	if decode(w, r, &c) != nil || !shortcut.MatchString(c.Shortcut) || strings.TrimSpace(c.Title) == "" || strings.TrimSpace(c.Body) == "" {
		return nil, db.ErrInvalid
	}
	create := r.Method == "POST"
	if create {
		id = uuid.NewString()
	}
	c.ID = id
	c.Updated = time.Now()
	c.Created = c.Updated
	return c, store.Update(ctx, func(q db.Queries) error { return q.SaveCanned(c, create) })
}
