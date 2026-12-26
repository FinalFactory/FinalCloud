package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/finalfactory/finalcloud/modules/mail/internal/api"
	"github.com/finalfactory/finalcloud/modules/mail/internal/crypto"
	"github.com/finalfactory/finalcloud/modules/mail/internal/db"
	"github.com/finalfactory/finalcloud/modules/mail/internal/imapworker"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/nats-io/nats.go"
)

func main() {
	listenAddr := envOr("MAIL_MODULE_ADDR", ":8081")
	dbURL := envOr("DATABASE_URL", "postgres://finalcloud:finalcloud@localhost:5432/finalcloud?sslmode=disable")
	natsURL := envOr("NATS_URL", "nats://localhost:4222")
	blobDir := envOr("MAIL_BLOB_DIR", "./data/mail-blobs")

	master, err := sdk.LoadMasterKey()
	if err != nil {
		log.Fatal(err)
	}
	key := sdk.DeriveSubkey(master, "mail-credentials")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	box, err := crypto.NewBox(key)
	if err != nil {
		log.Fatalf("init crypto box: %v", err)
	}

	pool, err := db.Connect(ctx, dbURL)
	if err != nil {
		log.Fatalf("connect postgres: %v", err)
	}
	defer pool.Close()

	legacyRaw, err := crypto.NewBox(master)
	if err != nil {
		log.Fatal(err)
	}
	// Seamless one-time rewrap for accounts encrypted under the v0.3 HKDF salt.
	legacySaltBox, err := crypto.NewBox(deriveLegacySubkey(master, "mail-credentials"))
	if err != nil {
		log.Fatal(err)
	}
	if err = db.MigrateCredentialsMulti(ctx, pool, box, legacySaltBox, legacyRaw); err != nil {
		log.Printf("WARN: credential migration: %v", err)
	}
	nc, err := nats.Connect(natsURL, nats.Name("finalcloud-mod-mail"), nats.RetryOnFailedConnect(true), nats.MaxReconnects(-1))
	if err != nil {
		log.Fatal(err)
	}
	defer nc.Close()
	js, err := nc.JetStream()
	if err != nil {
		log.Fatal(err)
	}

	workers := imapworker.NewManager(ctx, pool, box, js, blobDir)
	if err := workers.Reconcile(ctx); err != nil {
		log.Printf("WARN: initial worker reconcile: %v", err)
	}
	defer workers.StopAll()

	srv := api.NewServer(pool, box, workers, blobDir)
	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srv.Routes(sdk.NewCoreKeyProvider(envOr("CORE_URL", "http://core:8080"), nil)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("FinalCloud Mail Module listening on %s", listenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("Shutting down FinalCloud Mail Module...")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutCtx)
}

func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

func deriveLegacySubkey(masterKey []byte, purpose string) []byte {
	extract := hmac.New(sha256.New, []byte("home"+"core-hkdf-v1"))
	extract.Write(masterKey)
	prk := extract.Sum(nil)
	expand := hmac.New(sha256.New, prk)
	expand.Write([]byte(purpose))
	expand.Write([]byte{0x01})
	return expand.Sum(nil)
}
