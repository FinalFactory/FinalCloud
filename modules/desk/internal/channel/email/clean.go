package email

import (
	"golang.org/x/net/html"
	"net/mail"
	"regexp"
	"strings"
)

var prefix = regexp.MustCompile(`(?i)^(?:(?:re|fw|fwd|aw|wg|sv|antwort|tr)(?:\[\d+\])?\s*:\s*)+`)

func Normalize(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(prefix.ReplaceAllString(strings.TrimSpace(s), "")), " "))
}

var boundary = regexp.MustCompile(`(?i)^(?:on .+ wrote:|am .+ schrieb.*:|[- ]{3,}(?:original message|ursprüngliche nachricht|original-nachricht|forwarded message)[ -]*|--|sent from my (?:iphone|ipad|android).*|von meinem .* gesendet|get outlook for .*)$`)
var outlook = regexp.MustCompile(`(?i)^(from|von):.*\n\s*(sent|gesendet):`)

func Clean(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var out []string
	for i, line := range lines {
		l := strings.TrimSpace(line)
		if boundary.MatchString(l) || i+1 < len(lines) && outlook.MatchString(l+"\n"+lines[i+1]) {
			break
		}
		if strings.HasPrefix(l, ">") {
			continue
		}
		out = append(out, strings.TrimRight(line, " \t"))
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
func HTMLText(s string) string {
	doc, err := html.Parse(strings.NewReader(s))
	if err != nil {
		return ""
	}
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			out.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "head", "blockquote", "noscript":
				return
			case "br", "p", "div", "li", "tr":
				out.WriteByte('\n')
			}
			for _, a := range n.Attr {
				if a.Key == "class" && strings.Contains(a.Val, "gmail_quote") {
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && (n.Data == "p" || n.Data == "div") {
			out.WriteByte('\n')
		}
	}
	walk(doc)
	return Clean(out.String())
}
func Address(s string) string {
	a, e := mail.ParseAddress(s)
	if e != nil {
		return ""
	}
	return strings.ToLower(a.Address)
}
func wireID(id string) string {
	id = strings.Trim(strings.TrimSpace(id), "<>")
	if id == "" || len(id) > 998 || strings.ContainsAny(id, "<> \t\r\n") {
		return ""
	}
	return "<" + id + ">"
}

func Headers(reply, refs string) []string {
	ids := []string{}
	for _, v := range strings.Fields(reply + " " + refs) {
		if id := strings.Trim(v, "<>,"); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}
