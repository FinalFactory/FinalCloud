package email

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/finalfactory/finalcloud/modules/desk/internal/channel"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

type token struct {
	Value  string
	Expiry time.Time
}
type Adapter struct {
	Core, Mail, Secret string
	Service            *channel.IngestService
	Config             *config.Manager
	mu                 sync.Mutex
	tokens             map[string]token
}

var client = &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (*Adapter) Name() string                                                { return "email" }
func (*Adapter) Status() channel.AdapterStatus                               { return channel.AdapterStatus{State: "Mail Hub"} }
func (*Adapter) OnConversationClosed(context.Context, db.Conversation) error { return nil }
func (a *Adapter) serviceToken(ctx context.Context, scope string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t := a.tokens[scope]; t.Expiry.After(time.Now()) {
		return t.Value, nil
	}
	raw, _ := json.Marshal(map[string]any{"module_id": "core.desk", "audience": "core.mail", "scopes": []string{"mail:" + scope}})
	req, e := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(a.Core, "/")+"/api/internal/service-token", bytes.NewReader(raw))
	if e != nil {
		return "", e
	}
	req.Header.Set("Authorization", "Bearer "+a.Secret)
	req.Header.Set("Content-Type", "application/json")
	resp, e := client.Do(req)
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	var result struct {
		Token string `json:"token"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&result) != nil || result.Token == "" {
		return "", errors.New("mail service permission unavailable")
	}
	if a.tokens == nil {
		a.tokens = map[string]token{}
	}
	// Core mints these credentials for ten minutes. Refresh a minute early.
	a.tokens[scope] = token{result.Token, time.Now().Add(9 * time.Minute)}
	return result.Token, nil
}
func (a *Adapter) request(ctx context.Context, method, path, scope string, payload any) (io.ReadCloser, error) {
	tok, e := a.serviceToken(ctx, scope)
	if e != nil {
		return nil, e
	}
	var body io.Reader
	if payload != nil {
		data, e := json.Marshal(payload)
		if e != nil {
			return nil, e
		}
		body = bytes.NewReader(data)
	}
	req, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.Mail, "/")+path, body)
	if e != nil {
		return nil, e
	}
	req.Header.Set(sdk.HeaderModuleToken, tok)
	req.Header.Set("Content-Type", "application/json")
	resp, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	if resp.StatusCode/100 != 2 {
		resp.Body.Close()
		if resp.StatusCode == 401 {
			a.mu.Lock()
			delete(a.tokens, scope)
			a.mu.Unlock()
		}
		if resp.StatusCode == 404 {
			return nil, db.ErrMissing
		}
		return nil, fmt.Errorf("Mail Hub returned HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
func (a *Adapter) json(ctx context.Context, method, path, scope string, body, out any) error {
	r, e := a.request(ctx, method, path, scope, body)
	if e != nil {
		return e
	}
	defer r.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(r, 16<<20)).Decode(out)
}

type Sources struct {
	Accounts []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Email string `json:"email_address"`
	} `json:"accounts"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (a *Adapter) Sources(ctx context.Context) (Sources, error) {
	var s Sources
	if e := a.json(ctx, "GET", "/accounts", "read_list", nil, &s); e != nil {
		return s, e
	}
	e := a.json(ctx, "GET", "/labels", "read_list", nil, &s)
	return s, e
}
func (a *Adapter) Flag(ctx context.Context, id string) error {
	return a.json(ctx, "PATCH", "/messages/"+url.PathEscape(id), "update_flags", map[string]any{"is_spam": true, "is_read": true, "block_sender": true}, nil)
}
func (a *Adapter) BlockSpam(ctx context.Context, kind, value string) error {
	return a.json(ctx, "POST", "/spam/block", "update_flags", map[string]any{"kind": kind, "value": value, "source": "desk"}, nil)
}
func (a *Adapter) SyncLabels(ctx context.Context, id string, existing, extra []string) error {
	merged, changed := channel.MergeTags(existing, extra)
	if !changed || id == "" {
		return nil
	}
	return a.json(ctx, "PATCH", "/messages/"+url.PathEscape(id), "update_flags", map[string]any{"labels": merged}, nil)
}
func (a *Adapter) SendOutbound(ctx context.Context, c db.Conversation, m db.Message, files []channel.File) (channel.OutboundResult, error) {
	var result struct {
		ID     string `json:"id"`
		Header string `json:"message_id"`
	}
	prefix := "#"
	if a.Config != nil {
		prefix = a.Config.Get().AutoReply.TicketPrefix
	}
	subject := FormatOutboundSubject(c.Subject, channel.FormatTicket(prefix, c.TicketNumber))
	var attachments []map[string]any
	size := 0
	for _, f := range files {
		size += len(f.Data)
		if size > 10<<20 {
			return channel.OutboundResult{}, db.ErrInvalid
		}
		attachments = append(attachments, map[string]any{"filename": f.Filename, "content_type": f.ContentType, "data_base64": f.Data})
	}
	if Address(c.Meta.ReplyTo) == "" || strings.ContainsAny(subject+c.Meta.LastHeader+strings.Join(c.Meta.References, ""), "\r\n") {
		return channel.OutboundResult{}, db.ErrInvalid
	}
	// Match bare IDs internally, but send RFC 5322 msg-id tokens to Mail.
	reply := wireID(c.Meta.LastHeader)
	refs := make([]string, 0, len(c.Meta.References)+1)
	for _, id := range c.Meta.References {
		if ref := wireID(id); ref != "" {
			refs = append(refs, ref)
		}
	}
	if reply != "" && !slices.Contains(refs, reply) {
		refs = append(refs, reply)
	}
	payload := map[string]any{"account_id": c.Meta.Account, "to": []string{c.Meta.ReplyTo}, "cc": c.Meta.CC, "subject": subject, "body_plain": m.Body, "in_reply_to": reply, "references": refs, "attachments": attachments, "auto_reply": m.Meta.AutoReply}
	err := a.json(ctx, "POST", "/send", "send", payload, &result)
	return channel.OutboundResult{ExternalID: result.ID, Header: strings.Trim(result.Header, "<>")}, err
}
func (a *Adapter) Handle(ctx context.Context, topic string, raw json.RawMessage, manual bool) error {
	var event struct {
		sdk.MailReceivedEvent
		Category string `json:"category"`
		Spam     bool   `json:"is_spam"`
		Deleted  bool   `json:"is_deleted"`
	}
	if e := json.Unmarshal(raw, &event); e != nil {
		return e
	}
	id := event.MessageID
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return db.ErrInvalid
	}
	if event.Backfill && !manual {
		return nil
	}
	if junk(event.Category) || event.Spam || event.Deleted {
		return a.Service.FilterMail(ctx, id)
	}
	if topic == sdk.SubjectMailEnriched {
		return nil
	}
	var d Detail
	path := "/messages/" + url.PathEscape(id)
	err := a.json(ctx, "GET", path, "read_body", nil, &d)
	if errors.Is(err, db.ErrMissing) {
		if topic == sdk.SubjectMailUpdated {
			return a.Service.FilterMail(ctx, id)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if d.discarded() || junk(d.Category) || junk(d.Enrichment.Category) {
		return a.Service.FilterMail(ctx, id)
	}
	// Updates can refer to historical mail. Never use them as a backfill path.
	if topic == sdk.SubjectMailUpdated {
		return nil
	}
	if d.Address == "" {
		d.Address = event.AccountAddr
	}
	if d.Account == "" {
		d.Account = event.AccountID
	}
	rules, err := db.Read(ctx, a.Service.Store, db.Queries.Rules)
	if err != nil {
		return err
	}
	settings := a.Config.Get().Email
	if !d.Accept(rules, settings.FilterAutomated, settings.FilterSpam) {
		return nil
	}
	sender := Address(d.From)
	if d.Name == "" {
		d.Name = sender
	}
	rawBody, body := d.Plain, Clean(d.Plain)
	if strings.TrimSpace(d.Plain) == "" {
		rawBody, body = d.HTML, HTMLText(d.HTML)
	}
	if body == "" && len(d.Files) == 0 {
		body = "(Show original message)"
	}
	header := strings.Trim(strings.TrimSpace(d.Header), "<>")
	refs := Headers("", d.References)
	root := header
	if len(refs) > 0 {
		root = refs[0]
	}
	if root == "" {
		root = id
	}
	meta := db.Meta{Account: d.Account, Address: d.Address, ReplyTo: sender, Sender: sender, References: refs, Header: header, LastHeader: header, MailID: id, Normalized: Normalize(d.Subject)}
	for _, x := range d.CC {
		if addr := Address(x); addr != "" && addr != sender && !strings.EqualFold(addr, d.Address) && !slices.Contains(meta.CC, addr) {
			meta.CC = append(meta.CC, addr)
		}
	}
	in := channel.Incoming{Channel: "email", External: id, Name: d.Name, Handle: sender, Identity: sender, Body: body, Raw: rawBody, Subject: d.Subject, Thread: root, MatchIDs: Headers(d.Reply, d.References), Tags: d.MatchTags(rules, settings.AutoTagAddress, settings.InheritMailLabels), Meta: meta, Created: d.Received}
	remaining := int64(channel.MaxFilesSize)
	for _, f := range d.Files {
		if f.Size > remaining || remaining <= 0 || len(in.Files) >= 10 {
			in.Body += "\n[See Mail Hub for " + f.Filename + "]"
			continue
		}
		r, e := a.request(ctx, "GET", path+"/attachments/"+url.PathEscape(f.ID), "read_attachments", nil)
		if e != nil {
			return e
		}
		data, e := channel.ReadFile(r, remaining)
		r.Close()
		if e != nil {
			return e
		}
		if len(data) > 0 {
			in.Files = append(in.Files, channel.File{Filename: f.Filename, ContentType: f.ContentType, Data: data})
			remaining -= int64(len(data))
		}
	}
	_, err = a.Service.Ingest(ctx, in)
	if err == nil && settings.SyncTagsToMail && len(in.Tags) > 0 {
		_ = a.SyncLabels(ctx, id, d.Labels, in.Tags)
	}
	return err
}
