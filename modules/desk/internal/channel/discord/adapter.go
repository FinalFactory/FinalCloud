package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/finalfactory/finalcloud/modules/desk/internal/channel"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
)

const apiURL = "https://discord.com/api/v10"

var ID = regexp.MustCompile(`^[0-9]{1,20}$`)
var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type Adapter struct {
	Service *channel.IngestService
	Config  *config.Manager
	base    string
	reload  chan struct{}
	mu      sync.RWMutex
	status  channel.AdapterStatus
}

func New(s *channel.IngestService, c *config.Manager) *Adapter {
	return &Adapter{Service: s, Config: c, base: apiURL, reload: make(chan struct{}, 1), status: channel.AdapterStatus{State: "disabled"}}
}
func (*Adapter) Name() string                    { return "discord" }
func (a *Adapter) Status() channel.AdapterStatus { a.mu.RLock(); defer a.mu.RUnlock(); return a.status }
func (a *Adapter) set(state, user string) {
	a.mu.Lock()
	a.status = channel.AdapterStatus{State: state, User: user}
	a.mu.Unlock()
}
func (a *Adapter) Reconnect() {
	select {
	case a.reload <- struct{}{}:
	default:
	}
}
func (a *Adapter) rest(ctx context.Context, token, method, path string, payload any, files []channel.File, out any) error {
	if token == "" {
		return errors.New("Discord bot token missing")
	}
	var body io.Reader
	typ := "application/json"
	if len(files) > 0 {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		typ = w.FormDataContentType()
		raw, e := json.Marshal(payload)
		if e != nil {
			return e
		}
		if e = w.WriteField("payload_json", string(raw)); e != nil {
			return e
		}
		for i, f := range files {
			part, e := w.CreateFormFile(fmt.Sprintf("files[%d]", i), f.Filename)
			if e != nil {
				return e
			}
			if _, e = part.Write(f.Data); e != nil {
				return e
			}
		}
		if e = w.Close(); e != nil {
			return e
		}
		body = &buf
	} else if payload != nil {
		raw, e := json.Marshal(payload)
		if e != nil {
			return e
		}
		body = bytes.NewReader(raw)
	}
	req, e := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if e != nil {
		return e
	}
	req.Header.Set("Authorization", "Bot "+token)
	req.Header.Set("Content-Type", typ)
	resp, e := client.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("Discord HTTP %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out)
}
func (a *Adapter) SendOutbound(ctx context.Context, c db.Conversation, m db.Message, files []channel.File) (channel.OutboundResult, error) {
	var res channel.OutboundResult
	cfg, e := a.Config.Credentials()
	if e != nil {
		return res, e
	}
	if !cfg.Discord.Enabled || len([]rune(m.Body)) > 2000 {
		return res, db.ErrInvalid
	}
	token := cfg.Discord.Token
	id := c.Meta.DiscordChannel
	if id == "" && c.Meta.DM && ID.MatchString(c.Meta.DiscordUser) {
		var dm struct{ ID string }
		if e = a.rest(ctx, token, "POST", "/users/@me/channels", map[string]string{"recipient_id": c.Meta.DiscordUser}, nil, &dm); e != nil {
			return res, e
		}
		id = dm.ID
	}
	if !ID.MatchString(id) {
		return res, db.ErrInvalid
	}
	var reply struct{ ID string }
	payload := map[string]any{"content": m.Body, "allowed_mentions": map[string]any{"parse": []string{}}}
	if m.Meta.AutoReply && cfg.AutoReply.DiscordCloseBtn && cfg.AutoReply.SelfCloseEnabled && c.Status != "closed" {
		payload["components"] = []map[string]any{
			{
				"type": 1,
				"components": []map[string]any{
					{
						"type":      2,
						"style":     4,
						"label":     "Close ticket",
						"custom_id": "desk_close:" + c.ID,
					},
				},
			},
		}
	}
	e = a.rest(ctx, token, "POST", "/channels/"+id+"/messages", payload, files, &reply)
	res.ExternalID = reply.ID
	return res, e
}
func (a *Adapter) OnConversationClosed(ctx context.Context, c db.Conversation) error {
	cfg, e := a.Config.Credentials()
	if e != nil {
		return e
	}
	if !cfg.Discord.Enabled || !cfg.Discord.Archive || c.Meta.DM || c.Meta.Parent == "" || !ID.MatchString(c.Meta.DiscordChannel) {
		return nil
	}
	return a.rest(ctx, cfg.Discord.Token, "PATCH", "/channels/"+c.Meta.DiscordChannel, map[string]bool{"archived": true, "locked": true}, nil, nil)
}

type thread struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Parent       string `json:"parent_id"`
	Guild        string `json:"guild_id"`
	Owner        string `json:"owner_id"`
	Type         int    `json:"type"`
	NewlyCreated *bool  `json:"newly_created"`
}
type message struct {
	ID      string `json:"id"`
	Channel string `json:"channel_id"`
	Guild   string `json:"guild_id"`
	Content string `json:"content"`
	Author  struct {
		ID, Username string
		Name         string `json:"global_name"`
		Bot          bool
	}
	Files []struct {
		URL, Filename string
		Size          int64
		ContentType   string `json:"content_type"`
	} `json:"attachments"`
}

func (a *Adapter) download(ctx context.Context, addr string, remaining int64) ([]byte, error) {
	u, e := url.Parse(addr)
	if e != nil || u.User != nil {
		return nil, db.ErrInvalid
	}
	if !(u.Scheme == "https" && (u.Host == "cdn.discordapp.com" || u.Host == "media.discordapp.net")) && !(a.base != apiURL && strings.HasPrefix(addr, a.base+"/")) {
		return nil, db.ErrInvalid
	}
	req, e := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if e != nil {
		return nil, e
	}
	resp, e := client.Do(req)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("attachment unavailable")
	}
	return channel.ReadFile(resp.Body, remaining)
}
func (a *Adapter) dispatch(ctx context.Context, s *session, kind string, data json.RawMessage) error {
	if kind == "INTERACTION_CREATE" {
		return a.handleInteraction(ctx, s, data)
	}
	if kind != "THREAD_CREATE" && kind != "MESSAGE_CREATE" && kind != "THREAD_UPDATE" {
		return nil
	}
	var m message
	only := kind != "MESSAGE_CREATE"
	if only {
		var t thread
		if err := json.Unmarshal(data, &t); err != nil {
			return err
		}
		s.cache(t)
		if kind == "THREAD_UPDATE" || t.NewlyCreated != nil && !*t.NewlyCreated {
			return nil
		}
		m.Channel = t.ID
		m.Guild = t.Guild
		m.Author.ID = t.Owner
		m.Author.Username = t.Owner
	} else if e := json.Unmarshal(data, &m); e != nil {
		return e
	}
	if m.Author.Bot || m.Author.ID == s.bot || !ID.MatchString(m.Author.ID) || !ID.MatchString(m.Channel) || !only && !ID.MatchString(m.ID) {
		return nil
	}
	dm := m.Guild == ""
	cfg := a.Config.Get().Discord
	if dm && !cfg.AllowDMs {
		return nil
	}
	name := m.Author.Name
	if name == "" {
		name = m.Author.Username
	}
	if name == "" {
		name = m.Author.ID
	}
	meta := db.Meta{DM: dm, Guild: m.Guild, DiscordChannel: m.Channel, DiscordUser: m.Author.ID}
	subject := "Direct message"
	guild := "@me"
	var autoTags []string
	if dm {
		autoTags = append(autoTags, cfg.DMTags...)
	} else {
		if !ID.MatchString(m.Guild) {
			return nil
		}
		guild = m.Guild
		rules, e := db.Read(ctx, a.Service.Store, db.Queries.Rules)
		if e != nil {
			return e
		}
		watched := map[string]bool{}
		ruleTags := map[string][]string{}
		for _, r := range rules {
			if r.Kind == "discord_channel" && r.Enabled {
				watched[r.Value] = true
				ruleTags[r.Value] = append(ruleTags[r.Value], r.Tags...)
			}
		}
		if len(watched) == 0 {
			return nil
		}
		t, found := s.threads[m.Channel]
		if !found && !watched[m.Channel] {
			if e = a.rest(ctx, s.token, "GET", "/channels/"+m.Channel, nil, nil, &t); e != nil {
				return e
			}
			// Categories on ordinary channels are not thread parents.
			if t.Type != 10 && t.Type != 11 && t.Type != 12 {
				t.Parent = ""
			}
			s.cache(t)
		}
		if !watched[m.Channel] && !watched[t.Parent] {
			return nil
		}
		autoTags = append(autoTags, ruleTags[m.Channel]...)
		if t.Parent != "" && t.Parent != m.Channel {
			autoTags = append(autoTags, ruleTags[t.Parent]...)
		}
		meta.Parent = t.Parent
		subject = t.Name
		if subject == "" {
			subject = "Support · #" + m.Channel
		}
	}
	meta.Jump = "https://discord.com/channels/" + guild + "/" + m.Channel
	if !only {
		meta.Jump += "/" + m.ID
	}
	in := channel.Incoming{Channel: "discord", Name: name, Identity: m.Author.ID, Handle: "@" + m.Author.Username, Thread: m.Channel, MatchIDs: []string{m.Channel}, Tags: autoTags, Subject: subject, Meta: meta, External: m.ID, Body: m.Content, ThreadOnly: only}
	left := int64(channel.MaxFilesSize)
	for _, f := range m.Files {
		if f.Size > left || left <= 0 || len(in.Files) >= 10 {
			in.Body += "\n[Large attachment · " + f.Filename + "]"
			continue
		}
		data, e := a.download(ctx, f.URL, left)
		if e != nil || len(data) == 0 {
			in.Body += "\n[Attachment unavailable · " + f.Filename + "]"
			continue
		}
		in.Files = append(in.Files, channel.File{Filename: f.Filename, ContentType: f.ContentType, Data: data})
		left -= int64(len(data))
	}
	if !only && in.Body == "" && len(in.Files) == 0 {
		return nil
	}
	convID, created, err := a.Service.IngestWithStatus(ctx, in)
	if err == nil && dm && created && len(cfg.TopicOptions) > 0 {
		_ = a.sendTopicPrompt(ctx, s.token, m.Channel, convID, cfg.TopicPrompt, cfg.TopicOptions)
	}
	return err
}

func (a *Adapter) sendTopicPrompt(ctx context.Context, token, channelID, convID, prompt string, options []string) error {
	if !ID.MatchString(channelID) || convID == "" || len(options) == 0 {
		return nil
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "What can we help you with? Pick a topic below:"
	}
	var rows []map[string]any
	for i := 0; i < len(options) && len(rows) < 3; i += 5 {
		end := min(len(options), i+5)
		buttons := make([]map[string]any, 0, end-i)
		for j := i; j < end; j++ {
			label := strings.TrimSpace(options[j])
			if label == "" {
				continue
			}
			if len([]rune(label)) > 80 {
				label = string([]rune(label)[:80])
			}
			buttons = append(buttons, map[string]any{
				"type":      2,
				"style":     2,
				"label":     label,
				"custom_id": "desk_topic:" + convID + ":" + strconv.Itoa(j),
			})
		}
		if len(buttons) > 0 {
			rows = append(rows, map[string]any{"type": 1, "components": buttons})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	payload := map[string]any{
		"content":          prompt,
		"components":       rows,
		"allowed_mentions": map[string]any{"parse": []string{}},
	}
	return a.rest(ctx, token, "POST", "/channels/"+channelID+"/messages", payload, nil, nil)
}

func (a *Adapter) handleInteraction(ctx context.Context, s *session, data json.RawMessage) error {
	var inter struct {
		ID     string `json:"id"`
		Type   int    `json:"type"`
		Token  string `json:"token"`
		User   *struct{ ID string `json:"id"` } `json:"user"`
		Member *struct {
			User struct{ ID string `json:"id"` } `json:"user"`
		} `json:"member"`
		Data struct {
			CustomID      string `json:"custom_id"`
			ComponentType int    `json:"component_type"`
		} `json:"data"`
		Message struct {
			Components []struct {
				Components []struct {
					CustomID string `json:"custom_id"`
					Label    string `json:"label"`
				} `json:"components"`
			} `json:"components"`
		} `json:"message"`
	}
	if err := json.Unmarshal(data, &inter); err != nil {
		return err
	}
	if inter.Type != 3 || !ID.MatchString(inter.ID) || inter.Token == "" {
		return nil
	}
	userID := ""
	if inter.User != nil {
		userID = inter.User.ID
	} else if inter.Member != nil {
		userID = inter.Member.User.ID
	}
	if strings.HasPrefix(inter.Data.CustomID, "desk_close:") {
		convID := strings.TrimPrefix(inter.Data.CustomID, "desk_close:")
		if convID == "" || userID == "" {
			return nil
		}
		if !a.isTicketOwner(ctx, convID, userID) {
			return nil
		}
		ar := a.Config.Get().AutoReply
		if !ar.SelfCloseEnabled {
			return nil
		}
		updated, _, err := a.Service.CloseByCustomer(ctx, convID, false)
		if err != nil {
			return err
		}
		msg := channel.RenderTemplate(ar.CloseConfirmation, ar.TicketPrefix, updated)
		if msg == "" {
			msg = "Ticket " + channel.FormatTicket(ar.TicketPrefix, updated.TicketNumber) + " has been closed."
		}
		cb := map[string]any{
			"type": 7,
			"data": map[string]any{
				"content":    msg,
				"components": []any{},
			},
		}
		return a.rest(ctx, s.token, "POST", "/interactions/"+inter.ID+"/"+url.PathEscape(inter.Token)+"/callback", cb, nil, nil)
	}
	if !strings.HasPrefix(inter.Data.CustomID, "desk_topic:") {
		return nil
	}
	rest := strings.TrimPrefix(inter.Data.CustomID, "desk_topic:")
	convID, idxStr, ok := strings.Cut(rest, ":")
	if !ok || convID == "" || userID == "" {
		return nil
	}
	if !a.isTicketOwner(ctx, convID, userID) {
		return nil
	}
	chosen := ""
	for _, row := range inter.Message.Components {
		for _, btn := range row.Components {
			if btn.CustomID == inter.Data.CustomID {
				chosen = strings.TrimSpace(btn.Label)
				break
			}
		}
	}
	if chosen == "" {
		if idx, err := strconv.Atoi(idxStr); err == nil {
			opts := a.Config.Get().Discord.TopicOptions
			if idx >= 0 && idx < len(opts) {
				chosen = strings.TrimSpace(opts[idx])
			}
		}
	}
	if chosen == "" {
		return nil
	}
	if _, _, err := a.Service.AddTags(ctx, convID, chosen); err != nil {
		return err
	}
	cb := map[string]any{
		"type": 7,
		"data": map[string]any{
			"content":    "Topic selected: **" + chosen + "** — thanks! We'll get back to you shortly.",
			"components": []any{},
		},
	}
	return a.rest(ctx, s.token, "POST", "/interactions/"+inter.ID+"/"+url.PathEscape(inter.Token)+"/callback", cb, nil, nil)
}

func (a *Adapter) isTicketOwner(ctx context.Context, convID, userID string) bool {
	if convID == "" || userID == "" {
		return false
	}
	ok, err := db.Read(ctx, a.Service.Store, func(q db.Queries) (bool, error) {
		conv, err := q.Conversation(convID)
		if err != nil || conv.Channel != "discord" {
			return false, nil
		}
		ident, err := q.Identity("discord", userID)
		if err != nil {
			return false, nil
		}
		return ident.ContactID == conv.ContactID, nil
	})
	return err == nil && ok
}
