// Package teststore implements the Desk repository in memory for offline tests.
package teststore

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
)

type Memory struct {
	mu   sync.Mutex
	data state
}
type state struct {
	People     map[string]db.Contact
	Links      map[string]db.Identity
	Threads    map[string]db.Conversation
	Timeline   []db.Message
	Intake     map[string]db.Rule
	Replies    map[string]db.Canned
	Settings   json.RawMessage
	NextTicket int64
}

func New() *Memory {
	return &Memory{data: state{People: map[string]db.Contact{}, Links: map[string]db.Identity{}, Threads: map[string]db.Conversation{}, Intake: map[string]db.Rule{}, Replies: map[string]db.Canned{}, Settings: json.RawMessage("{}"), NextTicket: 1001}}
}
func (m *Memory) View(ctx context.Context, f func(db.Queries) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return f(&m.data)
}
func (m *Memory) Update(ctx context.Context, f func(db.Queries) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var copy state
	raw, e := json.Marshal(m.data)
	if e != nil {
		return e
	}
	if e = json.Unmarshal(raw, &copy); e != nil {
		return e
	}
	if e = f(&copy); e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	m.data = copy
	return nil
}
func lookup[T any](m map[string]T, id string) (T, error) {
	v, ok := m[id]
	if !ok {
		return v, db.ErrMissing
	}
	return v, nil
}
func (s *state) Contact(id string) (db.Contact, error) { return lookup(s.People, id) }
func contains(s, term string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(term))
}
func (s *state) matches(p db.Contact, term string) bool {
	if contains(p.Name, term) {
		return true
	}
	for _, i := range s.Links {
		if i.ContactID == p.ID && contains(i.External, term) {
			return true
		}
	}
	return false
}
func (s *state) Contacts(term string) ([]db.Contact, error) {
	out := []db.Contact{}
	for _, p := range s.People {
		if s.matches(p, term) {
			out = append(out, p)
		}
	}
	return out, nil
}
func (s *state) SaveContact(p db.Contact) error { s.People[p.ID] = p; return nil }
func (s *state) Identities(id string) ([]db.Identity, error) {
	out := []db.Identity{}
	for _, i := range s.Links {
		if i.ContactID == id {
			out = append(out, i)
		}
	}
	return out, nil
}
func (s *state) Identity(ch, id string) (db.Identity, error) { return lookup(s.Links, ch+":"+id) }
func (s *state) Link(i db.Identity) error {
	if _, e := s.Identity(i.Channel, i.External); e == nil {
		return db.ErrConflict
	}
	s.Links[i.Channel+":"+i.External] = i
	return nil
}
func (s *state) UpdateIdentity(i db.Identity) error {
	s.Links[i.Channel+":"+i.External] = i
	return nil
}
func (s *state) Merge(target, source string) error {
	if target == source {
		return db.ErrInvalid
	}
	p, e := s.Contact(target)
	if e != nil {
		return e
	}
	other, e := s.Contact(source)
	if e != nil {
		return e
	}
	p.Notes = strings.TrimSpace(p.Notes + "\n" + other.Notes)
	for _, t := range other.Tags {
		if !slices.Contains(p.Tags, t) {
			p.Tags = append(p.Tags, t)
		}
	}
	s.People[target] = p
	for k, i := range s.Links {
		if i.ContactID == source {
			i.ContactID = target
			s.Links[k] = i
		}
	}
	for k, c := range s.Threads {
		if c.ContactID == source {
			c.ContactID = target
			s.Threads[k] = c
		}
	}
	delete(s.People, source)
	return nil
}
func (s *state) Conversation(id string) (db.Conversation, error) {
	c, e := lookup(s.Threads, id)
	c.Name = s.People[c.ContactID].Name
	return c, e
}
func (s *state) NextTicketNumber() (int64, error) {
	if s.NextTicket < 1001 {
		s.NextTicket = 1001
	}
	n := s.NextTicket
	s.NextTicket++
	return n, nil
}
func (s *state) List(f db.Filter) (db.Page, error) {
	page := db.Page{Counts: db.Counts(), Conversations: []db.Conversation{}}
	for id := range s.Threads {
		c, _ := s.Conversation(id)
		if f.Channel != "" && c.Channel != f.Channel || f.Tag != "" && !slices.Contains(c.Tags, f.Tag) || f.Contact != "" && c.ContactID != f.Contact {
			continue
		}
		ticketHit := (f.TicketNumber > 0 && c.TicketNumber == f.TicketNumber) || contains("#"+strconv.FormatInt(c.TicketNumber, 10), f.Query)
		if !ticketHit && !contains(c.Subject, f.Query) && !s.matches(s.People[c.ContactID], f.Query) && !slices.ContainsFunc(s.Timeline, func(m db.Message) bool { return m.ConversationID == id && contains(m.Body, f.Query) }) {
			continue
		}
		page.Counts[c.Status]++
		if f.Status == "" || f.Status == c.Status {
			page.Conversations = append(page.Conversations, c)
		}
	}
	rows := page.Conversations
	sort.Slice(rows, func(i, j int) bool { return rows[i].Last.After(rows[j].Last) })
	page.Conversations = rows[min(len(rows), f.Offset):min(len(rows), f.Offset+f.Limit)]
	return page, nil
}
func (s *state) Match(ch, contact, account string, ids []string, dm bool, subject string, ticketNum int64) (db.Conversation, error) {
	list, _ := s.List(db.Filter{Channel: ch, Limit: len(s.Threads)})
	if ticketNum > 0 {
		for _, c := range list.Conversations {
			if c.TicketNumber != ticketNum || c.ContactID != contact {
				continue
			}
			if ch == "discord" || c.Meta.Account == account {
				return c, nil
			}
		}
	}
	for _, id := range ids {
		for _, c := range list.Conversations {
			if ch == "discord" {
				if dm && c.Meta.DM && c.ContactID == contact && c.Meta.DiscordUser == account && c.Status != "closed" || !dm && c.Thread == id {
					return c, nil
				}
			} else if c.ContactID == contact && c.Meta.Account == account {
				if c.Thread == id || slices.ContainsFunc(s.Timeline, func(m db.Message) bool { return m.ConversationID == c.ID && m.Meta.Header == id }) {
					return c, nil
				}
			}
		}
	}
	if ch == "email" && subject != "" {
		for _, c := range list.Conversations {
			if c.ContactID == contact && c.Meta.Account == account && c.Meta.Normalized == subject && time.Since(c.Last) <= 30*24*time.Hour {
				return c, nil
			}
		}
	}
	return db.Conversation{}, db.ErrMissing
}
func (s *state) Due(t time.Time) ([]db.Conversation, error) {
	var out []db.Conversation
	for _, c := range s.Threads {
		if c.Until != nil && !c.Until.After(t) {
			out = append(out, c)
		}
	}
	return out, nil
}
func (s *state) SaveConversation(c db.Conversation) error { s.Threads[c.ID] = c; return nil }
func (s *state) Messages(id string) ([]db.Message, error) {
	out := []db.Message{}
	for _, m := range s.Timeline {
		if m.ConversationID == id {
			out = append(out, m)
		}
	}
	return out, nil
}
func (s *state) Message(id string) (db.Message, error) {
	for _, m := range s.Timeline {
		if m.ID == id {
			return m, nil
		}
	}
	return db.Message{}, db.ErrMissing
}
func (s *state) External(ch, id string) (db.Message, error) {
	for _, m := range s.Timeline {
		if m.Channel == ch && m.External == id && id != "" {
			return m, nil
		}
	}
	return db.Message{}, db.ErrMissing
}
func (s *state) AddMessage(m db.Message) error {
	if _, e := s.External(m.Channel, m.External); e == nil {
		return db.ErrConflict
	}
	s.Timeline = append(s.Timeline, m)
	return nil
}
func (s *state) Attachment(id string) (db.Attachment, error) {
	for _, m := range s.Timeline {
		for _, a := range m.Files {
			if a.ID == id {
				return a, nil
			}
		}
	}
	return db.Attachment{}, db.ErrMissing
}
func (s *state) Rules() ([]db.Rule, error) {
	out := []db.Rule{}
	for _, r := range s.Intake {
		out = append(out, r)
	}
	return out, nil
}
func (s *state) SetRule(r db.Rule) error {
	if r.Tags == nil {
		r.Tags = []string{}
	}
	for _, v := range s.Intake {
		if r.Kind == v.Kind && r.Value == v.Value {
			r.ID = v.ID
		}
	}
	s.Intake[r.ID] = r
	return nil
}
func (s *state) DeleteRule(id string) error { delete(s.Intake, id); return nil }
func (s *state) Canned() ([]db.Canned, error) {
	out := []db.Canned{}
	for _, c := range s.Replies {
		out = append(out, c)
	}
	return out, nil
}
func (s *state) SaveCanned(c db.Canned, create bool) error {
	for _, v := range s.Replies {
		if v.Shortcut == c.Shortcut && v.ID != c.ID {
			return db.ErrConflict
		}
	}
	if _, e := lookup(s.Replies, c.ID); e != nil && !create {
		return e
	}
	s.Replies[c.ID] = c
	return nil
}
func (s *state) DeleteCanned(id string) error       { delete(s.Replies, id); return nil }
func (s *state) Config() (json.RawMessage, error)   { return s.Settings, nil }
func (s *state) SaveConfig(v json.RawMessage) error { s.Settings = v; return nil }
