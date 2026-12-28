package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/finalfactory/finalcloud/modules/mail/internal/blob"
	"github.com/finalfactory/finalcloud/modules/mail/internal/imapworker"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
	"github.com/google/uuid"
)

type spamBlockEntry struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Value     string    `json:"value"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Server) blockSpamRule(ctx context.Context, kind, rawValue, source string) (*spamBlockEntry, int64, error) {
	val, ok := imapworker.NormalizeSpamRule(kind, rawValue)
	if !ok {
		return nil, 0, errValidation("invalid sender address or domain")
	}
	if source == "" {
		source = "mail"
	}
	var entry spamBlockEntry
	err := s.db.QueryRow(ctx, `
		INSERT INTO mail_spam_blocklist (id, kind, value, source)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (kind, value) DO UPDATE SET source = EXCLUDED.source
		RETURNING id, kind, value, source, created_at
	`, uuid.NewString(), kind, val, source).Scan(&entry.ID, &entry.Kind, &entry.Value, &entry.Source, &entry.CreatedAt)
	if err != nil {
		return nil, 0, err
	}

	var moved int64
	if kind == "sender" {
		tag, err := s.db.Exec(ctx, `
			UPDATE mail_messages
			SET is_spam = TRUE, is_archived = FALSE, is_read = TRUE, published_at = COALESCE(published_at, NOW())
			WHERE is_deleted = FALSE AND is_spam = FALSE AND folder <> 'SENT'
			  AND lower(trim(from_addr)) = $1
		`, val)
		if err == nil {
			moved = tag.RowsAffected()
		}
	} else {
		tag, err := s.db.Exec(ctx, `
			UPDATE mail_messages
			SET is_spam = TRUE, is_archived = FALSE, is_read = TRUE, published_at = COALESCE(published_at, NOW())
			WHERE is_deleted = FALSE AND is_spam = FALSE AND folder <> 'SENT'
			  AND (lower(split_part(trim(from_addr), '@', 2)) = $1
			       OR lower(split_part(trim(from_addr), '@', 2)) LIKE '%.' || $1)
		`, val)
		if err == nil {
			moved = tag.RowsAffected()
		}
	}
	return &entry, moved, nil
}

func (s *Server) unblockSpamSender(ctx context.Context, rawAddr string) {
	addr, ok := imapworker.NormalizeSpamRule("sender", rawAddr)
	if !ok {
		return
	}
	_, _ = s.db.Exec(ctx, `DELETE FROM mail_spam_blocklist WHERE kind = 'sender' AND value = $1`, addr)
}

func (s *Server) handleListSpamBlocklist(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `
		SELECT id, kind, value, source, created_at
		FROM mail_spam_blocklist
		ORDER BY created_at DESC, value ASC
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	defer rows.Close()
	out := make([]spamBlockEntry, 0)
	for rows.Next() {
		var e spamBlockEntry
		if err := rows.Scan(&e.ID, &e.Kind, &e.Value, &e.Source, &e.CreatedAt); err == nil {
			out = append(out, e)
		}
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": out})
}

func (s *Server) handleAddSpamBlock(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind   string `json:"kind"`
		Value  string `json:"value"`
		Source string `json:"source"`
	}
	if err := sdk.DecodeJSON(w, r, 1<<16, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		if strings.Contains(req.Value, "@") && !strings.HasPrefix(strings.TrimSpace(req.Value), "@") {
			kind = "sender"
		} else {
			kind = "domain"
		}
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		if sdk.ClaimsFromContext(r.Context()).ModuleID == "core.desk" {
			source = "desk"
		} else {
			source = "manual"
		}
	}
	entry, moved, err := s.blockSpamRule(r.Context(), kind, req.Value, source)
	if err != nil {
		accountError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"entry": entry, "moved_to_spam": moved})
}

func (s *Server) handleDeleteSpamBlock(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id required")
		return
	}
	_, err := s.db.Exec(r.Context(), `DELETE FROM mail_spam_blocklist WHERE id = $1`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleScanPastSpam(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Load blocklist once into memory for fast scanning.
	blockedSenders := map[string]bool{}
	blockedDomains := map[string]bool{}
	if bRows, err := s.db.Query(ctx, `SELECT kind, value FROM mail_spam_blocklist`); err == nil {
		for bRows.Next() {
			var kind, val string
			if bRows.Scan(&kind, &val) == nil {
				if kind == "sender" {
					blockedSenders[val] = true
				} else if kind == "domain" {
					blockedDomains[val] = true
				}
			}
		}
		bRows.Close()
	}

	rows, err := s.db.Query(ctx, `
		SELECT id, from_addr, subject, headers_meta, raw_blob_sha
		FROM mail_messages
		WHERE is_deleted = FALSE AND is_spam = FALSE AND folder <> 'SENT'
		ORDER BY received_at DESC
		LIMIT 10000
	`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	type candidate struct {
		id         string
		fromAddr   string
		subject    string
		headersRaw []byte
		blobSHA    string
	}
	list := make([]candidate, 0)
	for rows.Next() {
		var c candidate
		if rows.Scan(&c.id, &c.fromAddr, &c.subject, &c.headersRaw, &c.blobSHA) == nil {
			list = append(list, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}

	scanned := len(list)
	movedBlocklist := 0
	movedProvider := 0

	for _, c := range list {
		if imapworker.MatchesBlocklist(c.fromAddr, blockedSenders, blockedDomains) {
			if _, err := s.db.Exec(ctx, `
				UPDATE mail_messages
				SET is_spam = TRUE, is_archived = FALSE, is_read = TRUE, published_at = COALESCE(published_at, NOW())
				WHERE id = $1
			`, c.id); err == nil {
				movedBlocklist++
			}
			continue
		}

		headers := map[string]string{}
		if len(c.headersRaw) > 0 {
			_ = json.Unmarshal(c.headersRaw, &headers)
		}
		if imapworker.IsProviderSpam(headers, c.subject) {
			if _, err := s.db.Exec(ctx, `
				UPDATE mail_messages
				SET is_spam = TRUE, is_archived = FALSE, is_read = TRUE, published_at = COALESCE(published_at, NOW())
				WHERE id = $1
			`, c.id); err == nil {
				movedProvider++
			}
			continue
		}

		// Older synced messages may predate headers_meta extraction; inspect
		// only the MIME header block (first 64 KB) from the stored raw blob.
		if c.blobSHA != "" && s.blobDir != "" {
			if f, err := blob.Open(s.blobDir, c.blobSHA); err == nil {
				buf, readErr := io.ReadAll(io.LimitReader(f, 64<<10))
				_ = f.Close()
				if readErr == nil && len(buf) > 0 {
					extracted := imapworker.ExtractHeadersFromRawMIME(buf)
					if len(extracted) > 0 && imapworker.IsProviderSpam(extracted, c.subject) {
						metaRaw, _ := json.Marshal(extracted)
						if _, err := s.db.Exec(ctx, `
							UPDATE mail_messages
							SET is_spam = TRUE, is_archived = FALSE, is_read = TRUE,
							    headers_meta = $2, published_at = COALESCE(published_at, NOW())
							WHERE id = $1
						`, c.id, metaRaw); err == nil {
							movedProvider++
						}
					}
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"scanned":         scanned,
		"moved_total":     movedBlocklist + movedProvider,
		"moved_provider":  movedProvider,
		"moved_blocklist": movedBlocklist,
	})
}
