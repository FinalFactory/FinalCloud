package channel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

type AdapterStatus struct {
	State string `json:"state"`
	User  string `json:"user,omitempty"`
}
type OutboundResult struct{ ExternalID, Header string }
type ChannelAdapter interface {
	Name() string
	SendOutbound(context.Context, db.Conversation, db.Message, []File) (OutboundResult, error)
	OnConversationClosed(context.Context, db.Conversation) error
	Status() AdapterStatus
}
type IngestService struct {
	Store    db.Store
	Blobs    Blobs
	Config   *config.Manager
	Adapters map[string]ChannelAdapter
	Publish  func(string, any)
}
type Incoming struct {
	Channel, External, Name, Handle, Identity, Avatar string
	Body, Raw, Subject, Thread                        string
	MatchIDs, Tags                                    []string
	TicketNumber                                      int64
	Meta                                              db.Meta
	Files                                             []File
	Created                                           time.Time
	// A thread creation can precede its starter message.
	ThreadOnly bool
}

// MergeTags appends non-empty tags without case-insensitive duplicates.
func MergeTags(existing, extra []string) ([]string, bool) {
	out := make([]string, 0, len(existing)+len(extra))
	seen := make(map[string]bool, len(existing)+len(extra))
	for _, t := range existing {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	changed := false
	for _, t := range extra {
		t = strings.TrimSpace(t)
		if t == "" || len([]rune(t)) > 48 {
			continue
		}
		k := strings.ToLower(t)
		if !seen[k] {
			seen[k] = true
			out = append(out, t)
			changed = true
		}
	}
	return out, changed
}

func (s *IngestService) emit(topic string, c db.Conversation, messageID string) {
	if s.Publish != nil {
		s.Publish(topic, map[string]string{"conversation_id": c.ID, "message_id": messageID, "status": c.Status})
	}
}
func (s *IngestService) notify(c db.Conversation, reminder bool) {
	if s.Publish == nil {
		return
	}
	title := map[string]string{"email": "Email", "discord": "Discord"}[c.Channel] + " · " + c.Name
	body := c.Subject
	if body == "" {
		body = c.Preview
	}
	if reminder {
		body = "Snooze ended · " + body
	}
	s.Publish(sdk.SubjectNotifyPush, sdk.PushNotificationEvent{ModuleID: "core.desk", Title: title, Body: sdk.TruncateRunes(body, 160), DeepLink: "finalcloud://desk/conv/" + c.ID, Priority: "high"})
}
func (s *IngestService) autoReplyConfig() (prefix string, emailOn, discordOn, selfCloseOn bool, welcome, closeConfirm string) {
	if s.Config == nil {
		return "#", false, false, true, "", ""
	}
	ar := s.Config.Get().AutoReply
	if ar.TicketPrefix == "" {
		ar.TicketPrefix = "#"
	}
	return ar.TicketPrefix, ar.EmailEnabled, ar.DiscordEnabled, ar.SelfCloseEnabled, ar.Message, ar.CloseConfirmation
}

func (s *IngestService) sendAutoMessage(ctx context.Context, c db.Conversation, body string) {
	body = strings.TrimSpace(body)
	if body == "" {
		return
	}
	a := s.Adapters[c.Channel]
	if a == nil {
		return
	}
	m := db.Message{
		ID:             uuid.NewString(),
		ConversationID: c.ID,
		Direction:      "outbound",
		Channel:        c.Channel,
		Name:           "Auto-reply",
		Handle:         "auto-reply",
		Body:           body,
		Raw:            body,
		Meta:           db.Meta{AutoReply: true},
		Created:        time.Now().UTC(),
	}
	res, err := a.SendOutbound(ctx, c, m, nil)
	if err != nil {
		log.Printf("Desk auto-reply %s (%s): %v", c.ID, c.Channel, err)
		return
	}
	m.External = res.ExternalID
	m.Meta.Header = res.Header
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err = s.Store.Update(save, func(q db.Queries) error {
		var e error
		c, e = q.Conversation(c.ID)
		if e != nil {
			return e
		}
		if e = q.AddMessage(m); e != nil {
			return e
		}
		if !m.Created.Before(c.Last) {
			c.Preview = preview(m)
			c.Last = m.Created
		}
		c.Updated = time.Now()
		return q.SaveConversation(c)
	})
	if err != nil {
		log.Printf("Desk auto-reply record %s: %v", c.ID, err)
		return
	}
	s.emit(sdk.SubjectDeskMessageAdded, c, m.ID)
	s.emit(sdk.SubjectDeskConversationUpdated, c, m.ID)
}

func (s *IngestService) Ingest(ctx context.Context, in Incoming) (string, error) {
	id, _, err := s.IngestWithStatus(ctx, in)
	return id, err
}
func (s *IngestService) IngestWithStatus(ctx context.Context, in Incoming) (string, bool, error) {
	if in.Identity == "" || (!in.ThreadOnly && in.External == "") {
		return "", false, db.ErrInvalid
	}
	now := time.Now().UTC()
	if in.Created.IsZero() || in.Created.After(now) {
		in.Created = now
	}
	prefix, emailAuto, discordAuto, selfCloseOn, welcomeTmpl, closeTmpl := s.autoReplyConfig()
	isCloseCmd := false
	var closeTicket int64
	if !in.ThreadOnly && selfCloseOn {
		isCloseCmd, closeTicket = ParseSelfClose(prefix, in.Subject, in.Body)
	}
	ticketNum := in.TicketNumber
	if ticketNum == 0 && closeTicket > 0 {
		ticketNum = closeTicket
	}
	if ticketNum == 0 {
		ticketNum = ExtractTicketNumber(prefix, in.Subject, in.Body)
	}
	m := db.Message{ID: uuid.NewString(), Direction: "inbound", Channel: in.Channel, Name: in.Name, Handle: in.Handle, Body: sdk.CleanUTF8(in.Body), Raw: sdk.CleanUTF8(in.Raw), External: in.External, Meta: in.Meta, Created: in.Created}
	if m.Raw == "" {
		m.Raw = m.Body
	}
	if err := s.Blobs.Save(&m, in.Files); err != nil {
		return "", false, err
	}
	var c db.Conversation
	var created, added, isSelfClose, selfClosed, shouldAutoReply bool
	err := s.Store.Update(ctx, func(q db.Queries) error {
		if !in.ThreadOnly {
			old, e := q.External(in.Channel, in.External)
			if e == nil {
				c.ID = old.ConversationID
				return nil
			}
			if !errors.Is(e, db.ErrMissing) {
				return e
			}
		}
		identity, e := q.Identity(in.Channel, in.Identity)
		if errors.Is(e, db.ErrMissing) {
			p := db.Contact{ID: uuid.NewString(), Name: in.Name, Avatar: in.Avatar, Tags: []string{}, Created: now, Updated: now}
			if e = q.SaveContact(p); e != nil {
				return e
			}
			identity = db.Identity{ID: uuid.NewString(), ContactID: p.ID, Channel: in.Channel, External: in.Identity, Handle: in.Handle, Avatar: in.Avatar, Created: now, Metadata: map[string]any{}}
			if e = q.Link(identity); e != nil {
				return e
			}
		} else if e != nil {
			return e
		} else if !in.ThreadOnly && in.Channel == "discord" && identity.Handle != in.Handle {
			// THREAD_CREATE carries only the owner's snowflake. Resolve the name
			// on the first authored message and preserve operator edits thereafter.
			if identity.Handle == "@"+in.Identity {
				p, err := q.Contact(identity.ContactID)
				if err != nil {
					return err
				}
				if p.Name == in.Identity {
					p.Name = in.Name
					if err = q.SaveContact(p); err != nil {
						return err
					}
				}
			}
			identity.Handle = in.Handle
			if e = q.UpdateIdentity(identity); e != nil {
				return e
			}
		}
		account := in.Meta.Account
		if in.Meta.DM {
			account = in.Meta.DiscordUser
		}
		c, e = q.Match(in.Channel, identity.ContactID, account, in.MatchIDs, in.Meta.DM, in.Meta.Normalized, ticketNum)
		if errors.Is(e, db.ErrMissing) {
			p, err := q.Contact(identity.ContactID)
			if err != nil {
				return err
			}
			num, err := q.NextTicketNumber()
			if err != nil {
				return err
			}
			created = true
			c = db.Conversation{ID: uuid.NewString(), TicketNumber: num, ContactID: p.ID, Name: p.Name, Channel: in.Channel, Thread: in.Thread, Meta: in.Meta, Subject: in.Subject, Tags: []string{}, Created: now, Last: in.Created}
		} else if e != nil {
			return e
		} else if in.ThreadOnly {
			return nil
		}
		wasClosed := !created && c.Status == "closed"
		wasAutoReplied := c.Meta.AutoReplied
		isSelfClose = isCloseCmd && !created && !in.ThreadOnly && identity.ContactID == c.ContactID
		channelAutoOn := (in.Channel == "email" && emailAuto) || (in.Channel == "discord" && discordAuto)
		if !in.ThreadOnly && !isSelfClose && !wasAutoReplied && channelAutoOn && strings.TrimSpace(welcomeTmpl) != "" && (created || c.Preview == "") {
			shouldAutoReply = true
			wasAutoReplied = true
		}
		if isSelfClose {
			c.Status = "closed"
			c.Until = nil
			c.Unread = 0
			selfClosed = !wasClosed
		} else {
			c.Status = "open"
			c.Until = nil
		}
		c.Updated = now
		if len(in.Tags) > 0 {
			c.Tags, _ = MergeTags(c.Tags, in.Tags)
		}
		if !in.ThreadOnly {
			if !in.Created.Before(c.Last) || c.Preview == "" {
				c.Meta = in.Meta
				c.Last = in.Created
				c.Preview = preview(m)
			}
			if !isSelfClose {
				c.Unread++
			}
			m.ConversationID = c.ID
			added = true
		}
		c.Meta.AutoReplied = wasAutoReplied
		if e = q.SaveConversation(c); e != nil {
			return e
		}
		if added {
			return q.AddMessage(m)
		}
		return nil
	})
	if err != nil {
		return "", false, err
	}
	if created {
		s.emit(sdk.SubjectDeskConversationCreated, c, "")
	} else if added {
		s.emit(sdk.SubjectDeskConversationUpdated, c, m.ID)
	}
	if added {
		s.emit(sdk.SubjectDeskMessageAdded, c, m.ID)
	}
	if (created || added) && !isSelfClose {
		s.notify(c, false)
	}
	if selfClosed {
		if a := s.Adapters[c.Channel]; a != nil {
			if err := a.OnConversationClosed(ctx, c); err != nil {
				log.Printf("Desk self-close hook %s: %v", c.ID, err)
			}
		}
		if body := RenderTemplate(closeTmpl, prefix, c); body != "" {
			s.sendAutoMessage(ctx, c, body)
		}
	} else if shouldAutoReply {
		if body := RenderTemplate(welcomeTmpl, prefix, c); body != "" {
			s.sendAutoMessage(ctx, c, body)
		}
	}
	return c.ID, created, nil
}

// CloseByCustomer closes a conversation triggered directly by the customer (e.g. Discord Close button).
func (s *IngestService) CloseByCustomer(ctx context.Context, id string, sendConfirm bool) (db.Conversation, bool, error) {
	var c db.Conversation
	var note db.Message
	var changed bool
	err := s.Store.Update(ctx, func(q db.Queries) error {
		var e error
		c, e = q.Conversation(id)
		if e != nil {
			return e
		}
		if c.Status == "closed" {
			return nil
		}
		now := time.Now().UTC()
		c.Status = "closed"
		c.Until = nil
		c.Unread = 0
		c.Updated = now
		note = db.Message{
			ID:             uuid.NewString(),
			ConversationID: c.ID,
			Direction:      "note",
			Channel:        "internal",
			Name:           c.Name,
			Handle:         "customer",
			Body:           "Ticket closed by customer.",
			Raw:            "Ticket closed by customer.",
			Created:        now,
		}
		if e = q.AddMessage(note); e != nil {
			return e
		}
		changed = true
		return q.SaveConversation(c)
	})
	if err != nil || !changed {
		return c, changed, err
	}
	s.emit(sdk.SubjectDeskMessageAdded, c, note.ID)
	s.emit(sdk.SubjectDeskConversationUpdated, c, note.ID)
	if a := s.Adapters[c.Channel]; a != nil {
		if e := a.OnConversationClosed(ctx, c); e != nil {
			log.Printf("Desk customer-close hook %s: %v", c.ID, e)
		}
	}
	if sendConfirm {
		prefix, _, _, _, _, closeTmpl := s.autoReplyConfig()
		if body := RenderTemplate(closeTmpl, prefix, c); body != "" {
			s.sendAutoMessage(ctx, c, body)
		}
	}
	return c, true, nil
}
func (s *IngestService) AddTags(ctx context.Context, id string, tags ...string) (db.Conversation, bool, error) {
	var c db.Conversation
	var changed bool
	err := s.Store.Update(ctx, func(q db.Queries) error {
		var e error
		c, e = q.Conversation(id)
		if e != nil {
			return e
		}
		c.Tags, changed = MergeTags(c.Tags, tags)
		if !changed {
			return nil
		}
		c.Updated = time.Now()
		return q.SaveConversation(c)
	})
	if err == nil && changed {
		s.emit(sdk.SubjectDeskConversationUpdated, c, "")
	}
	return c, changed, err
}
func preview(m db.Message) string {
	if m.Direction == "note" {
		return "Internal note"
	}
	if m.Body == "" && len(m.Files) > 0 {
		return m.Files[0].Filename
	}
	return sdk.TruncateRunes(strings.Join(strings.Fields(m.Body), " "), 180)
}
func (s *IngestService) Send(ctx context.Context, id, kind, body, user string, files []File) (db.Message, error) {
	m := db.Message{ID: uuid.NewString(), ConversationID: id, Name: "You", Handle: user, Body: body, Raw: body, Created: time.Now().UTC()}
	if (kind != "note" && kind != "reply") || (strings.TrimSpace(body) == "" && len(files) == 0) || len(body) > 100000 {
		return m, db.ErrInvalid
	}
	c, err := db.Read(ctx, s.Store, func(q db.Queries) (db.Conversation, error) { return q.Conversation(id) })
	if err != nil {
		return m, err
	}
	if err = s.Blobs.Save(&m, files); err != nil {
		return m, err
	}
	m.Channel = "internal"
	m.Direction = "note"
	if kind == "reply" {
		a := s.Adapters[c.Channel]
		if a == nil {
			return m, errors.New("channel unavailable")
		}
		m.Channel = c.Channel
		m.Direction = "outbound"
		res, e := a.SendOutbound(ctx, c, m, files)
		if e != nil {
			return m, e
		}
		m.External = res.ExternalID
		m.Meta.Header = res.Header
	}
	// Once accepted by a remote service, finish recording even if the browser disconnects.
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	err = s.Store.Update(save, func(q db.Queries) error {
		var e error
		c, e = q.Conversation(id)
		if e != nil {
			return e
		}
		if e = q.AddMessage(m); e != nil {
			return e
		}
		if !m.Created.Before(c.Last) {
			c.Preview = preview(m)
			c.Last = m.Created
		}
		c.Updated = time.Now()
		return q.SaveConversation(c)
	})
	if err == nil {
		s.emit(sdk.SubjectDeskMessageAdded, c, m.ID)
		s.emit(sdk.SubjectDeskConversationUpdated, c, m.ID)
	}
	return m, err
}

type Patch struct {
	Status   string     `json:"status"`
	Until    *time.Time `json:"snoozed_until"`
	Subject  *string    `json:"subject"`
	Tags     *[]string  `json:"tags"`
	Assignee *string    `json:"assignee_user_id"`
	Read     bool       `json:"mark_read"`
}

func (s *IngestService) Patch(ctx context.Context, id string, p Patch) (db.Conversation, error) {
	var c db.Conversation
	var closed, changed bool
	err := s.Store.Update(ctx, func(q db.Queries) error {
		var e error
		c, e = q.Conversation(id)
		if e != nil {
			return e
		}
		if p.Status != "" {
			if !slices.Contains([]string{"open", "waiting", "snoozed", "closed"}, p.Status) {
				return db.ErrInvalid
			}
			closed = p.Status == "closed" && c.Status != "closed"
			c.Status = p.Status
			c.Until = nil
			changed = true
			if p.Status == "snoozed" {
				if p.Until == nil || !p.Until.After(time.Now()) {
					return db.ErrInvalid
				}
				c.Until = p.Until
			}
		}
		if p.Subject != nil {
			c.Subject = *p.Subject
			changed = true
		}
		if p.Tags != nil {
			c.Tags = *p.Tags
			changed = true
		}
		if p.Assignee != nil {
			c.Assignee = p.Assignee
			if *p.Assignee == "" {
				c.Assignee = nil
			}
			changed = true
		}
		if p.Read && c.Unread > 0 {
			c.Unread = 0
			changed = true
		}
		if !changed {
			return nil
		}
		c.Updated = time.Now()
		return q.SaveConversation(c)
	})
	if err == nil && changed {
		s.emit(sdk.SubjectDeskConversationUpdated, c, "")
		if a := s.Adapters[c.Channel]; closed && a != nil {
			err = a.OnConversationClosed(ctx, c)
		}
	}
	return c, err
}
func (s *IngestService) Wake(ctx context.Context, t time.Time) error {
	var list []db.Conversation
	err := s.Store.Update(ctx, func(q db.Queries) error {
		var e error
		list, e = q.Due(t)
		if e != nil {
			return e
		}
		for i := range list {
			c := &list[i]
			c.Status = "open"
			c.Until = nil
			c.Updated = t
			if e = q.SaveConversation(*c); e != nil {
				return e
			}
		}
		return nil
	})
	if err == nil {
		for _, c := range list {
			s.emit(sdk.SubjectDeskConversationUpdated, c, "")
			s.notify(c, true)
		}
	}
	return err
}
func (s *IngestService) RunScheduler(ctx context.Context, onError func(error)) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-ticker.C:
			if err := s.Wake(ctx, t); err != nil {
				onError(err)
			}
		}
	}
}

func (s *IngestService) FilterMail(ctx context.Context, external string) error {
	var c db.Conversation
	var changed bool
	err := s.Store.Update(ctx, func(q db.Queries) error {
		m, e := q.External("email", external)
		if errors.Is(e, db.ErrMissing) {
			return nil
		}
		if e != nil {
			return e
		}
		if m.Direction != "inbound" {
			return nil
		}
		c, e = q.Conversation(m.ConversationID)
		if e != nil {
			return e
		}
		msgs, e := q.Messages(c.ID)
		if e != nil {
			return e
		}
		for _, x := range msgs {
			if x.Direction == "outbound" && !x.Meta.AutoReply {
				return nil
			}
		}
		if slices.Contains(c.Tags, "spam") || slices.Contains(c.Tags, "auto-filtered") {
			return nil
		}
		changed = true
		c.Tags = append(c.Tags, "auto-filtered")
		c.Status = "closed"
		c.Until = nil
		c.Updated = time.Now()
		return q.SaveConversation(c)
	})
	if changed && err == nil {
		s.emit(sdk.SubjectDeskConversationUpdated, c, "")
	}
	return err
}
func (s *IngestService) Spam(ctx context.Context, id string, domain bool, flag func(context.Context, string) error, blockInMail ...func(context.Context, string, string) error) error {
	var c db.Conversation
	var ids []string
	var blockKind, blockVal string
	err := s.Store.Update(ctx, func(q db.Queries) error {
		var e error
		c, e = q.Conversation(id)
		if e != nil {
			return e
		}
		if c.Channel != "email" || !strings.Contains(c.Meta.Sender, "@") {
			return db.ErrInvalid
		}
		msgs, e := q.Messages(id)
		if e != nil {
			return e
		}
		for _, m := range msgs {
			if m.Direction == "inbound" && m.Channel == "email" {
				ids = append(ids, m.External)
			}
		}
		r := db.Rule{ID: uuid.NewString(), Kind: "email_blocklist_sender", Enabled: true, Value: c.Meta.Sender, Created: time.Now()}
		blockKind, blockVal = "sender", c.Meta.Sender
		if domain {
			r.Kind = "email_blocklist_domain"
			_, r.Value, _ = strings.Cut(r.Value, "@")
			blockKind, blockVal = "domain", r.Value
		}
		if e = q.SetRule(r); e != nil {
			return e
		}
		c.Status = "closed"
		c.Until = nil
		c.Unread = 0
		c.Updated = time.Now()
		if !slices.Contains(c.Tags, "spam") {
			c.Tags = append(c.Tags, "spam")
		}
		return q.SaveConversation(c)
	})
	if err != nil {
		return err
	}
	s.emit(sdk.SubjectDeskConversationUpdated, c, "")
	for _, fn := range blockInMail {
		if fn != nil && blockVal != "" {
			if err := fn(ctx, blockKind, blockVal); err != nil {
				log.Printf("Desk spam sync to Mail Hub (%s %s): %v", blockKind, blockVal, err)
			}
		}
	}
	var failures int
	for _, mid := range ids {
		if flag(ctx, mid) != nil {
			failures++
		}
	}
	if failures != 0 {
		return fmt.Errorf("muted locally, failed to mark %d messages in Mail", failures)
	}
	return nil
}
