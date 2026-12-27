package channel

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
)

var (
	hashTicketRe    = regexp.MustCompile(`(?:^|[\s\[(:])#(\d{4,10})(?:$|[\s\]).,!?:;])`)
	keywordTicketRe = regexp.MustCompile(`(?i)\b(?:ticket|case|vorgang)\s*(?:id|nr\.?|number|#|:)?\s*#?(\d{4,10})\b`)
	bareDigitsRe    = regexp.MustCompile(`^\s*#?(\d{4,10})\s*$`)
	closeWordRe     = regexp.MustCompile(`(?i)^/?(?:close(?:\s+ticket)?|closed|resolve|resolved|solved|done|erledigt|schlie(?:ss|ß)en|ticket\s+schlie(?:ss|ß)en|geschlossen)$`)
	closeWithNumRe  = regexp.MustCompile(`(?i)^(?:(?:ticket\s+)?([A-Za-z0-9#_-]{0,12}?)(\d{4,10})\s+/?(?:close|closed|resolve|resolved|solved|done|erledigt|schlie(?:ss|ß)en|geschlossen)|/?(?:close(?:\s+ticket)?|resolve|erledigt|schlie(?:ss|ß)en(?:\s+ticket)?|ticket\s+schlie(?:ss|ß)en)\s+(?:ticket\s+)?([A-Za-z0-9#_-]{0,12}?)(\d{4,10}))$`)
)

// FormatTicket formats a sequential ticket number with the configured prefix (default "#").
func FormatTicket(prefix string, num int64) string {
	if num <= 0 {
		return ""
	}
	p := strings.TrimSpace(prefix)
	if p == "" {
		p = "#"
	}
	return p + strconv.FormatInt(num, 10)
}

// ExtractTicketNumber returns the first ticket number found across the provided texts.
func ExtractTicketNumber(prefix string, texts ...string) int64 {
	p := strings.TrimSpace(prefix)
	var customRe *regexp.Regexp
	if p != "" && p != "#" {
		customRe = regexp.MustCompile(`(?i)(?:^|[\s\[(:])` + regexp.QuoteMeta(p) + `(\d{4,10})(?:$|[\s\]).,!?:;])`)
	}
	for _, raw := range texts {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if customRe != nil {
			if m := customRe.FindStringSubmatch(raw); len(m) == 2 {
				if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
					return n
				}
			}
		}
		if m := hashTicketRe.FindStringSubmatch(raw); len(m) == 2 {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
				return n
			}
		}
		if m := keywordTicketRe.FindStringSubmatch(raw); len(m) == 2 {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// ExtractSearchTicketNumber parses a ticket number from a search query (e.g. "1001", "#1001", "FF-1001").
func ExtractSearchTicketNumber(prefix, q string) int64 {
	if n := ExtractTicketNumber(prefix, q); n > 0 {
		return n
	}
	if m := bareDigitsRe.FindStringSubmatch(q); len(m) == 2 {
		if n, err := strconv.ParseInt(m[1], 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

// ParseSelfClose detects an explicit customer self-close command such as "CLOSE", "#1001 close",
// "close FF-1001", or "erledigt" while rejecting ordinary sentences that happen to contain "close".
func ParseSelfClose(prefix, subject, body string) (bool, int64) {
	if ok, n := matchCloseText(prefix, body); ok {
		if n == 0 {
			n = ExtractTicketNumber(prefix, subject)
		}
		return true, n
	}
	if strings.TrimSpace(body) == "" {
		if ok, n := matchCloseText(prefix, subject); ok {
			return true, n
		}
	}
	return false, 0
}

func matchCloseText(prefix, raw string) (bool, int64) {
	s := strings.TrimSpace(raw)
	if s == "" || len([]rune(s)) > 80 {
		return false, 0
	}
	// Collapse whitespace/newlines and strip outer punctuation.
	cleaned := strings.Join(strings.Fields(s), " ")
	cleaned = strings.Trim(cleaned, " \t\r\n.!?,;:-[]()")
	if cleaned == "" {
		return false, 0
	}
	if closeWordRe.MatchString(cleaned) {
		return true, 0
	}
	if m := closeWithNumRe.FindStringSubmatch(cleaned); len(m) == 5 {
		pfx, digits := m[1], m[2]
		if digits == "" {
			pfx, digits = m[3], m[4]
		}
		if validClosePrefix(prefix, pfx) {
			if n, err := strconv.ParseInt(digits, 10, 64); err == nil && n > 0 {
				return true, n
			}
		}
	}
	return false, 0
}

func validClosePrefix(configured, found string) bool {
	f := strings.TrimSpace(found)
	if f == "" || f == "#" {
		return true
	}
	c := strings.TrimSpace(configured)
	return c != "" && strings.EqualFold(f, c)
}

// RenderTemplate fills {{ticket_id}}, {{ticket_number}}, {{first_name}}, and {{subject}}.
func RenderTemplate(tmpl, prefix string, c db.Conversation) string {
	firstName := "there"
	if fields := strings.FieldsFunc(strings.TrimSpace(c.Name), func(r rune) bool {
		return r == ' ' || r == '\t' || r == '.' || r == '@'
	}); len(fields) > 0 && fields[0] != "" {
		firstName = fields[0]
	}
	ticketID := FormatTicket(prefix, c.TicketNumber)
	ticketNum := ""
	if c.TicketNumber > 0 {
		ticketNum = strconv.FormatInt(c.TicketNumber, 10)
	}
	r := strings.NewReplacer(
		"{{ticket_id}}", ticketID,
		"{{ticket_number}}", ticketNum,
		"{{first_name}}", firstName,
		"{{subject}}", strings.TrimSpace(c.Subject),
	)
	return strings.TrimSpace(r.Replace(tmpl))
}
