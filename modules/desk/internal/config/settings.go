package config

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

type Settings struct {
	Email struct {
		FilterAutomated   bool `json:"filter_automated"`
		FilterSpam        bool `json:"filter_spam"`
		AutoTagAddress    bool `json:"auto_tag_address"`
		InheritMailLabels bool `json:"inherit_mail_labels"`
		SyncTagsToMail    bool `json:"sync_tags_to_mail"`
	} `json:"email"`
	Discord struct {
		Enabled      bool     `json:"enabled"`
		AllowDMs     bool     `json:"allow_dms"`
		Archive      bool     `json:"auto_archive_on_close"`
		DMTags       []string `json:"dm_tags"`
		TopicPrompt  string   `json:"topic_prompt"`
		TopicOptions []string `json:"topic_options"`
		Token        string   `json:"token,omitempty"`
		Saved        bool     `json:"token_saved"`
	} `json:"discord"`
	AI struct {
		ProviderID  string `json:"provider_id"`
		Model       string `json:"model"`
		Provider    string `json:"provider"`
		OllamaURL   string `json:"ollama_url"`
		OllamaModel string `json:"ollama_model"`
		OpenAIURL   string `json:"openai_base_url"`
		OpenAIModel string `json:"openai_model"`
		Language    string `json:"default_translate_lang"`
		APIKey      string `json:"api_key,omitempty"`
		Saved       bool   `json:"key_saved"`
	} `json:"ai"`
	AutoReply struct {
		TicketPrefix      string `json:"ticket_prefix"`
		EmailEnabled      bool   `json:"email_enabled"`
		DiscordEnabled    bool   `json:"discord_enabled"`
		Message           string `json:"message"`
		SelfCloseEnabled  bool   `json:"self_close_enabled"`
		CloseConfirmation string `json:"close_confirmation"`
		DiscordCloseBtn   bool   `json:"discord_close_button"`
	} `json:"auto_reply"`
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
	v.Email.AutoTagAddress = true
	v.Email.InheritMailLabels = true
	v.Discord.AllowDMs = true
	v.Discord.DMTags = []string{}
	v.Discord.TopicPrompt = "What can we help you with? Pick a topic below:"
	v.Discord.TopicOptions = []string{}
	v.AI.Provider = "ollama"
	v.AI.Language = "auto"
	v.AI.OllamaURL = Env("OLLAMA_URL", "http://host.docker.internal:11434")
	v.AI.OllamaModel = Env("OLLAMA_MODEL", "qwen3.5:4b")
	v.AI.OpenAIURL = Env("OPENAI_BASE_URL", "https://api.openai.com")
	v.AI.OpenAIModel = Env("OPENAI_MODEL", "gpt-4o-mini")
	v.AutoReply.TicketPrefix = "#"
	v.AutoReply.Message = "Hi {{first_name}},\n\nThanks for reaching out! We've received your message and opened ticket {{ticket_id}}.\n\nReply directly to this message anytime if you have more details to add.\nIf your issue is already resolved, reply with CLOSE (or {{ticket_id}} CLOSE) to close this ticket."
	v.AutoReply.SelfCloseEnabled = true
	v.AutoReply.CloseConfirmation = "Ticket {{ticket_id}} has been closed. Reply anytime if you need help again."
	v.AutoReply.DiscordCloseBtn = true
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
	s.Discord.DMTags = slices.Clone(s.Discord.DMTags)
	if s.Discord.DMTags == nil {
		s.Discord.DMTags = []string{}
	}
	s.Discord.TopicOptions = slices.Clone(s.Discord.TopicOptions)
	if s.Discord.TopicOptions == nil {
		s.Discord.TopicOptions = []string{}
	}
	return s
}

func cleanList(in []string, max int) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" || len([]rune(v)) > 48 {
			continue
		}
		k := strings.ToLower(v)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, v)
		if len(out) >= max {
			break
		}
	}
	return out
}

func cleanPrefix(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '#' || r == '-' || r == '_' {
			b.WriteRune(r)
			if b.Len() >= 12 {
				break
			}
		}
	}
	if b.Len() == 0 {
		return "#"
	}
	return b.String()
}

func trimLimit(raw string, max int) string {
	s := strings.TrimSpace(raw)
	if r := []rune(s); len(r) > max {
		return string(r[:max])
	}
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
	s.AI.ProviderID = strings.TrimSpace(s.AI.ProviderID)
	s.AI.Model = strings.TrimSpace(s.AI.Model)
	if s.AI.ProviderID == "" {
		if s.AI.Provider != "ollama" && s.AI.Provider != "openai" {
			return db.ErrInvalid
		}
		for _, addr := range []string{s.AI.OllamaURL, s.AI.OpenAIURL} {
			u, e := url.Parse(addr)
			if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
				return db.ErrInvalid
			}
		}
	}
	if s.AI.Language != "auto" && s.AI.Language != "de" && s.AI.Language != "en" {
		return db.ErrInvalid
	}
	if s.Discord.DMTags == nil {
		s.Discord.DMTags = []string{}
	}
	if s.Discord.TopicOptions == nil {
		s.Discord.TopicOptions = []string{}
	}
	s.Discord.DMTags = cleanList(s.Discord.DMTags, 16)
	s.Discord.TopicOptions = cleanList(s.Discord.TopicOptions, 15)
	s.Discord.TopicPrompt = strings.TrimSpace(s.Discord.TopicPrompt)
	if len([]rune(s.Discord.TopicPrompt)) > 300 {
		s.Discord.TopicPrompt = string([]rune(s.Discord.TopicPrompt)[:300])
	}
	s.AutoReply.TicketPrefix = cleanPrefix(s.AutoReply.TicketPrefix)
	s.AutoReply.Message = trimLimit(s.AutoReply.Message, 2000)
	s.AutoReply.CloseConfirmation = trimLimit(s.AutoReply.CloseConfirmation, 1000)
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
