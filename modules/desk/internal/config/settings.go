package config

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"net/url"
	"os"
	"sync"

	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

type Settings struct {
	Email struct {
		FilterAutomated bool `json:"filter_automated"`
		FilterSpam      bool `json:"filter_spam"`
	} `json:"email"`
	Discord struct {
		Enabled  bool   `json:"enabled"`
		AllowDMs bool   `json:"allow_dms"`
		Archive  bool   `json:"auto_archive_on_close"`
		Token    string `json:"token,omitempty"`
		Saved    bool   `json:"token_saved"`
	} `json:"discord"`
	AI struct {
		Provider    string `json:"provider"`
		OllamaURL   string `json:"ollama_url"`
		OllamaModel string `json:"ollama_model"`
		OpenAIURL   string `json:"openai_base_url"`
		OpenAIModel string `json:"openai_model"`
		Language    string `json:"default_translate_lang"`
		APIKey      string `json:"api_key,omitempty"`
		Saved       bool   `json:"key_saved"`
	} `json:"ai"`
}
type persisted struct {
	Settings
	DiscordToken []byte `json:"sealed_discord_token,omitempty"`
	APIKey       []byte `json:"sealed_api_key,omitempty"`
}
type Manager struct {
	mu       sync.RWMutex
	settings persisted
	store    db.Store
	secret   []byte
}

func Env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func Open(ctx context.Context, s db.Store, key []byte) (*Manager, error) {
	if len(key) == 0 {
		return nil, db.ErrInvalid
	}
	m := &Manager{store: s, secret: key}
	v := &m.settings
	v.Email.FilterAutomated = true
	v.Email.FilterSpam = true
	v.Discord.AllowDMs = true
	v.AI.Provider = "ollama"
	v.AI.Language = "auto"
	v.AI.OllamaURL = Env("OLLAMA_URL", "http://host.docker.internal:11434")
	v.AI.OllamaModel = Env("OLLAMA_MODEL", "qwen3.5:4b")
	v.AI.OpenAIURL = Env("OPENAI_BASE_URL", "https://api.openai.com")
	v.AI.OpenAIModel = Env("OPENAI_MODEL", "gpt-4o-mini")
	raw, e := db.Read(ctx, s, db.Queries.Config)
	if e != nil {
		return nil, e
	}
	if e = json.Unmarshal(raw, v); e != nil {
		return nil, e
	}
	v.Discord.Token = ""
	v.AI.APIKey = ""
	return m, nil
}
func (m *Manager) box(label string) cipher.AEAD {
	block, _ := aes.NewCipher(sdk.DeriveSubkey(m.secret, label))
	box, _ := cipher.NewGCMWithRandomNonce(block)
	return box
}
func (m *Manager) Get() Settings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.settings.Settings
	s.Discord.Saved = len(m.settings.DiscordToken) > 0 || os.Getenv("DESK_DISCORD_TOKEN") != ""
	s.AI.Saved = len(m.settings.APIKey) > 0 || envKey(s) != ""
	return s
}
func envKey(s Settings) string {
	if s.AI.OpenAIURL == Env("OPENAI_BASE_URL", "https://api.openai.com") {
		return Env("LLM_API_KEY", os.Getenv("OPENAI_API_KEY"))
	}
	return ""
}
func (m *Manager) Credentials() (Settings, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.settings.Settings
	s.Discord.Token = os.Getenv("DESK_DISCORD_TOKEN")
	if s.Discord.Token == "" && len(m.settings.DiscordToken) > 0 {
		b, e := m.box("desk-discord-token").Open(nil, nil, m.settings.DiscordToken, nil)
		if e != nil {
			return Settings{}, e
		}
		s.Discord.Token = string(b)
	}
	if s.AI.Provider == "openai" {
		s.AI.APIKey = envKey(s)
		if len(m.settings.APIKey) > 0 {
			b, e := m.box("desk-api-key").Open(nil, nil, m.settings.APIKey, []byte(s.AI.OpenAIURL))
			if e != nil {
				return Settings{}, e
			}
			s.AI.APIKey = string(b)
		}
	}
	return s, nil
}
func (m *Manager) Save(ctx context.Context, s Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.AI.Provider != "ollama" && s.AI.Provider != "openai" {
		return db.ErrInvalid
	}
	if s.AI.Language != "auto" && s.AI.Language != "de" && s.AI.Language != "en" {
		return db.ErrInvalid
	}
	for _, addr := range []string{s.AI.OllamaURL, s.AI.OpenAIURL} {
		u, e := url.Parse(addr)
		if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return db.ErrInvalid
		}
	}
	v := m.settings
	if s.Discord.Token != "" {
		v.DiscordToken = m.box("desk-discord-token").Seal(nil, nil, []byte(s.Discord.Token), nil)
	}
	if s.AI.OpenAIURL != v.AI.OpenAIURL {
		v.APIKey = nil
	}
	if s.AI.APIKey != "" {
		v.APIKey = m.box("desk-api-key").Seal(nil, nil, []byte(s.AI.APIKey), []byte(s.AI.OpenAIURL))
	}
	s.Discord.Token = ""
	s.AI.APIKey = ""
	v.Settings = s
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if e = m.store.Update(ctx, func(q db.Queries) error { return q.SaveConfig(raw) }); e != nil {
		return e
	}
	m.settings = v
	return nil
}
