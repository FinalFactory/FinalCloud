package imapworker

import (
	"bufio"
	"bytes"
	"context"
	"net/mail"
	"net/textproto"
	"slices"
	"strings"

	sdk "github.com/finalfactory/finalcloud/sdk/go"
)

// TrackedMIMEHeaders lists the email headers preserved in headers_meta for
// spam detection, Desk filtering, and historical rescans.
var TrackedMIMEHeaders = [][2]string{
	{"x_spam_flag", "X-Spam-Flag"},
	{"x_spam_status", "X-Spam-Status"},
	{"x_spam", "X-Spam"},
	{"x_spam_level", "X-Spam-Level"},
	{"x_rspamd_action", "X-Rspamd-Action"},
	{"x_forefront_antispam", "X-Forefront-Antispam-Report"},
	{"x_barracuda_spam_flag", "X-Barracuda-Spam-Flag"},
	{"x_ironport_antispam", "X-IronPort-Anti-Spam-Filtered"},
	{"auto_submitted", "Auto-Submitted"},
	{"precedence", "Precedence"},
	{"list_id", "List-Id"},
	{"list_unsubscribe", "List-Unsubscribe"},
	{"x_auto_response_suppress", "X-Auto-Response-Suppress"},
}

// SenderDomain extracts a normalized lowercase email address and its domain.
func SenderDomain(raw string) (sender, domain string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	if parsed, err := mail.ParseAddress(s); err == nil && parsed.Address != "" {
		s = parsed.Address
	}
	s = strings.ToLower(strings.TrimSpace(s))
	local, dom, ok := strings.Cut(s, "@")
	if !ok || local == "" || dom == "" || strings.ContainsAny(s, " \t\r\n") {
		return "", ""
	}
	return s, dom
}

// NormalizeSpamRule validates and normalizes a blocklist rule ("sender" or "domain").
func NormalizeSpamRule(kind, raw string) (string, bool) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" || len(v) > 320 || strings.ContainsAny(v, "\r\n\t ") {
		return "", false
	}
	switch kind {
	case "sender":
		addr, _ := SenderDomain(v)
		if addr == "" {
			return "", false
		}
		return addr, true
	case "domain":
		v = strings.TrimPrefix(v, "*@")
		v = strings.TrimPrefix(v, "@")
		v = strings.TrimPrefix(v, ".")
		if v == "" || !strings.Contains(v, ".") || strings.ContainsAny(v, "@/\\") {
			return "", false
		}
		return v, true
	default:
		return "", false
	}
}

// MatchesBlocklist reports whether fromAddr matches any blocked sender or domain
// (including parent domains, e.g. blocking "spam.example" matches "a.spam.example").
func MatchesBlocklist(fromAddr string, senders, domains map[string]bool) bool {
	sender, domain := SenderDomain(fromAddr)
	if sender == "" {
		return false
	}
	if senders[sender] {
		return true
	}
	for d := domain; d != ""; {
		if domains[d] {
			return true
		}
		_, rest, ok := strings.Cut(d, ".")
		if !ok {
			break
		}
		d = rest
	}
	return false
}

// IsProviderSpam reports whether upstream mail-server spam headers or standard
// spam subject prefixes indicate the message was already flagged as spam.
func IsProviderSpam(headers map[string]string, subject string) bool {
	for k, raw := range headers {
		v := strings.ToLower(strings.TrimSpace(raw))
		if v == "" {
			continue
		}
		switch strings.ReplaceAll(strings.ToLower(k), "-", "_") {
		case "x_spam_flag", "x_spam", "x_barracuda_spam_flag", "x_ironport_antispam":
			if v == "yes" || v == "true" || v == "1" || strings.HasPrefix(v, "yes,") || strings.HasPrefix(v, "yes ") {
				return true
			}
		case "x_spam_status":
			if strings.HasPrefix(v, "yes") {
				return true
			}
		case "x_spam_level":
			if strings.Count(v, "*") >= 5 {
				return true
			}
		case "x_rspamd_action":
			if slices.Contains([]string{"reject", "add header", "rewrite subject"}, v) {
				return true
			}
		case "x_forefront_antispam":
			if strings.Contains(v, "sfv:spm") || strings.Contains(v, "sfv:blk") {
				return true
			}
		}
	}
	sub := strings.ToLower(strings.TrimSpace(subject))
	for _, prefix := range []string{"[spam]", "***spam***", "**spam**", "[junk]"} {
		if strings.HasPrefix(sub, prefix) {
			return true
		}
	}
	return false
}

// ExtractHeadersFromRawMIME reads only the header block of a raw RFC 5322 email
// and returns the tracked spam/automation headers.
func ExtractHeadersFromRawMIME(raw []byte) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	// Trim to header section (up to blank line) so body bytes are never parsed.
	if idx := bytes.Index(raw, []byte("\r\n\r\n")); idx >= 0 {
		raw = raw[:idx+4]
	} else if idx := bytes.Index(raw, []byte("\n\n")); idx >= 0 {
		raw = raw[:idx+2]
	}
	tp := textproto.NewReader(bufio.NewReader(bytes.NewReader(raw)))
	hdr, err := tp.ReadMIMEHeader()
	if err != nil && len(hdr) == 0 {
		return nil
	}
	out := map[string]string{}
	for _, kv := range TrackedMIMEHeaders {
		if v := strings.TrimSpace(sdk.CleanUTF8(hdr.Get(kv[1]))); v != "" {
			out[kv[0]] = sdk.TruncateRunes(v, 512)
		}
	}
	return out
}

// IsBlockedSender checks whether fromAddr matches any sender or domain in mail_spam_blocklist.
func (m *Manager) IsBlockedSender(ctx context.Context, fromAddr string) bool {
	if m.db == nil {
		return false
	}
	sender, domain := SenderDomain(fromAddr)
	if sender == "" {
		return false
	}
	domains := []string{domain}
	for d := domain; ; {
		_, rest, ok := strings.Cut(d, ".")
		if !ok || !strings.Contains(rest, ".") {
			break
		}
		domains = append(domains, rest)
		d = rest
	}
	var exists bool
	err := m.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM mail_spam_blocklist
			WHERE (kind = 'sender' AND value = $1)
			   OR (kind = 'domain' AND value = ANY($2::text[]))
		)
	`, sender, domains).Scan(&exists)
	return err == nil && exists
}
