package email

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/finalfactory/finalcloud/modules/desk/internal/channel"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	"github.com/finalfactory/finalcloud/modules/desk/internal/teststore"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/nats-io/nats.go"
)

func TestJetStreamIntake(t *testing.T) {
	addr := os.Getenv("DESK_TEST_NATS_URL")
	if addr == "" {
		t.Skip("requires disposable DESK_TEST_NATS_URL")
	}
	nc, e := nats.Connect(addr)
	if e != nil {
		t.Fatal(e)
	}
	defer nc.Close()
	js, e := nc.JetStream()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = js.StreamInfo(sdk.StreamName); e != nats.ErrStreamNotFound {
		t.Fatal("use a disposable empty server")
	}
	if _, e = js.AddStream(&nats.StreamConfig{Name: sdk.StreamName, Subjects: []string{"mail.>"}, Storage: nats.MemoryStorage}); e != nil {
		t.Fatal(e)
	}
	defer js.DeleteStream(sdk.StreamName)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := teststore.New()
	cfg, e := config.Open(ctx, store, []byte("test"))
	if e != nil {
		t.Fatal(e)
	}
	if e = store.Update(ctx, func(q db.Queries) error { return q.SetRule(rule("mailbox", "a")) }); e != nil {
		t.Fatal(e)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			json.NewEncoder(w).Encode(map[string]string{"token": "test"})
			return
		}
		json.NewEncoder(w).Encode(Detail{Account: "a", From: "user@example.org", Plain: "test"})
	}))
	defer up.Close()
	filtered := make(chan struct{}, 1)
	svc := &channel.IngestService{Store: store, Publish: func(k string, v any) {
		if k == sdk.SubjectDeskConversationUpdated {
			filtered <- struct{}{}
		}
	}}
	a := Adapter{Core: up.URL, Mail: up.URL, Service: svc, Config: cfg, Secret: "mock"}
	for _, topic := range []string{sdk.SubjectMailReceived, sdk.SubjectMailEnriched} {
		payload := map[string]string{"message_id": "one"}
		if topic == sdk.SubjectMailEnriched {
			payload["category"] = "spam"
		}
		raw, _ := sdk.NewEnvelope(topic, topic, "core.mail", payload)
		if _, e = js.Publish(topic, raw); e != nil {
			t.Fatal(e)
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); a.Consume(ctx, js) }()
	select {
	case <-filtered:
	case <-time.After(5 * time.Second):
		t.Error("event processing timed out")
	}
	cancel()
	<-done
	p, e := db.Read(context.WithoutCancel(ctx), store, func(q db.Queries) (db.Page, error) { return q.List(db.Filter{Limit: 2}) })
	if e != nil || p.Counts["closed"] != 1 {
		t.Fatal(p, e)
	}
}
