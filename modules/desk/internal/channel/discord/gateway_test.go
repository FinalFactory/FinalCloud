package discord

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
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
