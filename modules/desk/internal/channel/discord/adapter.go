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
	if dm && !a.Config.Get().Discord.AllowDMs {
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
	if !dm {
		if !ID.MatchString(m.Guild) {
			return nil
		}
		guild = m.Guild
		rules, e := db.Read(ctx, a.Service.Store, db.Queries.Rules)
		if e != nil {
			return e
		}
		watched := map[string]bool{}
		for _, r := range rules {
			if r.Kind == "discord_channel" && r.Enabled {
				watched[r.Value] = true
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
	in := channel.Incoming{Channel: "discord", Name: name, Identity: m.Author.ID, Handle: "@" + m.Author.Username, Thread: m.Channel, MatchIDs: []string{m.Channel}, Subject: subject, Meta: meta, External: m.ID, Body: m.Content, ThreadOnly: only}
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
	_, err := a.Service.Ingest(ctx, in)
	return err
}
