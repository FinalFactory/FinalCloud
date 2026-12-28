package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/discord"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/email"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	"github.com/finalfactory/finalcloud/modules/desk/internal/teststore"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/finalfactory/finalcloud/sdk/go/moduletest"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fixture struct {
	Server
	t                                         *testing.T
	h                                         http.Handler
	token                                     string
	sends, flags, fetches, exchanges, aiCalls atomic.Int32
	pushes                                    []sdk.PushNotificationEvent
	upstream                                  string
}

func setup(t *testing.T, store db.Store) *fixture {
	t.Helper()
	t.Setenv("DESK_DISCORD_TOKEN", "")
	f := &fixture{t: t}
	pub, priv := sdk.DeriveTokenKeyPair([]byte("test signing key"))
	cfg, e := config.Open(t.Context(), store, []byte("internal test"))
	if e != nil {
		t.Fatal(e)
	}
	f.Settings = cfg
	f.Service = &channel.IngestService{Store: store, Blobs: channel.Blobs(t.TempDir()), Config: cfg, Publish: func(k string, v any) {
		if k == sdk.SubjectNotifyPush {
			f.pushes = append(f.pushes, v.(sdk.PushNotificationEvent))
		}
	}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/internal/service-token" {
			f.exchanges.Add(1)
			var b struct {
				Module   string `json:"module_id"`
				Audience string
				Scopes   []string
			}
			if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer mock" || json.NewDecoder(r.Body).Decode(&b) != nil || b.Module != "core.desk" || b.Audience != "core.mail" || len(b.Scopes) != 1 {
				t.Error("wrong token request")
				w.WriteHeader(403)
				return
			}
			token, _ := sdk.IssueModuleTokenEd25519(priv, sdk.ModuleClaims{ModuleID: b.Module, Audience: b.Audience, API: b.Scopes})
			json.NewEncoder(w).Encode(object{"token": token})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/v1/") {
			f.ai(w, r)
			return
		}
		claims, e := sdk.VerifyModuleTokenEd25519(pub, r.Header.Get(sdk.HeaderModuleToken), "core.mail")
		if e != nil {
			t.Error(e)
			w.WriteHeader(401)
			return
		}
		scope := func(name string) {
			if !claims.HasAPI("mail:" + name) {
				t.Error("missing", name)
			}
		}
		switch {
		case r.URL.Path == "/accounts":
			scope("read_list")
			io.WriteString(w, `{"accounts":[{"id":"a","email_address":"box@example.com","username":"private"}]}`)
		case r.URL.Path == "/labels":
			scope("read_list")
			io.WriteString(w, `{"labels":[{"name":"support"}]}`)
		case r.URL.Path == "/send":
			scope("send")
			f.sends.Add(1)
			var req struct {
				Account            string `json:"account_id"`
				To, CC, References []string
				Subject            string
				Reply              string `json:"in_reply_to"`
				Attachments        []struct {
					Data []byte `json:"data_base64"`
				}
			}
			// Mail's SMTP validation requires the angle brackets that its IMAP parser removes.
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil || req.Account != "a" || req.Subject != "Re: [#1001] Login" || req.Reply != "<hdr-m4>" || !slices.Contains(req.References, "<hdr-m4>") || !slices.Contains(req.To, "alice@example.org") || !slices.Contains(req.CC, "cc@example.org") || len(req.Attachments) != 1 || string(req.Attachments[0].Data) != "hello" {
				t.Errorf("bad submission %+v", req)
			}
			io.WriteString(w, `{"id":"sent","message_id":"response-hdr"}`)
		case r.Method == "PATCH":
			scope("update_flags")
			var b map[string]bool
			if json.NewDecoder(r.Body).Decode(&b) != nil || !b["is_read"] || !b["is_spam"] || !b["block_sender"] || !strings.HasPrefix(r.URL.Path, "/messages/m") {
				t.Error("invalid spam patch")
			}
			f.flags.Add(1)
			io.WriteString(w, "{}")
		case r.Method == "POST" && r.URL.Path == "/spam/block":
			scope("update_flags")
			var b map[string]string
			if json.NewDecoder(r.Body).Decode(&b) != nil || (b["kind"] != "sender" && b["kind"] != "domain") || b["value"] == "" || b["source"] != "desk" {
				t.Errorf("invalid spam block payload: %+v", b)
			}
			w.WriteHeader(201)
			io.WriteString(w, `{"moved_to_spam":1}`)
		case strings.Contains(r.URL.Path, "/attachments/"):
			scope("read_attachments")
			io.WriteString(w, "hello")
		case strings.HasPrefix(r.URL.Path, "/messages/"):
			scope("read_body")
			f.fetches.Add(1)
			id := strings.TrimPrefix(r.URL.Path, "/messages/")
			d := email.Detail{ID: id, Account: "a", Address: "box@example.com", From: "Alice@EXAMPLE.ORG", Name: "Alice", CC: []string{"cc@example.org"}, Subject: "Login", Header: "<hdr-" + id + ">", Plain: "Need help with aardvark\nOn Monday A wrote:\n> old"}
			switch id {
			case "m1":
				d.Files = []db.Attachment{{ID: "f", Filename: "readme.txt", ContentType: "text/plain", Size: 5}}
			case "m2":
				d.Subject = "Changed"
				d.Reply = "<hdr-m1>"
			case "m3":
				d.Subject = "Other"
				d.References = "missing <hdr-m2>"
			case "m4":
				d.Subject = "AW: Other"
			case "m5":
				d.Subject = "Reply again"
				d.Reply = "response-hdr"
			default:
				d.Subject = id
				d.From = id + "@example.org"
			}
			json.NewEncoder(w).Encode(d)
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(upstream.Close)
	f.upstream = upstream.URL
	f.Mail = &email.Adapter{Core: upstream.URL, Mail: upstream.URL, Secret: "mock", Service: f.Service, Config: cfg}
	f.Discord = discord.New(f.Service, cfg)
	f.Service.Adapters = map[string]channel.ChannelAdapter{"email": f.Mail, "discord": f.Discord}
	f.h = f.Routes(sdk.NewStaticKeyProvider(pub))
	f.token, e = sdk.IssueModuleTokenEd25519(priv, sdk.ModuleClaims{ModuleID: "core", Subject: "operator", Audience: "core.desk", Role: "admin"})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func (f *fixture) request(method, path string, body any, code int) *httptest.ResponseRecorder {
	f.t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set(sdk.HeaderModuleToken, f.token)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != code {
		f.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	return w
}
func (f *fixture) call(method, path string, b any) string {
	f.t.Helper()
	return f.request(method, path, b, 200).Body.String()
}
func (f *fixture) receive(id string) {
	f.t.Helper()
	if e := f.Mail.Handle(f.t.Context(), sdk.SubjectMailReceived, []byte(`{"message_id":"`+id+`"}`), false); e != nil {
		f.t.Fatal(e)
	}
}
func (f *fixture) conversation(id string) db.Conversation {
	f.t.Helper()
	var d struct{ Conversation db.Conversation }
	if e := json.Unmarshal([]byte(f.call("GET", "/conversations/"+id, nil)), &d); e != nil {
		f.t.Fatal(e)
	}
	return d.Conversation
}
func TestUIAuthManifest(t *testing.T) {
	f := setup(t, teststore.New())
	moduletest.CheckUI(t, "core.desk", f.Routes)
	if _, e := sdk.LoadManifest("../../module.yaml"); e != nil {
		t.Fatal(e)
	}
	_, priv := sdk.DeriveTokenKeyPair([]byte("test signing key"))
	f.token, _ = sdk.IssueModuleTokenEd25519(priv, sdk.ModuleClaims{ModuleID: "core.mail", Audience: "core.desk", API: []string{"*"}})
	f.request("GET", "/settings", nil, 403)
	f.token, _ = sdk.IssueModuleTokenEd25519(priv, sdk.ModuleClaims{ModuleID: "core", Audience: "core.mail"})
	f.request("GET", "/conversations", nil, 401)
	f.token = ""
	f.request("GET", "/healthz", nil, 200)
	f.request("GET", "/search?q=foo", nil, 401)
}
func TestMemoryDesk(t *testing.T) { exercise(t, teststore.New()) }
func TestPostgresDesk(t *testing.T) {
	uri := config.Env("DESK_TEST_DATABASE_URL", os.Getenv("DATABASE_URL"))
	if uri == "" {
		t.Skip("set DESK_TEST_DATABASE_URL or DATABASE_URL")
	}
	ctx := t.Context()
	// Only a new, test-owned database may be mutated, even when DATABASE_URL points to a running instance.
	admin, e := pgxpool.New(ctx, uri)
	if e != nil {
		t.Fatal(e)
	}
	defer admin.Close()
	name := "desk_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, e = admin.Exec(ctx, "CREATE DATABASE "+name); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+name); err != nil {
			t.Error(err)
		}
	}()
	cfg := admin.Config()
	cfg.ConnConfig.Database = name
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer pool.Close()
	store := db.Postgres{Pool: pool}
	for range 2 {
		if e = store.Migrate(ctx); e != nil {
			t.Fatal(e)
		}
	}
	var n int
	if e = pool.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname='desk' AND indexdef LIKE '%gin_trgm_ops%'`).Scan(&n); e != nil || n != 4 {
		t.Fatalf("trgm indexes %d: %v", n, e)
	}
	if e = pool.QueryRow(ctx, "SELECT count(*) FROM desk.canned_responses").Scan(&n); e != nil || n != 3 {
		t.Fatal("seed", n, e)
	}
	exercise(t, store)
}
func exercise(t *testing.T, store db.Store) {
	f := setup(t, store)
	ctx := t.Context()
	if e := f.Mail.Handle(ctx, sdk.SubjectMailReceived, []byte(`{"message_id":"old","backfill":true}`), false); e != nil || f.fetches.Load() != 0 {
		t.Fatal("backfill", e)
	}
	f.receive("m1")
	if len(f.pushes) != 0 {
		t.Fatal("unwatched")
	}
	f.call("POST", "/intake-rules", object{"kind": "email_mailbox", "value": "a"})
	if s := f.call("GET", "/mail-sources", nil); !strings.Contains(s, "support") || strings.Contains(s, "private") {
		t.Fatal(s)
	}
	f.receive("m1")
	f.receive("m1")
	if len(f.pushes) != 1 || f.pushes[0].Priority != "high" || !strings.HasPrefix(f.pushes[0].DeepLink, "finalcloud://desk/conv/") {
		t.Fatal(f.pushes)
	}
	id := strings.TrimPrefix(f.pushes[0].DeepLink, "finalcloud://desk/conv/")
	path := "/conversations/" + id
	var detail struct {
		Messages []db.Message
		Contact  db.Contact
	}
	if e := json.Unmarshal([]byte(f.call("GET", path, nil)), &detail); e != nil || len(detail.Messages) != 1 {
		t.Fatal(e)
	}
	m := detail.Messages[0]
	if m.Body != "Need help with aardvark" || !strings.Contains(m.Raw, "> old") || len(m.Files) != 1 {
		t.Fatal(m)
	}
	if w := f.request("GET", "/attachments/"+m.Files[0].ID, nil, 200); w.Body.String() != "hello" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatal("download")
	}
	for i, status := range []string{"waiting", "closed", "snoozed"} {
		f.call("PATCH", path, object{"status": status, "snoozed_until": time.Now().Add(time.Hour)})
		f.receive(fmt.Sprintf("m%d", i+2))
		if c := f.conversation(id); c.Status != "open" || c.Unread != i+2 || c.Until != nil {
			t.Fatal(c)
		}
	}
	if f.exchanges.Load() != 3 {
		t.Fatal("scope cache", f.exchanges.Load())
	}
	f.call("PATCH", path, object{"status": "snoozed", "snoozed_until": time.Now().Add(time.Minute), "mark_read": true, "tags": []string{"bug"}})
	if e := f.Service.Wake(ctx, time.Now().Add(time.Hour)); e != nil || f.conversation(id).Status != "open" || len(f.pushes) != 5 {
		t.Fatal("wake", e)
	}
	for _, url := range []string{"/widget", "/search?q=aardvark", "/search?q=Alice", "/search?q=example.org", "/conversations?tag=bug&status=open&channel=email&limit=1"} {
		if res := f.call("GET", url, nil); !strings.Contains(res, id) {
			t.Fatal(url, res)
		}
	}
	f.call("POST", path+"/messages", object{"type": "note", "body_text": "private note"})
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	if e := writer.WriteField("type", "note"); e != nil {
		t.Fatal(e)
	}
	if e := writer.WriteField("body_text", "attachment test"); e != nil {
		t.Fatal(e)
	}
	part, e := writer.CreateFormFile("attachments", "unsafe.html")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = io.WriteString(part, "<script>alert(1)</script>"); e != nil {
		t.Fatal(e)
	}
	if e = writer.Close(); e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", path+"/messages", &form)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set(sdk.HeaderModuleToken, f.token)
	out := httptest.NewRecorder()
	f.h.ServeHTTP(out, req)
	var note db.Message
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &note) != nil || note.Direction != "note" || len(note.Files) != 1 {
		t.Fatal("multipart note", out.Body)
	}
	download := f.request("GET", "/attachments/"+note.Files[0].ID, nil, 200)
	if download.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatal("unsafe download")
	}
	if f.sends.Load() != 0 {
		t.Fatal("note escaped")
	}
	f.call("POST", path+"/messages", object{"type": "reply", "body_text": "Hello", "attachments": []object{{"filename": "a.txt", "content_type": "text/plain", "data": "aGVsbG8="}}})
	if f.sends.Load() != 1 {
		t.Fatal("missing reply")
	}
	f.receive("m5")
	if f.conversation(id).Unread != 1 {
		t.Fatal("outbound references")
	}
	if e := f.Mail.Handle(ctx, sdk.SubjectMailEnriched, []byte(`{"message_id":"m1","category":"spam"}`), false); e != nil || f.conversation(id).Status != "open" {
		t.Fatal("dismissed worked thread", e)
	}
	for _, category := range []string{"spam", "newsletter", "deleted"} {
		f.receive(category)
		last := strings.TrimPrefix(f.pushes[len(f.pushes)-1].DeepLink, "finalcloud://desk/conv/")
		topic := sdk.SubjectMailEnriched
		if category == "deleted" {
			topic = sdk.SubjectMailUpdated
		}
		raw, _ := json.Marshal(object{"message_id": category, "category": category, "is_deleted": category == "deleted"})
		if e := f.Mail.Handle(ctx, topic, raw, false); e != nil {
			t.Fatal(e)
		}
		if c := f.conversation(last); c.Status != "closed" || !slices.Contains(c.Tags, "auto-filtered") {
			t.Fatal(c)
		}
	}
	f.call("POST", path+"/spam", nil)
	if c := f.conversation(id); f.flags.Load() != 5 || c.Status != "closed" || !slices.Contains(c.Tags, "spam") || !strings.Contains(f.call("GET", "/intake-rules", nil), "alice@example.org") {
		t.Fatal("spam", c, f.flags.Load())
	}
	person := detail.Contact.ID
	cp := "/contacts/" + person
	f.call("PATCH", cp, object{"display_name": "Alicia", "notes": "Important", "tags": []string{"vip"}})
	f.call("POST", cp+"/identities", object{"channel": "email", "external_id": "Alt@example.org"})
	f.request("POST", cp+"/identities", object{"channel": "email", "external_id": "alt@example.org"}, 409)
	other, e := f.Service.Ingest(ctx, channel.Incoming{Channel: "discord", Name: "Discord User", Identity: "11", Handle: "@test", External: "30", Thread: "100", MatchIDs: []string{"100"}, Body: "Hello", Meta: db.Meta{DM: true, DiscordUser: "11"}})
	if e != nil {
		t.Fatal(e)
	}
	src := f.conversation(other).ContactID
	abort := errors.New("rollback")
	if e = store.Update(ctx, func(q db.Queries) error {
		if e := q.Merge(person, src); e != nil {
			return e
		}
		return abort
	}); !errors.Is(e, abort) || f.conversation(other).ContactID != src {
		t.Fatal("rollback", e)
	}
	f.call("POST", cp+"/merge", object{"source_contact_id": src})
	f.request("GET", "/contacts/"+src, nil, 404)
	if s := f.call("GET", cp, nil); !strings.Contains(s, "@test") || !strings.Contains(s, other) || !strings.Contains(s, "alt@example.org") || !strings.Contains(s, "Important") {
		t.Fatal(s)
	}
	if f.conversation(other).ContactID != person {
		t.Fatal("ownership")
	}
	var canned db.Canned
	if e = json.Unmarshal([]byte(f.call("POST", "/canned-responses", object{"shortcut": "/test", "title": "Test", "body": "Hi"})), &canned); e != nil {
		t.Fatal(e)
	}
	url := "/canned-responses/" + canned.ID
	f.call("PUT", url, object{"shortcut": "/test", "title": "Test", "body": "Updated"})
	if !strings.Contains(f.call("GET", "/canned-responses", nil), "Updated") {
		t.Fatal("edit")
	}
	f.call("DELETE", url, nil)
	f.call("PUT", "/settings", object{"discord": object{"token": "protected-bot-token"}})
	if s := f.call("GET", "/settings", nil); strings.Contains(s, "protected-bot-token") || !strings.Contains(s, `"token_saved":true`) {
		t.Fatal("secret redaction")
	}
	// Subject fallback must expire, and a forged RFC ID cannot cross accounts.
	old := channel.Incoming{Channel: "email", Identity: "previous@example.org", Name: "Previous", External: "past", Thread: "past", Subject: "Old", Meta: db.Meta{Account: "a", Normalized: "old"}, Created: time.Now().Add(-31 * 24 * time.Hour)}
	oldID, e := f.Service.Ingest(ctx, old)
	if e != nil {
		t.Fatal(e)
	}
	old.Created = time.Now()
	old.External = "fresh"
	old.Thread = "fresh"
	fresh, e := f.Service.Ingest(ctx, old)
	if e != nil || fresh == oldID {
		t.Fatal("30 day fallback", e)
	}
	old.External = "forged"
	old.MatchIDs = []string{"fresh"}
	old.Meta.Account = "b"
	different, e := f.Service.Ingest(ctx, old)
	if e != nil || different == fresh {
		t.Fatal("cross-account match", e)
	}
}

func TestAutoReplyTicketThreadingAndSelfClose(t *testing.T) {
	store := teststore.New()
	pub, priv := sdk.DeriveTokenKeyPair([]byte("test signing key"))
	cfg, err := config.Open(t.Context(), store, []byte("internal test"))
	if err != nil {
		t.Fatal(err)
	}
	type sentMail struct {
		Subject   string   `json:"subject"`
		BodyPlain string   `json:"body_plain"`
		To        []string `json:"to"`
		AutoReply bool     `json:"auto_reply"`
	}
	var sent []sentMail
	var pushes []sdk.PushNotificationEvent
	svc := &channel.IngestService{Store: store, Blobs: channel.Blobs(t.TempDir()), Config: cfg, Publish: func(k string, v any) {
		if k == sdk.SubjectNotifyPush {
			pushes = append(pushes, v.(sdk.PushNotificationEvent))
		}
	}}
	mailBox := map[string]email.Detail{
		"t1": {ID: "t1", Account: "a", Address: "support@finalfactory.de", From: "Alice <alice@example.org>", Name: "Alice", Subject: "App crash", Header: "<t1>", Plain: "It crashed on launch"},
		"t2": {ID: "t2", Account: "a", Address: "support@finalfactory.de", From: "Alice <alice@example.org>", Name: "Alice", Subject: "Extra logs for #1001", Header: "<t2>", Plain: "Here is more info"},
		"t3": {ID: "t3", Account: "a", Address: "support@finalfactory.de", From: "Evil <evil@example.org>", Name: "Evil", Subject: "Trying to hijack", Header: "<t3>", Plain: "#1001 close"},
		"t4": {ID: "t4", Account: "a", Address: "support@finalfactory.de", From: "Alice <alice@example.org>", Name: "Alice", Subject: "Re: [#1001] App crash", Header: "<t4>", Plain: "#1001 close"},
		"t5": {ID: "t5", Account: "a", Address: "support@finalfactory.de", From: "Alice <alice@example.org>", Name: "Alice", Subject: "Re: [#1001] App crash", Header: "<t5>", Plain: "Actually it happened again"},
		"t6": {ID: "t6", Account: "a", Address: "support@finalfactory.de", From: "Spammer <promo@bad.test>", Name: "Promo", Subject: "Buy now", Header: "<t6>", Plain: "Special offer"},
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/internal/service-token":
			tok, _ := sdk.IssueModuleTokenEd25519(priv, sdk.ModuleClaims{ModuleID: "core.desk", Audience: "core.mail", API: []string{"mail:read_body", "mail:send"}})
			json.NewEncoder(w).Encode(object{"token": tok})
		case r.URL.Path == "/send":
			var req sentMail
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			sent = append(sent, req)
			json.NewEncoder(w).Encode(object{"id": fmt.Sprintf("auto-%d", len(sent)), "message_id": fmt.Sprintf("<auto-%d@local>", len(sent))})
		case strings.HasPrefix(r.URL.Path, "/messages/"):
			id := strings.TrimPrefix(r.URL.Path, "/messages/")
			json.NewEncoder(w).Encode(mailBox[id])
		default:
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	mailAdapter := &email.Adapter{Core: upstream.URL, Mail: upstream.URL, Secret: "mock", Service: svc, Config: cfg}
	discordAdapter := discord.New(svc, cfg)
	svc.Adapters = map[string]channel.ChannelAdapter{"email": mailAdapter, "discord": discordAdapter}
	srv := Server{Service: svc, Mail: mailAdapter, Discord: discordAdapter, Settings: cfg}
	h := srv.Routes(sdk.NewStaticKeyProvider(pub))
	tok, _ := sdk.IssueModuleTokenEd25519(priv, sdk.ModuleClaims{ModuleID: "core", Subject: "op", Audience: "core.desk", Role: "admin"})
	call := func(method, path string, body any) string {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set(sdk.HeaderModuleToken, tok)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s %s -> %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	call("POST", "/intake-rules", object{"kind": "email_mailbox", "value": "a"})
	s := cfg.Get()
	s.AutoReply.EmailEnabled = true
	call("PUT", "/settings", object{"auto_reply": s.AutoReply})

	recv := func(id string) {
		t.Helper()
		if err := mailAdapter.Handle(t.Context(), sdk.SubjectMailReceived, []byte(`{"message_id":"`+id+`"}`), false); err != nil {
			t.Fatal(err)
		}
	}

	// 1. New ticket triggers single auto-reply with #1001 and AutoReply flag.
	recv("t1")
	if len(sent) != 1 || !sent[0].AutoReply || sent[0].Subject != "Re: [#1001] App crash" || !strings.Contains(sent[0].BodyPlain, "#1001") || !strings.Contains(sent[0].BodyPlain, "Alice") {
		t.Fatalf("unexpected auto-reply: %+v", sent)
	}
	// Search by ticket number finds it.
	if res := call("GET", "/search?q=%231001", nil); !strings.Contains(res, "#1001 · App crash") {
		t.Fatalf("ticket search failed: %s", res)
	}
	// 2. Follow-up referencing #1001 without headers threads into #1001 and does NOT auto-reply again.
	recv("t2")
	if len(sent) != 1 {
		t.Fatalf("expected no second auto-reply, got %d", len(sent))
	}
	convID := strings.TrimPrefix(pushes[0].DeepLink, "finalcloud://desk/conv/")
	var detail struct {
		Conversation db.Conversation
		Messages     []db.Message
	}
	json.Unmarshal([]byte(call("GET", "/conversations/"+convID, nil)), &detail)
	if detail.Conversation.TicketNumber != 1001 || len(detail.Messages) != 3 || !detail.Messages[1].Meta.AutoReply {
		t.Fatalf("unexpected thread state: conv=%+v msgs=%d", detail.Conversation, len(detail.Messages))
	}

	// 3. Another sender cannot close Alice's #1001 ticket.
	recv("t3")
	json.Unmarshal([]byte(call("GET", "/conversations/"+convID, nil)), &detail)
	if detail.Conversation.Status != "open" {
		t.Fatalf("stranger closed Alice's ticket: %+v", detail.Conversation)
	}

	// 4. Alice sends "#1001 close" -> closes ticket, sends close confirmation, no push alert.
	pushesBefore := len(pushes)
	sendsBefore := len(sent)
	recv("t4")
	json.Unmarshal([]byte(call("GET", "/conversations/"+convID, nil)), &detail)
	if detail.Conversation.Status != "closed" || detail.Conversation.Unread != 0 {
		t.Fatalf("ticket not self-closed: %+v", detail.Conversation)
	}
	if len(pushes) != pushesBefore {
		t.Fatalf("self-close should not send push notification")
	}
	if len(sent) != sendsBefore+1 || !sent[len(sent)-1].AutoReply || !strings.Contains(sent[len(sent)-1].BodyPlain, "#1001") {
		t.Fatalf("missing close confirmation: %+v", sent)
	}

	// 5. Alice replies again -> reopens the closed ticket without sending another welcome auto-reply.
	sendsBefore = len(sent)
	recv("t5")
	json.Unmarshal([]byte(call("GET", "/conversations/"+convID, nil)), &detail)
	if detail.Conversation.Status != "open" || len(sent) != sendsBefore {
		t.Fatalf("reopen failed: status=%s sends=%d", detail.Conversation.Status, len(sent)-sendsBefore)
	}

	// 6. Delayed Ollama spam filter still auto-closes an unworked ticket even if auto-reply was sent.
	recv("t6")
	spamConvID := strings.TrimPrefix(pushes[len(pushes)-1].DeepLink, "finalcloud://desk/conv/")
	if err := mailAdapter.Handle(t.Context(), sdk.SubjectMailEnriched, []byte(`{"message_id":"t6","category":"spam"}`), false); err != nil {
		t.Fatal(err)
	}
	json.Unmarshal([]byte(call("GET", "/conversations/"+spamConvID, nil)), &detail)
	if detail.Conversation.Status != "closed" || !slices.Contains(detail.Conversation.Tags, "auto-filtered") {
		t.Fatalf("spam filter blocked by auto-reply: %+v", detail.Conversation)
	}
}
