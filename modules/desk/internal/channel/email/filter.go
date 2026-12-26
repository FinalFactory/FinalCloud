package email

import (
	"slices"
	"strings"
	"time"

	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
)

type Detail struct {
	ID         string   `json:"id"`
	Account    string   `json:"account_id"`
	Address    string   `json:"account_email"`
	Folder     string   `json:"folder"`
	From       string   `json:"from_addr"`
	Name       string   `json:"from_name"`
	To         []string `json:"to_addrs"`
	CC         []string `json:"cc_addrs"`
	Labels     []string `json:"labels"`
	Subject    string   `json:"subject"`
	Spam       bool     `json:"is_spam"`
	Deleted    bool     `json:"is_deleted"`
	Category   string   `json:"llm_category"`
	Enrichment struct {
		Category string `json:"category"`
	} `json:"enrichment"`
	Headers    map[string]string `json:"headers_meta"`
	Header     string            `json:"message_id_hdr"`
	Reply      string            `json:"in_reply_to"`
	References string            `json:"references"`
	Plain      string            `json:"body_plain"`
	HTML       string            `json:"body_html"`
	Received   time.Time         `json:"received_at"`
	Files      []db.Attachment   `json:"attachments"`
}

func junk(s string) bool {
	return slices.Contains([]string{"spam", "newsletter"}, strings.ToLower(strings.TrimSpace(s)))
}
func (d Detail) discarded() bool {
	f := strings.ToLower(strings.TrimSpace(d.Folder))
	if i := strings.LastIndexAny(f, "/\\."); i >= 0 {
		f = f[i+1:]
	}
	return d.Spam || d.Deleted || slices.Contains([]string{"spam", "junk", "trash", "junk email", "deleted items", "papierkorb"}, f)
}
func (d Detail) Accept(rules []db.Rule, automated, extraSpam bool) bool {
	if d.discarded() || junk(d.Category) || junk(d.Enrichment.Category) {
		return false
	}
	folder := strings.ToLower(strings.TrimSpace(d.Folder))
	if i := strings.LastIndexAny(folder, "/\\."); i >= 0 {
		folder = folder[i+1:]
	}
	if slices.Contains([]string{"sent", "sent items", "sent mail", "drafts", "gesendet", "entwürfe"}, folder) {
		return false
	}
	sender := Address(d.From)
	local, domain, ok := strings.Cut(sender, "@")
	if !ok {
		return false
	}
	watched := false
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(r.Value))
		if v == "" {
			continue
		}
		switch r.Kind {
		case "email_blocklist_sender":
			if sender == v {
				return false
			}
		case "email_blocklist_domain":
			if domain == v || strings.HasSuffix(domain, "."+v) {
				return false
			}
		case "email_mailbox":
			watched = watched || strings.EqualFold(v, d.Account) || strings.EqualFold(v, d.Address)
		case "email_alias":
			watched = watched || strings.EqualFold(v, d.Address)
			for _, a := range slices.Concat(d.To, d.CC) {
				if Address(a) == v {
					watched = true
				}
			}
		case "email_label":
			for _, l := range d.Labels {
				if strings.EqualFold(l, v) {
					watched = true
				}
			}
		}
	}
	if !watched {
		return false
	}
	for k, raw := range d.Headers {
		v := strings.ToLower(strings.TrimSpace(raw))
		if v == "" {
			continue
		}
		switch strings.ReplaceAll(strings.ToLower(k), "-", "_") {
		case "x_spam_flag", "x_spam_status":
			if strings.HasPrefix(v, "yes") {
				return false
			}
		case "auto_submitted":
			if v != "no" {
				return false
			}
		case "precedence":
			if slices.Contains([]string{"bulk", "list", "junk", "auto_reply"}, v) {
				return false
			}
		case "list_id", "list_unsubscribe", "x_auto_response_suppress":
			return false
		}
	}
	if automated {
		base, _, _ := strings.Cut(local, "+")
		if strings.Contains(base, "bounce") || slices.Contains([]string{"noreply", "no-reply", "donotreply", "do-not-reply", "mailer-daemon", "postmaster", "notifications", "automated"}, base) {
			return false
		}
	}
	if extraSpam {
		s := strings.ToLower(strings.TrimSpace(d.Subject))
		if strings.HasPrefix(s, "[spam]") || strings.HasPrefix(s, "***spam***") {
			return false
		}
	}
	return true
}

var genericMailProviders = map[string]bool{
	"gmail": true, "googlemail": true, "outlook": true, "hotmail": true, "live": true,
	"icloud": true, "me": true, "yahoo": true, "proton": true, "protonmail": true,
	"gmx": true, "web": true, "t-online": true, "posteo": true, "mailbox": true,
}

var systemMailLabels = map[string]bool{
	"spam": true, "newsletter": true, "inbox": true, "trash": true, "sent": true, "drafts": true, "junk": true,
}

// AddressTags extracts brand (domain) and role (local part) tags from a receiving address.
func AddressTags(addr string) []string {
	a := Address(addr)
	local, domain, ok := strings.Cut(a, "@")
	if !ok {
		return nil
	}
	var out []string
	if parts := strings.Split(domain, "."); len(parts) >= 2 {
		brand := parts[len(parts)-2]
		if len(brand) >= 2 && !genericMailProviders[brand] {
			out = append(out, brand)
		}
	}
	role, _, _ := strings.Cut(local, "+")
	if len(role) >= 2 && len(role) <= 32 {
		out = append(out, role)
	}
	return out
}

// MatchTags collects auto-tags from matched intake rules, optional receiving-address
// derivation, and optional Mail Hub labels.
func (d Detail) MatchTags(rules []db.Rule, autoFromAddr, inheritLabels bool) []string {
	var out []string
	seen := map[string]bool{}
	add := func(tags ...string) {
		for _, t := range tags {
			t = strings.TrimSpace(t)
			if t == "" || len([]rune(t)) > 48 {
				continue
			}
			k := strings.ToLower(t)
			if !seen[k] {
				seen[k] = true
				out = append(out, t)
			}
		}
	}
	matchedAddr := ""
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(r.Value))
		if v == "" {
			continue
		}
		switch r.Kind {
		case "email_mailbox":
			if strings.EqualFold(v, d.Account) || strings.EqualFold(v, d.Address) {
				add(r.Tags...)
				if matchedAddr == "" && strings.Contains(d.Address, "@") {
					matchedAddr = d.Address
				}
			}
		case "email_alias":
			hit := strings.EqualFold(v, d.Address)
			for _, a := range slices.Concat(d.To, d.CC) {
				if Address(a) == v {
					hit = true
					break
				}
			}
			if hit {
				add(r.Tags...)
				if matchedAddr == "" {
					matchedAddr = v
				}
			}
		case "email_label":
			for _, l := range d.Labels {
				if strings.EqualFold(l, v) {
					add(r.Tags...)
					break
				}
			}
		}
	}
	if autoFromAddr {
		if matchedAddr == "" {
			matchedAddr = d.Address
		}
		add(AddressTags(matchedAddr)...)
	}
	if inheritLabels {
		for _, l := range d.Labels {
			l = strings.TrimSpace(l)
			if l != "" && !systemMailLabels[strings.ToLower(l)] {
				add(l)
			}
		}
	}
	return out
}
