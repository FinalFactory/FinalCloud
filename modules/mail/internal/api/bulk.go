package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/finalfactory/finalcloud/modules/mail/internal/imapworker"
	"github.com/finalfactory/finalcloud/modules/mail/internal/rules"
	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

type messageScope struct {
	MessageIDs []string `json:"message_ids"`
	AccountID  string   `json:"account_id"`
	AccountIDs []string `json:"account_ids"`
	View       string   `json:"view"`
	Label      string   `json:"label"`
}

func buildScopeWhere(sc messageScope, defaultView string) (string, []any) {
	args := []any{}
	where := []string{}
	argIdx := 1

	ids := cleanStringList(sc.MessageIDs)
	if len(ids) > 0 {
		where = append(where, "m.id = ANY($"+strconv.Itoa(argIdx)+"::text[])")
		args = append(args, ids)
		argIdx++
		return strings.Join(where, " AND "), args
	}

	view := strings.TrimSpace(sc.View)
	if view == "" {
		view = defaultView
	}
	label := strings.TrimSpace(sc.Label)
	if label != "" {
		where = append(where, "m.is_deleted = FALSE", "m.is_spam = FALSE", "$"+strconv.Itoa(argIdx)+" = ANY(m.labels)")
		args = append(args, label)
		argIdx++
	} else {
		switch view {
		case "trash":
			where = append(where, "m.is_deleted = TRUE")
		case "spam":
			where = append(where, "m.is_deleted = FALSE", "m.is_spam = TRUE")
		case "starred":
			where = append(where, "m.is_deleted = FALSE", "m.is_spam = FALSE", "m.is_starred = TRUE")
		case "archived":
			where = append(where, "m.is_deleted = FALSE", "m.is_spam = FALSE", "m.is_archived = TRUE")
		case "sent":
			where = append(where, "m.is_deleted = FALSE", "m.is_spam = FALSE", "m.folder = 'SENT'")
		case "all":
			where = append(where, "m.is_deleted = FALSE", "m.is_spam = FALSE")
		default: // inbox
			where = append(where, "m.is_deleted = FALSE", "m.is_archived = FALSE", "m.is_spam = FALSE", "m.folder = 'INBOX'")
		}
	}

	if acct := strings.TrimSpace(sc.AccountID); acct != "" {
		where = append(where, "m.account_id = $"+strconv.Itoa(argIdx))
		args = append(args, acct)
		argIdx++
	} else if accts := cleanStringList(sc.AccountIDs); len(accts) > 0 {
		where = append(where, "m.account_id = ANY($"+strconv.Itoa(argIdx)+"::text[])")
		args = append(args, accts)
		argIdx++
	}
	return strings.Join(where, " AND "), args
}

func cleanStringList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (s *Server) handleBulkMessages(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
		messageScope
	}
	if err := sdk.DecodeJSON(w, r, 1<<20, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}

	action := strings.TrimSpace(req.Action)
	defaultView := "inbox"
	switch action {
	case "empty_trash":
		req.View = "trash"
		req.MessageIDs = nil
		req.Label = ""
	case "empty_spam":
		req.View = "spam"
		req.MessageIDs = nil
		req.Label = ""
	}

	whereSQL, args := buildScopeWhere(req.messageScope, defaultView)

	var setClause string
	var imapRead, imapStar *bool
	boolPtr := func(b bool) *bool { return &b }

	switch action {
	case "mark_read":
		setClause = "is_read = TRUE"
		whereSQL += " AND m.is_read = FALSE"
		imapRead = boolPtr(true)
	case "mark_unread":
		setClause = "is_read = FALSE"
		whereSQL += " AND m.is_read = TRUE"
		imapRead = boolPtr(false)
	case "star":
		setClause = "is_starred = TRUE"
		whereSQL += " AND m.is_starred = FALSE"
		imapStar = boolPtr(true)
	case "unstar":
		setClause = "is_starred = FALSE"
		whereSQL += " AND m.is_starred = TRUE"
		imapStar = boolPtr(false)
	case "archive":
		setClause = "is_archived = TRUE, is_spam = FALSE, is_deleted = FALSE"
	case "unarchive":
		setClause = "is_archived = FALSE, is_spam = FALSE, is_deleted = FALSE"
	case "spam":
		setClause = "is_spam = TRUE, is_archived = FALSE, is_deleted = FALSE, is_read = TRUE, published_at = COALESCE(published_at, NOW())"
	case "not_spam":
		setClause = "is_spam = FALSE, is_deleted = FALSE"
	case "trash":
		setClause = "is_deleted = TRUE"
	case "restore":
		setClause = "is_deleted = FALSE, is_spam = FALSE"
	case "delete_permanent", "empty_trash", "empty_spam":
		tag, err := s.db.Exec(r.Context(), "DELETE FROM mail_messages m WHERE "+whereSQL, args...)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "mail unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": action, "affected": tag.RowsAffected()})
		return
	default:
		writeErr(w, http.StatusBadRequest, "unsupported bulk action")
		return
	}

	// Capture IMAP flag sync targets before updating flags when applicable.
	type flagTarget struct {
		acc imapworker.Account
		uid int64
	}
	var flagTargets []flagTarget
	if s.workers != nil && (imapRead != nil || imapStar != nil) {
		rows, err := s.db.Query(r.Context(), `
			SELECT m.imap_uid, m.uidvalidity, a.id, a.email_address, a.imap_host, a.imap_port, a.username, a.password_enc, a.sync_mode
			FROM mail_messages m
			JOIN mail_accounts a ON a.id = m.account_id
			WHERE `+whereSQL+` AND m.folder = 'INBOX' AND m.imap_uid > 0
			LIMIT 500
		`, args...)
		if err == nil {
			for rows.Next() {
				var t flagTarget
				if err := rows.Scan(&t.uid, &t.acc.UIDValidity, &t.acc.ID, &t.acc.EmailAddress, &t.acc.IMAPHost, &t.acc.IMAPPort, &t.acc.Username, &t.acc.PasswordEnc, &t.acc.SyncMode); err == nil {
					flagTargets = append(flagTargets, t)
				}
			}
			rows.Close()
		}
	}

	var spamSenders []string
	if action == "spam" || action == "not_spam" {
		if sRows, sErr := s.db.Query(r.Context(), "SELECT DISTINCT from_addr FROM mail_messages m WHERE "+whereSQL+" AND from_addr <> '' LIMIT 200", args...); sErr == nil {
			for sRows.Next() {
				var addr string
				if sRows.Scan(&addr) == nil && addr != "" {
					spamSenders = append(spamSenders, addr)
				}
			}
			sRows.Close()
		}
	}

	tag, err := s.db.Exec(r.Context(), "UPDATE mail_messages m SET "+setClause+" WHERE "+whereSQL, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}

	affected := tag.RowsAffected()
	if action == "spam" {
		for _, addr := range spamSenders {
			if _, moved, bErr := s.blockSpamRule(r.Context(), "sender", addr, "mail"); bErr == nil {
				affected += moved
			}
		}
	} else if action == "not_spam" {
		for _, addr := range spamSenders {
			s.unblockSpamSender(r.Context(), addr)
		}
	}

	for _, t := range flagTargets {
		s.workers.QueueFlagUpdate(t.acc, t.uid, imapRead, imapStar)
	}

	writeJSON(w, http.StatusOK, map[string]any{"action": action, "affected": affected})
}

func (s *Server) handleReevaluateMessages(w http.ResponseWriter, r *http.Request) {
	if s.workers == nil {
		writeErr(w, http.StatusServiceUnavailable, "re-evaluation unavailable")
		return
	}
	var req struct {
		messageScope
		OnlyUnenriched bool `json:"only_unenriched"`
		Limit          int  `json:"limit"`
	}
	if err := sdk.DecodeJSON(w, r, 1<<20, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 250 {
		limit = 250
	}

	whereSQL, args := buildScopeWhere(req.messageScope, "inbox")
	extra := " AND m.is_deleted = FALSE"
	if req.OnlyUnenriched {
		extra += " AND m.is_spam = FALSE AND m.enriched_at IS NULL"
	}
	rows, err := s.db.Query(r.Context(), `
		SELECT m.id
		FROM mail_messages m
		WHERE `+whereSQL+extra+`
		ORDER BY m.received_at DESC
		LIMIT `+strconv.Itoa(limit)+`
	`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	queued, err := s.workers.PublishReevaluate(r.Context(), ids)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "failed to queue AI re-evaluation")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"queued": queued})
}

func (s *Server) handleRunRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RuleID string `json:"rule_id"`
		messageScope
	}
	if r.ContentLength != 0 {
		if err := sdk.DecodeJSON(w, r, 1<<20, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid json")
			return
		}
	}

	// Load rules to evaluate.
	var ruleQuery string
	var ruleArgs []any
	if rid := strings.TrimSpace(req.RuleID); rid != "" {
		ruleQuery = `SELECT id, name, enabled, priority, match_mode, conditions, actions, safety_mode FROM mail_rules WHERE id = $1`
		ruleArgs = []any{rid}
	} else {
		ruleQuery = `SELECT id, name, enabled, priority, match_mode, conditions, actions, safety_mode FROM mail_rules WHERE enabled = TRUE ORDER BY priority ASC, created_at ASC`
	}
	rRows, err := s.db.Query(r.Context(), ruleQuery, ruleArgs...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	activeRules := make([]rules.Rule, 0)
	for rRows.Next() {
		var rl rules.Rule
		var cRaw, aRaw []byte
		if err := rRows.Scan(&rl.ID, &rl.Name, &rl.Enabled, &rl.Priority, &rl.MatchMode, &cRaw, &aRaw, &rl.SafetyMode); err == nil {
			_ = json.Unmarshal(cRaw, &rl.Conditions)
			_ = json.Unmarshal(aRaw, &rl.Actions)
			if strings.TrimSpace(req.RuleID) != "" {
				// Running a specific rule explicitly evaluates it even if toggled off.
				rl.Enabled = true
			}
			activeRules = append(activeRules, rl)
		}
	}
	rRows.Close()
	if err := rRows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}
	if len(activeRules) == 0 {
		if strings.TrimSpace(req.RuleID) != "" {
			writeErr(w, http.StatusNotFound, "rule not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"scanned": 0, "matched": 0, "updated": 0})
		return
	}

	whereSQL, args := buildScopeWhere(req.messageScope, "all")
	mRows, err := s.db.Query(r.Context(), `
		SELECT m.id, m.folder, m.imap_uid, m.uidvalidity,
		       a.id, a.email_address, a.imap_host, a.imap_port, a.username, a.password_enc, a.sync_mode,
		       m.from_addr, m.to_addrs_text, m.subject, m.body_plain, m.has_attachments,
		       COALESCE(m.llm_category, ''), COALESCE(m.llm_labels, '{}'), COALESCE(m.labels, '{}'),
		       m.is_read, m.is_starred, m.is_archived, m.is_spam
		FROM mail_messages m
		JOIN mail_accounts a ON a.id = m.account_id
		WHERE `+whereSQL+` AND m.is_deleted = FALSE
		ORDER BY m.received_at DESC
		LIMIT 1000
	`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}

	type msgRow struct {
		id         string
		folder     string
		uid        int64
		acc        imapworker.Account
		fromAddr   string
		toAddrs    string
		subject    string
		bodyPlain  string
		hasAtt     bool
		aiCategory string
		aiLabels   []string
		labels     []string
		isRead     bool
		isStarred  bool
		isArchived bool
		isSpam     bool
	}
	batch := make([]msgRow, 0)
	for mRows.Next() {
		var mr msgRow
		if err := mRows.Scan(
			&mr.id, &mr.folder, &mr.uid, &mr.acc.UIDValidity,
			&mr.acc.ID, &mr.acc.EmailAddress, &mr.acc.IMAPHost, &mr.acc.IMAPPort, &mr.acc.Username, &mr.acc.PasswordEnc, &mr.acc.SyncMode,
			&mr.fromAddr, &mr.toAddrs, &mr.subject, &mr.bodyPlain, &mr.hasAtt,
			&mr.aiCategory, &mr.aiLabels, &mr.labels,
			&mr.isRead, &mr.isStarred, &mr.isArchived, &mr.isSpam,
		); err == nil {
			batch = append(batch, mr)
		}
	}
	mRows.Close()
	if err := mRows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, "mail unavailable")
		return
	}

	scanned := len(batch)
	matched := 0
	updated := 0
	for _, mr := range batch {
		outcome := rules.Evaluate(activeRules, rules.MessageInput{
			AccountEmail:  mr.acc.EmailAddress,
			From:          mr.fromAddr,
			To:            mr.toAddrs,
			Subject:       mr.subject,
			Body:          mr.bodyPlain,
			HasAttachment: mr.hasAtt,
			AICategory:    mr.aiCategory,
			AILabels:      mr.aiLabels,
			Labels:        mr.labels,
		})
		if len(outcome.MatchedRules) == 0 {
			continue
		}
		matched++

		merged := append([]string(nil), mr.labels...)
		labelsChanged := false
		for _, l := range outcome.Labels {
			if l != "" && !slices.Contains(merged, l) {
				merged = append(merged, l)
				labelsChanged = true
			}
		}
		nextRead := mr.isRead || outcome.MarkRead
		nextStar := mr.isStarred || outcome.Star
		nextArchive := mr.isArchived || outcome.Archive
		nextSpam := mr.isSpam || outcome.MarkSpam

		if !labelsChanged && nextRead == mr.isRead && nextStar == mr.isStarred && nextArchive == mr.isArchived && nextSpam == mr.isSpam {
			continue
		}

		if _, err := s.db.Exec(r.Context(), `
			UPDATE mail_messages
			SET labels = $2, is_read = $3, is_starred = $4, is_archived = $5, is_spam = $6
			WHERE id = $1
		`, mr.id, merged, nextRead, nextStar, nextArchive, nextSpam); err != nil {
			writeErr(w, http.StatusInternalServerError, "mail unavailable")
			return
		}
		updated++

		if s.workers != nil && mr.folder == "INBOX" && mr.uid > 0 {
			var pRead, pStar *bool
			if nextRead != mr.isRead {
				v := nextRead
				pRead = &v
			}
			if nextStar != mr.isStarred {
				v := nextStar
				pStar = &v
			}
			if pRead != nil || pStar != nil {
				s.workers.QueueFlagUpdate(mr.acc, mr.uid, pRead, pStar)
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"scanned": scanned,
		"matched": matched,
		"updated": updated,
	})
}
