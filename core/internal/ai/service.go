package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/finalfactory/finalcloud/core/internal/vault"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	db    *pgxpool.Pool
	vault *vault.Vault
	http  *http.Client

	migOnce sync.Once

	pullMu     sync.Mutex
	pulls      map[string]PullState
	pullCancel map[string]context.CancelFunc
}

func New(pool *pgxpool.Pool, v *vault.Vault) *Service {
	return &Service{
		db:    pool,
		vault: v,
		http: &http.Client{
			Timeout:       120 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		pulls:      map[string]PullState{},
		pullCancel: map[string]context.CancelFunc{},
	}
}

// EnsureMigrated imports legacy core.assistant provider keys into ai_providers once
// when upgrading an existing installation that has no ai_providers rows yet.
func (s *Service) EnsureMigrated(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}
	s.migOnce.Do(func() {
		_ = s.migrateLegacyAssistant(ctx)
	})
}

func (s *Service) migrateLegacyAssistant(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", secretScope+":migrate"); err != nil {
			return err
		}
		var existing int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM ai_providers").Scan(&existing); err != nil || existing > 0 {
			return err
		}

		// Read legacy core.assistant settings and saved keys.
		var rawCfg string
		_ = tx.QueryRow(ctx, "SELECT COALESCE((SELECT value FROM core_settings WHERE key='core.assistant'), '{}')").Scan(&rawCfg)
		var legacy struct {
			Provider        string `json:"provider"`
			ProviderID      string `json:"provider_id"`
			Model           string `json:"model"`
			BaseURL         string `json:"base_url"`
			RequireApproval bool   `json:"require_approval_for_metadata"`
		}
		_ = json.Unmarshal([]byte(rawCfg), &legacy)

		rows, err := tx.Query(ctx, "SELECT name, ciphertext FROM secrets WHERE scope='core.assistant'")
		if err != nil {
			return err
		}
		legacyKeys := map[string]string{}
		for rows.Next() {
			var name, ct string
			if rows.Scan(&name, &ct) == nil && ct != "" {
				legacyKeys[strings.TrimSuffix(name, "_api_key")] = ct
			}
		}
		rows.Close()

		if len(legacyKeys) == 0 && legacy.BaseURL == "" {
			return nil
		}

		createdByKind := map[string]string{}
		order := []string{KindGemini, KindClaude, KindOpenAI, KindOpenAICompat}
		for _, kind := range order {
			ct, hasKey := legacyKeys[kind]
			base := DefaultBaseURL(kind)
			if kind == KindOpenAICompat {
				if legacy.BaseURL == "" {
					continue
				}
				base = legacy.BaseURL
			} else if !hasKey {
				continue
			}
			id := uuid.NewString()
			model := DefaultModelForKind(kind)
			if legacy.Provider == kind && ValidModel(legacy.Model) {
				model = legacy.Model
			}
			name := KindLabel(kind)
			if _, err := tx.Exec(ctx,
				`INSERT INTO ai_providers(id,name,kind,base_url,default_model,enabled) VALUES($1,$2,$3,$4,$5,true)`,
				id, name, kind, base, model,
			); err != nil {
				return err
			}
			if hasKey {
				if _, err := tx.Exec(ctx,
					`INSERT INTO secrets(scope,name,ciphertext) VALUES($1,$2,$3) ON CONFLICT(scope,name) DO UPDATE SET ciphertext=excluded.ciphertext,updated_at=now()`,
					secretScope, secretName(id), ct,
				); err != nil {
					return err
				}
			}
			createdByKind[kind] = id
		}

		// Link legacy assistant default to the migrated provider_id if not yet set.
		if legacy.ProviderID == "" {
			if pid := createdByKind[legacy.Provider]; pid != "" {
				legacy.ProviderID = pid
				if updated, err := json.Marshal(legacy); err == nil {
					_, _ = tx.Exec(ctx,
						`INSERT INTO core_settings(key,value) VALUES('core.assistant',$1) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=now()`,
						string(updated),
					)
				}
			}
		}
		return nil
	})
}

func (s *Service) List(ctx context.Context, enabledOnly bool) ([]Provider, error) {
	s.EnsureMigrated(ctx)
	query := `
		SELECT p.id, p.name, p.kind, p.base_url, p.default_model, p.enabled,
		       EXISTS(SELECT 1 FROM secrets s WHERE s.scope = $1 AND s.name = 'provider_' || p.id || '_api_key') AS has_key,
		       p.created_at, p.updated_at
		FROM ai_providers p
	`
	if enabledOnly {
		query += " WHERE p.enabled = true"
	}
	query += " ORDER BY p.created_at ASC, p.name ASC"
	rows, err := s.db.Query(ctx, query, secretScope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Provider, 0)
	for rows.Next() {
		var p Provider
		if err := rows.Scan(&p.ID, &p.Name, &p.Kind, &p.BaseURL, &p.DefaultModel, &p.Enabled, &p.HasAPIKey, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.IsLocal = IsLocalURL(p.Kind, p.BaseURL)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) Get(ctx context.Context, id string) (Provider, error) {
	s.EnsureMigrated(ctx)
	var p Provider
	err := s.db.QueryRow(ctx, `
		SELECT p.id, p.name, p.kind, p.base_url, p.default_model, p.enabled,
		       EXISTS(SELECT 1 FROM secrets s WHERE s.scope = $1 AND s.name = 'provider_' || p.id || '_api_key') AS has_key,
		       p.created_at, p.updated_at
		FROM ai_providers p
		WHERE p.id = $2
	`, secretScope, id).Scan(&p.ID, &p.Name, &p.Kind, &p.BaseURL, &p.DefaultModel, &p.Enabled, &p.HasAPIKey, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, ErrNotFound
	}
	if err != nil {
		return Provider{}, err
	}
	p.IsLocal = IsLocalURL(p.Kind, p.BaseURL)
	return p, nil
}

// ResolveCredentials loads a provider and decrypts its stored API key (if any).
func (s *Service) ResolveCredentials(ctx context.Context, id string) (Provider, string, error) {
	s.EnsureMigrated(ctx)
	var p Provider
	var ct string
	err := s.db.QueryRow(ctx, `
		SELECT p.id, p.name, p.kind, p.base_url, p.default_model, p.enabled,
		       COALESCE((SELECT s.ciphertext FROM secrets s WHERE s.scope = $1 AND s.name = 'provider_' || p.id || '_api_key'), ''),
		       p.created_at, p.updated_at
		FROM ai_providers p
		WHERE p.id = $2
	`, secretScope, id).Scan(&p.ID, &p.Name, &p.Kind, &p.BaseURL, &p.DefaultModel, &p.Enabled, &ct, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provider{}, "", ErrNotFound
	}
	if err != nil {
		return Provider{}, "", err
	}
	p.HasAPIKey = ct != ""
	p.IsLocal = IsLocalURL(p.Kind, p.BaseURL)
	if ct == "" {
		return p, "", nil
	}
	if s.vault == nil {
		return p, "", ErrUpstream
	}
	plain, err := s.vault.Decrypt(ct)
	if err != nil {
		return p, "", ErrUpstream
	}
	return p, string(plain), nil
}

func normalizeProviderInput(in ProviderInput, existing *Provider) (name, kind, baseURL, defaultModel string, enabled bool, err error) {
	kind = strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" && existing != nil {
		kind = existing.Kind
	}
	if !ValidKind(kind) {
		return "", "", "", "", false, fmt.Errorf("%w: unsupported provider kind", ErrInvalid)
	}
	name = strings.TrimSpace(in.Name)
	if name == "" {
		if existing != nil {
			name = existing.Name
		} else {
			name = KindLabel(kind)
		}
	}
	if len([]rune(name)) > 80 {
		return "", "", "", "", false, fmt.Errorf("%w: provider name too long", ErrInvalid)
	}
	baseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if baseURL == "" {
		if existing != nil && existing.Kind == kind && existing.BaseURL != "" {
			baseURL = existing.BaseURL
		} else {
			baseURL = DefaultBaseURL(kind)
		}
	}
	if !ValidURL(baseURL) {
		return "", "", "", "", false, fmt.Errorf("%w: valid http(s) base URL is required", ErrInvalid)
	}
	defaultModel = strings.TrimSpace(in.DefaultModel)
	if defaultModel != "" && !ValidModel(defaultModel) {
		return "", "", "", "", false, fmt.Errorf("%w: invalid default model name", ErrInvalid)
	}
	enabled = true
	if existing != nil {
		enabled = existing.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	return name, kind, baseURL, defaultModel, enabled, nil
}

func (s *Service) storeKeyTx(ctx context.Context, tx pgx.Tx, id string, key *string, clear bool) error {
	secName := secretName(id)
	if clear || (key != nil && strings.TrimSpace(*key) == "") {
		_, err := tx.Exec(ctx, "DELETE FROM secrets WHERE scope=$1 AND name=$2", secretScope, secName)
		return err
	}
	if key == nil {
		return nil
	}
	val := strings.TrimSpace(*key)
	if len(val) > 4096 || strings.ContainsAny(val, " \t\r\n") {
		return fmt.Errorf("%w: invalid API key format", ErrInvalid)
	}
	if s.vault == nil {
		return fmt.Errorf("%w: vault unavailable", ErrInvalid)
	}
	ct, err := s.vault.Encrypt([]byte(val))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO secrets(scope,name,ciphertext) VALUES($1,$2,$3)
		ON CONFLICT(scope,name) DO UPDATE SET ciphertext=excluded.ciphertext, updated_at=now()
	`, secretScope, secName, ct)
	return err
}

func (s *Service) Create(ctx context.Context, in ProviderInput) (Provider, error) {
	s.EnsureMigrated(ctx)
	name, kind, baseURL, defaultModel, enabled, err := normalizeProviderInput(in, nil)
	if err != nil {
		return Provider{}, err
	}
	id := uuid.NewString()
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO ai_providers(id, name, kind, base_url, default_model, enabled)
			VALUES($1, $2, $3, $4, $5, $6)
		`, id, name, kind, baseURL, defaultModel, enabled); err != nil {
			return err
		}
		return s.storeKeyTx(ctx, tx, id, in.APIKey, in.ClearAPIKey)
	})
	if err != nil {
		return Provider{}, err
	}
	return s.Get(ctx, id)
}

func (s *Service) Update(ctx context.Context, id string, in ProviderInput) (Provider, error) {
	s.EnsureMigrated(ctx)
	existing, err := s.Get(ctx, id)
	if err != nil {
		return Provider{}, err
	}
	name, kind, baseURL, defaultModel, enabled, err := normalizeProviderInput(in, &existing)
	if err != nil {
		return Provider{}, err
	}
	// Security: if the destination URL changed and no new key was supplied, clear the old key
	// so credentials are never forwarded to a newly edited host.
	clearKey := in.ClearAPIKey
	if baseURL != existing.BaseURL && (in.APIKey == nil || strings.TrimSpace(*in.APIKey) == "") {
		clearKey = true
	}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE ai_providers
			SET name=$2, kind=$3, base_url=$4, default_model=$5, enabled=$6, updated_at=now()
			WHERE id=$1
		`, id, name, kind, baseURL, defaultModel, enabled)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return s.storeKeyTx(ctx, tx, id, in.APIKey, clearKey)
	})
	if err != nil {
		return Provider{}, err
	}
	return s.Get(ctx, id)
}

func (s *Service) Delete(ctx context.Context, id string) error {
	s.EnsureMigrated(ctx)
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "DELETE FROM ai_providers WHERE id=$1", id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, "DELETE FROM secrets WHERE scope=$1 AND name=$2", secretScope, secretName(id))
		return err
	})
}
