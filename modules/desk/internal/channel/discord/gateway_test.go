package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	"github.com/finalfactory/finalcloud/modules/desk/internal/teststore"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

type obj = map[string]any

func TestGatewayAndREST(t *testing.T) {
	t.Setenv("DESK_DISCORD_TOKEN", "test")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	store := teststore.New()
	cfg, e := config.Open(ctx, store, []byte("secret"))
	if e != nil {
		t.Fatal(e)
	}
	v := cfg.Get()
	v.Discord.Enabled = true
	v.Discord.AllowDMs = true
	v.Discord.Archive = true
	if e = cfg.Save(ctx, v); e != nil {
		t.Fatal(e)
	}
	if e = store.Update(ctx, func(q db.Queries) error {
		return q.SetRule(db.Rule{ID: "one", Kind: "discord_channel", Value: "22", Enabled: true})
	}); e != nil {
		t.Fatal(e)
	}
	messages := make(chan string, 10)
	svc := &channel.IngestService{Store: store, Blobs: channel.Blobs(t.TempDir()), Publish: func(k string, v any) {
		if k == sdk.SubjectDeskMessageAdded {
			messages <- v.(map[string]string)["conversation_id"]
		}
	}}
	a := New(svc, cfg)
	svc.Adapters = map[string]channel.ChannelAdapter{"discord": a}
	var archived, sent, downloaded, resumed atomic.Bool
	var upstreamURL string
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws" && r.URL.Path != "/download" && r.Header.Get("Authorization") != "Bot test" {
			t.Error("wrong credentials")
		}
		switch r.URL.Path {
		case "/gateway/bot":
			json.NewEncoder(w).Encode(obj{"url": "ws" + strings.TrimPrefix(upstreamURL, "http") + "/ws"})
		case "/ws":
			if r.URL.Query().Get("v") != "10" {
				t.Error("wrong gateway version")
			}
			c, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if e != nil {
				t.Error(e)
				return
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(6 * time.Second))
			send := func(op int, d any) {
				if e := c.WriteJSON(obj{"op": op, "d": d}); e != nil {
					t.Error(e)
				}
			}
			send(10, obj{"heartbeat_interval": 80})
			var p packet
			if e = c.ReadJSON(&p); e != nil {
				t.Error(e)
				return
			}
			if count.Add(1) > 1 {
				if p.Op != 6 || !strings.Contains(string(p.Data), `"session_id":"sess"`) {
					t.Errorf("resume %+v", p)
				}
				resumed.Store(true)
				send(9, false)
				return
			}
			if p.Op != 2 || !strings.Contains(string(p.Data), `"intents":37377`) {
				t.Errorf("identify %+v", p)
			}
			if e = c.ReadJSON(&p); e != nil || p.Op != 1 {
				t.Errorf("heartbeat %+v %v", p, e)
				return
			}
			send(11, nil)
			n := 0
			dispatch := func(kind string, d obj) {
				n++
				if err := c.WriteJSON(obj{"op": 0, "s": n, "t": kind, "d": d}); err != nil {
					t.Error(err)
				}
			}
			dispatch("READY", obj{"user": obj{"id": "99", "username": "DeskBot"}, "session_id": "sess", "resume_gateway_url": "ws" + strings.TrimPrefix(upstreamURL, "http") + "/ws"})
			for _, auth := range []obj{{"id": "99"}, {"id": "66", "bot": true}} {
				dispatch("MESSAGE_CREATE", obj{"id": "9", "channel_id": "10", "author": auth, "content": "ignore"})
			}
			user := obj{"id": "77", "username": "customer"}
			dispatch("MESSAGE_CREATE", obj{"id": "1", "channel_id": "10", "author": user, "content": "hello", "attachments": []obj{{"url": upstreamURL + "/download", "filename": "file.png", "content_type": "image/png", "size": 5}}})
			dispatch("THREAD_CREATE", obj{"id": "33", "guild_id": "44", "parent_id": "22", "owner_id": "78", "name": "Forum thread", "type": 11})
			dispatch("MESSAGE_CREATE", obj{"id": "2", "channel_id": "33", "guild_id": "44", "author": obj{"id": "78", "username": "forum-user"}, "content": "support"})
			for {
				if e = c.ReadJSON(&p); e != nil {
					return
				}
				if p.Op == 1 {
					send(11, nil)
				}
			}
		case "/download":
			if r.Header.Get("Authorization") != "" {
				t.Error("CDN received credentials")
			}
			downloaded.Store(true)
			io.WriteString(w, "image")
		case "/channels/33/messages":
			if r.Method != "POST" || r.ParseMultipartForm(1<<20) != nil || !strings.Contains(r.FormValue("payload_json"), "reply") {
				t.Error("bad multipart")
			}
			file, _, e := r.FormFile("files[0]")
			if e != nil {
				t.Error(e)
				return
			}
			defer file.Close()
			bytes, _ := io.ReadAll(file)
			if string(bytes) != "out" {
				t.Error("missing attachment")
			}
			sent.Store(true)
			io.WriteString(w, `{"id":"123"}`)
		case "/channels/33":
			var body map[string]bool
			if r.Method != "PATCH" || json.NewDecoder(r.Body).Decode(&body) != nil || !body["archived"] || !body["locked"] {
				t.Error("bad close hook")
			}
			archived.Store(true)
			io.WriteString(w, "{}")
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	upstreamURL = server.URL
	a.base = server.URL
	sess := &session{token: "test"}
	run, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- a.gateway(run, sess) }()
	next := func() string {
		select {
		case id := <-messages:
			return id
		case <-ctx.Done():
			t.Fatal("timeout")
		case err := <-done:
			t.Fatal(err)
		}
		return ""
	}
	dm, thread := next(), next()
	if a.Status().State != "connected" || dm == thread || !downloaded.Load() {
		t.Fatal("gateway")
	}
	msgs, e := db.Read(ctx, store, func(q db.Queries) ([]db.Message, error) { return q.Messages(dm) })
	if e != nil || len(msgs) != 1 || len(msgs[0].Files) != 1 || msgs[0].Body != "hello" {
		t.Fatal("DM", msgs, e)
	}
	blob, e := svc.Blobs.Open(msgs[0].Files[0].SHA)
	if e != nil {
		t.Fatal(e)
	}
	data, _ := io.ReadAll(blob)
	blob.Close()
	if string(data) != "image" {
		t.Fatal("local blob")
	}
	c, e := db.Read(ctx, store, func(q db.Queries) (db.Conversation, error) { return q.Conversation(thread) })
	if e != nil || c.Name != "forum-user" || c.Subject != "Forum thread" || c.Meta.Jump != "https://discord.com/channels/44/33/2" {
		t.Fatal(c, e)
	}
	if _, e = svc.Send(ctx, thread, "reply", "reply", "agent", []channel.File{{Filename: "out.txt", Data: []byte("out")}}); e != nil || !sent.Load() {
		t.Fatal("send", e)
	}
	if _, e = svc.Patch(ctx, thread, channel.Patch{Status: "closed"}); e != nil || !archived.Load() {
		t.Fatal("archive", e)
	}
	stop()
	<-done
	if err := a.gateway(ctx, sess); err == nil || !resumed.Load() || sess.id != "" {
		t.Fatal("resume and invalid session", err)
	}
	for i := range 2 {
		if i == 1 {
			if _, e = svc.Patch(ctx, dm, channel.Patch{Status: "closed"}); e != nil {
				t.Fatal(e)
			}
		}
		raw := fmt.Appendf(nil, `{"id":"%d","channel_id":"10","author":{"id":"77","username":"customer"},"content":"again"}`, i+7)
		if e = a.dispatch(ctx, sess, "MESSAGE_CREATE", raw); e != nil {
			t.Fatal(e)
		}
	}
	p, e := db.Read(ctx, store, func(q db.Queries) (db.Page, error) { return q.List(db.Filter{Limit: 10}) })
	if e != nil || len(p.Conversations) != 3 || p.Counts["closed"] != 2 {
		t.Fatal(p, e)
	}
}
func TestDiscordAutoTagsAndDMTopicButtons(t *testing.T) {
	t.Setenv("DESK_DISCORD_TOKEN", "")
	store := teststore.New()
	cfg, err := config.Open(t.Context(), store, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Get()
	s.Discord.Enabled = true
	s.Discord.AllowDMs = true
	s.Discord.Token = "bot-token"
	s.Discord.DMTags = []string{"Discord"}
	s.Discord.TopicPrompt = "Pick a category:"
	s.Discord.TopicOptions = []string{"Support", "Bug", "Legal"}
	if err := cfg.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	_ = store.Update(t.Context(), func(q db.Queries) error {
		return q.SetRule(db.Rule{ID: "r1", Kind: "discord_channel", Value: "22", Enabled: true, Tags: []string{"ZeroAggro", "Forum"}})
	})

	var promptBody map[string]any
	var callbackBody map[string]any
	var customID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && (r.URL.Path == "/channels/10/messages" || r.URL.Path == "/channels/33/messages"):
			_ = json.NewDecoder(r.Body).Decode(&promptBody)
			if rows, ok := promptBody["components"].([]any); ok && len(rows) > 0 {
				if row, ok := rows[0].(map[string]any); ok {
					if btns, ok := row["components"].([]any); ok && len(btns) >= 2 {
						customID, _ = btns[1].(map[string]any)["custom_id"].(string)
					}
				}
			}
			io.WriteString(w, `{"id":"prompt-1"}`)
		case r.Method == "POST" && r.URL.Path == "/interactions/900/tok123/callback":
			_ = json.NewDecoder(r.Body).Decode(&callbackBody)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected REST %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	svc := &channel.IngestService{Store: store, Blobs: channel.Blobs(t.TempDir())}
	a := New(svc, cfg)
	a.base = srv.URL
	sess := &session{token: "bot-token", bot: "99"}

	// 1. New DM triggers default DM tags + topic button prompt.
	dmPayload, _ := json.Marshal(obj{"id": "101", "channel_id": "10", "author": obj{"id": "77", "username": "alice"}, "content": "Hi!"})
	if err := a.dispatch(t.Context(), sess, "MESSAGE_CREATE", dmPayload); err != nil {
		t.Fatal(err)
	}
	if promptBody == nil || promptBody["content"] != "Pick a category:" || !strings.HasPrefix(customID, "desk_topic:") {
		t.Fatalf("expected DM topic prompt with custom_id, got body=%+v customID=%q", promptBody, customID)
	}

	// 2. Unauthorized user clicking button is ignored.
	badInter, _ := json.Marshal(obj{
		"id": "901", "type": 3, "token": "tokbad",
		"user": obj{"id": "88"},
		"data": obj{"custom_id": customID, "component_type": 2},
	})
	if err := a.dispatch(t.Context(), sess, "INTERACTION_CREATE", badInter); err != nil {
		t.Fatal(err)
	}
	if callbackBody != nil {
		t.Fatalf("expected unauthorized interaction ignored, got %+v", callbackBody)
	}

	// 3. Owner clicking "Bug" button adds "Bug" tag and updates Discord message.
	goodInter, _ := json.Marshal(obj{
		"id": "900", "type": 3, "token": "tok123",
		"user": obj{"id": "77"},
		"data": obj{"custom_id": customID, "component_type": 2},
		"message": obj{"components": []obj{{"components": []obj{{"custom_id": customID, "label": "Bug"}}}}},
	})
	if err := a.dispatch(t.Context(), sess, "INTERACTION_CREATE", goodInter); err != nil {
		t.Fatal(err)
	}
	if callbackBody == nil || callbackBody["type"] != float64(7) {
		t.Fatalf("expected UPDATE_MESSAGE callback, got %+v", callbackBody)
	}
	page, err := db.Read(t.Context(), store, func(q db.Queries) (db.Page, error) { return q.List(db.Filter{Channel: "discord", Limit: 10}) })
	if err != nil || len(page.Conversations) != 1 {
		t.Fatalf("list: %v %+v", err, page)
	}
	if got := page.Conversations[0].Tags; !slices.Equal(got, []string{"Discord", "Bug"}) {
		t.Fatalf("DM tags = %v, want [Discord Bug]", got)
	}

	// 4. Watched channel thread gets rule auto-tags.
	thPayload, _ := json.Marshal(obj{"id": "33", "guild_id": "44", "parent_id": "22", "owner_id": "78", "name": "Crash on login", "type": 11})
	if err := a.dispatch(t.Context(), sess, "THREAD_CREATE", thPayload); err != nil {
		t.Fatal(err)
	}
	page, _ = db.Read(t.Context(), store, func(q db.Queries) (db.Page, error) { return q.List(db.Filter{Channel: "discord", Limit: 10}) })
	foundForum := false
	for _, c := range page.Conversations {
		if c.Thread == "33" {
			foundForum = true
			if !slices.Equal(c.Tags, []string{"ZeroAggro", "Forum"}) {
				t.Fatalf("forum tags = %v", c.Tags)
			}
		}
	}
	if !foundForum {
		t.Fatal("forum conversation missing")
	}
}

func TestDiscordAutoReplyAndCloseButton(t *testing.T) {
	t.Setenv("DESK_DISCORD_TOKEN", "")
	store := teststore.New()
	cfg, err := config.Open(t.Context(), store, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Get()
	s.Discord.Enabled = true
	s.Discord.AllowDMs = true
	s.Discord.Token = "bot-token"
	s.AutoReply.DiscordEnabled = true
	s.AutoReply.DiscordCloseBtn = true
	s.AutoReply.SelfCloseEnabled = true
	if err := cfg.Save(t.Context(), s); err != nil {
		t.Fatal(err)
	}

	var autoBody map[string]any
	var closeCallback map[string]any
	var closeCustomID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && (r.URL.Path == "/channels/10/messages" || r.URL.Path == "/channels/33/messages"):
			_ = json.NewDecoder(r.Body).Decode(&autoBody)
			if rows, ok := autoBody["components"].([]any); ok && len(rows) > 0 {
				if row, ok := rows[0].(map[string]any); ok {
					if btns, ok := row["components"].([]any); ok && len(btns) > 0 {
						closeCustomID, _ = btns[0].(map[string]any)["custom_id"].(string)
					}
				}
			}
			io.WriteString(w, `{"id":"auto-1"}`)
		case r.Method == "POST" && r.URL.Path == "/interactions/950/tokclose/callback":
			_ = json.NewDecoder(r.Body).Decode(&closeCallback)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected REST %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	svc := &channel.IngestService{Store: store, Blobs: channel.Blobs(t.TempDir()), Config: cfg}
	a := New(svc, cfg)
	a.base = srv.URL
	svc.Adapters = map[string]channel.ChannelAdapter{"discord": a}
	sess := &session{token: "bot-token", bot: "99"}

	dmPayload, _ := json.Marshal(obj{"id": "201", "channel_id": "10", "author": obj{"id": "77", "username": "alice"}, "content": "Help me!"})
	if err := a.dispatch(t.Context(), sess, "MESSAGE_CREATE", dmPayload); err != nil {
		t.Fatal(err)
	}
	content, _ := autoBody["content"].(string)
	if !strings.Contains(content, "#1001") || !strings.HasPrefix(closeCustomID, "desk_close:") {
		t.Fatalf("expected Discord auto-reply with #1001 and Close button, got content=%q customID=%q", content, closeCustomID)
	}

	closeInter, _ := json.Marshal(obj{
		"id": "950", "type": 3, "token": "tokclose",
		"user": obj{"id": "77"},
		"data": obj{"custom_id": closeCustomID, "component_type": 2},
	})
	if err := a.dispatch(t.Context(), sess, "INTERACTION_CREATE", closeInter); err != nil {
		t.Fatal(err)
	}
	if closeCallback == nil || closeCallback["type"] != float64(7) {
		t.Fatalf("expected UPDATE_MESSAGE callback on close, got %+v", closeCallback)
	}
	convID := strings.TrimPrefix(closeCustomID, "desk_close:")
	conv, err := db.Read(t.Context(), store, func(q db.Queries) (db.Conversation, error) { return q.Conversation(convID) })
	if err != nil || conv.Status != "closed" {
		t.Fatalf("expected closed conversation, got %+v err=%v", conv, err)
	}

	// Bystander in a public forum thread cannot close the thread owner's ticket via text or Close button.
	_ = store.Update(t.Context(), func(q db.Queries) error {
		return q.SetRule(db.Rule{ID: "f1", Kind: "discord_channel", Value: "22", Enabled: true})
	})
	closeCustomID = ""
	closeCallback = nil
	thPayload, _ := json.Marshal(obj{"id": "33", "guild_id": "44", "parent_id": "22", "owner_id": "78", "name": "Bug report", "type": 11})
	if err := a.dispatch(t.Context(), sess, "THREAD_CREATE", thPayload); err != nil {
		t.Fatal(err)
	}
	// Route forum auto-reply REST calls through our test server too.
	ownerMsg, _ := json.Marshal(obj{"id": "301", "channel_id": "33", "guild_id": "44", "author": obj{"id": "78", "username": "owner"}, "content": "Help!"})
	_ = a.dispatch(t.Context(), sess, "MESSAGE_CREATE", ownerMsg)
	bystanderMsg, _ := json.Marshal(obj{"id": "302", "channel_id": "33", "guild_id": "44", "author": obj{"id": "88", "username": "bystander"}, "content": "me too"})
	if err := a.dispatch(t.Context(), sess, "MESSAGE_CREATE", bystanderMsg); err != nil {
		t.Fatal(err)
	}
	bystanderClose, _ := json.Marshal(obj{"id": "303", "channel_id": "33", "guild_id": "44", "author": obj{"id": "88", "username": "bystander"}, "content": "close"})
	if err := a.dispatch(t.Context(), sess, "MESSAGE_CREATE", bystanderClose); err != nil {
		t.Fatal(err)
	}
	page, _ := db.Read(t.Context(), store, func(q db.Queries) (db.Page, error) { return q.List(db.Filter{Channel: "discord", Limit: 10}) })
	var forumConv db.Conversation
	for _, c := range page.Conversations {
		if c.Thread == "33" {
			forumConv = c
		}
	}
	if forumConv.ID == "" || forumConv.Status != "open" {
		t.Fatalf("bystander closed forum thread via text: %+v", forumConv)
	}
	// Bystander clicking Close button (even after commenting) must be ignored.
	badBtn, _ := json.Marshal(obj{
		"id": "951", "type": 3, "token": "tokbad",
		"member": obj{"user": obj{"id": "88"}},
		"data":   obj{"custom_id": "desk_close:" + forumConv.ID, "component_type": 2},
	})
	if err := a.dispatch(t.Context(), sess, "INTERACTION_CREATE", badBtn); err != nil {
		t.Fatal(err)
	}
	forumConv, _ = db.Read(t.Context(), store, func(q db.Queries) (db.Conversation, error) { return q.Conversation(forumConv.ID) })
	if forumConv.Status != "open" {
		t.Fatalf("bystander closed forum thread via button: %+v", forumConv)
	}
}
