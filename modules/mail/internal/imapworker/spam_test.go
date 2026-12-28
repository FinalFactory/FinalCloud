package imapworker

import "testing"

func TestSenderDomainAndNormalizeSpamRule(t *testing.T) {
	addr, dom := SenderDomain("Alice Example <Alice.User@Sub.Example.COM>")
	if addr != "alice.user@sub.example.com" || dom != "sub.example.com" {
		t.Fatalf("unexpected SenderDomain result: %q, %q", addr, dom)
	}
	if a, d := SenderDomain("not-an-email"); a != "" || d != "" {
		t.Fatalf("expected empty for invalid address, got %q, %q", a, d)
	}

	if v, ok := NormalizeSpamRule("sender", "  SPAM@Bad.Example "); !ok || v != "spam@bad.example" {
		t.Fatalf("unexpected sender normalize: %q, %v", v, ok)
	}
	if _, ok := NormalizeSpamRule("sender", "bad.example"); ok {
		t.Fatalf("expected sender without @ to fail")
	}
	if v, ok := NormalizeSpamRule("domain", "*@Sub.Spam.Example"); !ok || v != "sub.spam.example" {
		t.Fatalf("unexpected domain normalize: %q, %v", v, ok)
	}
	if v, ok := NormalizeSpamRule("domain", "@Spam.Example"); !ok || v != "spam.example" {
		t.Fatalf("unexpected @domain normalize: %q, %v", v, ok)
	}
	if _, ok := NormalizeSpamRule("domain", "localhost"); ok {
		t.Fatalf("expected TLD-less domain to fail")
	}
}

func TestMatchesBlocklist(t *testing.T) {
	senders := map[string]bool{"bad@good.example": true}
	domains := map[string]bool{"spammer.org": true}

	if !MatchesBlocklist("BAD@good.example", senders, domains) {
		t.Fatalf("expected exact sender match")
	}
	if MatchesBlocklist("ok@good.example", senders, domains) {
		t.Fatalf("unexpected match for unblocked sender on same domain")
	}
	if !MatchesBlocklist("sales@spammer.org", senders, domains) {
		t.Fatalf("expected exact domain match")
	}
	if !MatchesBlocklist("bot@mail.sub.spammer.org", senders, domains) {
		t.Fatalf("expected subdomain match")
	}
	if MatchesBlocklist("bot@notspammer.org", senders, domains) {
		t.Fatalf("must not suffix-match unrelated domain")
	}
}

func TestIsProviderSpam(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]string
		subject string
		want    bool
	}{
		{"x-spam-flag yes", map[string]string{"x_spam_flag": "YES"}, "Hi", true},
		{"x-spam-flag no", map[string]string{"x_spam_flag": "NO"}, "Hi", false},
		{"x-spam-status yes", map[string]string{"x_spam_status": "Yes, score=8.4 required=5.0"}, "Offer", true},
		{"x-spam-status no", map[string]string{"x_spam_status": "No, score=-1.2 required=5.0"}, "Invoice", false},
		{"x-spam-level high", map[string]string{"x_spam_level": "******"}, "Offer", true},
		{"x-spam-level low", map[string]string{"x_spam_level": "**"}, "Hi", false},
		{"rspamd add header", map[string]string{"x_rspamd_action": "add header"}, "Deal", true},
		{"rspamd no action", map[string]string{"x_rspamd_action": "no action"}, "Hello", false},
		{"exchange sfv spm", map[string]string{"x_forefront_antispam": "CIP:1.2.3.4;SFV:SPM;SCL:5"}, "Deal", true},
		{"exchange sfv nspm", map[string]string{"x_forefront_antispam": "CIP:1.2.3.4;SFV:NSPM;SCL:1"}, "Hello", false},
		{"barracuda", map[string]string{"x_barracuda_spam_flag": "YES"}, "Deal", true},
		{"subject prefix [SPAM]", nil, "[SPAM] Buy now", true},
		{"subject prefix ***SPAM***", nil, "***SPAM*** Promo", true},
		{"clean email", map[string]string{"x_spam_flag": "NO"}, "Weekly report", false},
	}
	for _, tc := range cases {
		if got := IsProviderSpam(tc.headers, tc.subject); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestExtractHeadersFromRawMIME(t *testing.T) {
	raw := []byte("From: promo@bad.example\r\n" +
		"Subject: Hello\r\n" +
		"X-Spam-Flag: YES\r\n" +
		"X-Spam-Status: Yes, score=9.1\r\n" +
		"X-Rspamd-Action: add header\r\n" +
		"\r\n" +
		"Body text with fake header:\r\nX-Barracuda-Spam-Flag: YES\r\n")
	got := ExtractHeadersFromRawMIME(raw)
	if got["x_spam_flag"] != "YES" {
		t.Fatalf("expected x_spam_flag=YES, got %v", got)
	}
	if got["x_rspamd_action"] != "add header" {
		t.Fatalf("expected x_rspamd_action, got %v", got)
	}
	if got["x_barracuda_spam_flag"] != "" {
		t.Fatalf("body headers must not be extracted, got %v", got)
	}
	if !IsProviderSpam(got, "Hello") {
		t.Fatalf("expected extracted headers to trigger IsProviderSpam")
	}
}
