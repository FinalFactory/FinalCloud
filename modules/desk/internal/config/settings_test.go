package config

import (
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	"github.com/finalfactory/finalcloud/modules/desk/internal/teststore"
	"strings"
	"testing"
)

func TestSealingAndHostBinding(t *testing.T) {
	t.Setenv("DESK_DISCORD_TOKEN", "")
	t.Setenv("LLM_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	store := teststore.New()
	key := []byte("test key")
	m, e := Open(t.Context(), store, key)
	if e != nil {
		t.Fatal(e)
	}
	cfg := m.Get()
	cfg.Discord.Token = "secret-bot"
	cfg.AI.APIKey = "secret-key"
	cfg.AI.Provider = "openai"
	cfg.AI.OpenAIURL = "https://one.example"
	if e = m.Save(t.Context(), cfg); e != nil {
		t.Fatal(e)
	}
	raw, _ := db.Read(t.Context(), store, db.Queries.Config)
	if strings.Contains(string(raw), "secret-") || m.Get().Discord.Token != "" || m.Get().AI.APIKey != "" {
		t.Fatal("unsealed secret")
	}
	m, e = Open(t.Context(), store, key)
	if e != nil {
		t.Fatal(e)
	}
	got, e := m.Credentials()
	if e != nil || got.Discord.Token != "secret-bot" || got.AI.APIKey != "secret-key" {
		t.Fatal("decrypt failed")
	}
	cfg = m.Get()
	cfg.AI.OpenAIURL = "https://two.example"
	if e = m.Save(t.Context(), cfg); e != nil {
		t.Fatal(e)
	}
	got, e = m.Credentials()
	if e != nil || got.AI.APIKey != "" {
		t.Fatal("key followed changed host")
	}
	t.Setenv("DESK_DISCORD_TOKEN", "override")
	got, e = m.Credentials()
	if e != nil || got.Discord.Token != "override" {
		t.Fatal("token override")
	}
}
