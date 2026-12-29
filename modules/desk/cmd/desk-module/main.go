package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/finalfactory/finalcloud/modules/desk/internal/api"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/discord"
	"github.com/finalfactory/finalcloud/modules/desk/internal/channel/email"
	"github.com/finalfactory/finalcloud/modules/desk/internal/config"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	secret := os.Getenv("FINALCLOUD_INTERNAL_SECRET")
	if secret == "" {
		log.Fatal("FINALCLOUD_INTERNAL_SECRET required")
	}
	pool, e := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if e != nil {
		log.Fatal("invalid DATABASE_URL")
	}
	defer pool.Close()
	store := db.Postgres{Pool: pool}
	if e = store.Migrate(ctx); e != nil {
		log.Fatal(e)
	}
	key := []byte(secret)
	if os.Getenv("FINALCLOUD_MASTER_KEY") != "" {
		key, e = sdk.LoadMasterKey()
		if e != nil {
			log.Fatal(e)
		}
	}
	settings, e := config.Open(ctx, store, key)
	if e != nil {
		log.Fatal(e)
	}
	nc, e := nats.Connect(config.Env("NATS_URL", nats.DefaultURL), nats.Name("finalcloud-desk"), nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1))
	if e != nil {
		log.Fatal(e)
	}
	defer nc.Close()
	js, e := nc.JetStream()
	if e != nil {
		log.Fatal(e)
	}
	svc := &channel.IngestService{Store: store, Blobs: channel.Blobs(filepath.Join(config.Env("DESK_DATA_DIR", "/data/desk"), "blobs")), Config: settings}
	svc.Publish = func(subject string, payload any) {
		id := uuid.NewString()
		raw, err := sdk.NewEnvelope(id, subject, "core.desk", payload)
		if err == nil {
			_, err = js.Publish(subject, raw, nats.MsgId(id), nats.AckWait(3*time.Second))
		}
		if err != nil {
			log.Printf("publish %s: %v", subject, err)
		}
	}
	core := strings.TrimRight(config.Env("CORE_URL", "http://core:8080"), "/")
	mail := &email.Adapter{Core: core, Mail: config.Env("MAIL_URL", config.Env("FINALCLOUD_MAIL_URL", "http://mail:8081")), Secret: secret, Service: svc, Config: settings}
	bot := discord.New(svc, settings)
	svc.Adapters = map[string]channel.ChannelAdapter{mail.Name(): mail, bot.Name(): bot}
	server := api.Server{Service: svc, Mail: mail, Discord: bot, Settings: settings, AI: sdk.NewAIClient(core, config.Env("FINALCLOUD_AI_TOKEN", secret))}
	go mail.Consume(ctx, js)
	go bot.Run(ctx)
	go svc.RunScheduler(ctx, func(err error) { log.Printf("snooze: %v", err) })
	srv := http.Server{Addr: config.Env("DESK_MODULE_ADDR", ":8087"), Handler: server.Routes(sdk.NewCoreKeyProvider(core, nil)), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 90 * time.Second, IdleTimeout: time.Minute}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		log.Print(err)
	}
}
