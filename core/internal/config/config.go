package config

import (
	"crypto/ed25519"
	"encoding/hex"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

type Config struct {
	ListenAddr         string
	DatabaseURL        string
	MasterKeyHex       string
	VaultKey           []byte
	TokenPublicKey     ed25519.PublicKey
	TokenPrivateKey    ed25519.PrivateKey
	InternalSecret     string
	AllowedOrigins     []string
	TrustedProxies     []netip.Prefix
	NATSHost           string
	NATSPort           int
	NATSDataDir        string
	WebDir             string
	ModulesDir         string
	DockerSock         string
	DockerNetwork      string
	DataHostDir        string
	ModuleRegistry     string
	ModuleTag          string
	CoreInternalURL    string
	NATSInternalURL    string
	DefaultOllamaURL   string
	DefaultOllamaModel string
	TailscaleAuthKey   string
	FinanceURL         string
	AccountingURL      string
	DeskURL            string
	MailURL            string
	CalendarURL        string
	LLMURL             string
	TailscaleURL       string
	SkinsDir           string
}

func Load() Config {
	cfg := Config{
		ListenAddr:         envOr("FINALCLOUD_ADDR", ":8080"),
		DatabaseURL:        envOr("DATABASE_URL", "postgres://finalcloud:finalcloud@localhost:5432/finalcloud?sslmode=disable"),
		NATSHost:           envOr("FINALCLOUD_NATS_HOST", "0.0.0.0"),
		NATSPort:           envIntOr("FINALCLOUD_NATS_PORT", 4222),
		NATSDataDir:        envOr("FINALCLOUD_NATS_DIR", "./data/nats"),
		WebDir:             envOr("FINALCLOUD_WEB_DIR", "../web/dist"),
		ModulesDir:         envOr("FINALCLOUD_MODULES_DIR", "../modules"),
		DockerSock:         envOr("FINALCLOUD_DOCKER_SOCK", "/var/run/docker.sock"),
		DockerNetwork:      strings.TrimSpace(os.Getenv("FINALCLOUD_DOCKER_NETWORK")),
		DataHostDir:        strings.TrimSpace(os.Getenv("FINALCLOUD_DATA_HOST_DIR")),
		ModuleRegistry:     strings.TrimRight(strings.TrimSpace(os.Getenv("FINALCLOUD_MODULE_REGISTRY")), "/"),
		ModuleTag:          strings.TrimSpace(os.Getenv("FINALCLOUD_MODULE_TAG")),
		CoreInternalURL:    envOr("FINALCLOUD_CORE_INTERNAL_URL", "http://core:8080"),
		NATSInternalURL:    envOr("FINALCLOUD_NATS_INTERNAL_URL", "nats://core:4222"),
		DefaultOllamaURL:   envOr("OLLAMA_URL", "http://host.docker.internal:11434"),
		DefaultOllamaModel: envOr("OLLAMA_MODEL", "qwen3.5:4b"),
		TailscaleAuthKey:   strings.TrimSpace(os.Getenv("TAILSCALE_AUTH_KEY")),
		CalendarURL:        os.Getenv("FINALCLOUD_CALENDAR_URL"),
		LLMURL:             os.Getenv("FINALCLOUD_LLM_URL"),
		TailscaleURL:       os.Getenv("FINALCLOUD_TAILSCALE_URL"),
		SkinsDir:           envOr("FINALCLOUD_SKINS_DIR", "../skins"),
		FinanceURL:         envOr("FINALCLOUD_FINANCE_URL", "http://finance:8085"),
		AccountingURL:      envOr("FINALCLOUD_ACCOUNTING_URL", "http://accounting:8086"),
		DeskURL:            envOr("FINALCLOUD_DESK_URL", "http://desk:8087"),
		MailURL:            os.Getenv("FINALCLOUD_MAIL_URL"),
	}

	master, err := sdk.LoadMasterKey()
	if err != nil {
		log.Fatal(err)
	}
	cfg.MasterKeyHex = hex.EncodeToString(master)
	cfg.VaultKey = sdk.DeriveSubkey(master, "core-vault")
	cfg.TokenPublicKey, cfg.TokenPrivateKey = sdk.DeriveTokenKeyPair(master)
	cfg.InternalSecret = envOr("FINALCLOUD_INTERNAL_SECRET", hex.EncodeToString(sdk.DeriveSubkey(master, "internal-service-auth")))
	for _, value := range strings.Split(os.Getenv("FINALCLOUD_ALLOWED_ORIGINS"), ",") {
		origin := strings.TrimSpace(value)
		if origin == "" {
			continue
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || origin != u.Scheme+"://"+u.Host {
			log.Fatalf("invalid allowed origin %q", origin)
		}
		cfg.AllowedOrigins = append(cfg.AllowedOrigins, origin)
	}
	for _, value := range strings.Split(os.Getenv("FINALCLOUD_TRUSTED_PROXIES"), ",") {
		cidr := strings.TrimSpace(value)
		if cidr == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			log.Fatalf("invalid trusted proxy CIDR %q", cidr)
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, prefix)
	}
	return cfg
}

func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

func envIntOr(k string, fallback int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// IsHTTPS trusts a forwarded scheme only from a configured reverse proxy.
func (cfg Config) IsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if r.Header.Get("X-Forwarded-Proto") != "https" {
		return false
	}
	remote, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	for _, prefix := range cfg.TrustedProxies {
		if prefix.Contains(remote.Addr().Unmap()) {
			return true
		}
	}
	return false
}

func (cfg Config) AllowOrigin(r *http.Request) bool {
	if len(r.Header.Values("Origin")) > 1 {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" || slices.Contains(cfg.AllowedOrigins, origin) {
		return true
	}
	scheme := "http"
	if cfg.IsHTTPS(r) {
		scheme = "https"
	}
	return origin == scheme+"://"+r.Host
}
