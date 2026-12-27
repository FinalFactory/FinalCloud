package email

import (
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	"slices"
	"testing"
)

func rule(k, v string) db.Rule { return db.Rule{Kind: "email_" + k, Value: v, Enabled: true} }
func TestWatchedSources(t *testing.T) {
	d := Detail{Account: "a", Address: "box@test.com", To: []string{"Support <HELP@test.com>"}, CC: []string{"ops@test.com"}, From: "Customer@other.test", Labels: []string{"Desk"}}
	for _, r := range []db.Rule{rule("mailbox", "a"), rule("mailbox", "BOX@test.com"), rule("alias", "box@test.com"), rule("alias", "help@test.com"), rule("alias", "ops@test.com"), rule("label", "desk")} {
		t.Run(r.Value, func(t *testing.T) {
			if !d.Accept([]db.Rule{r}, true, true) {
				t.Fatal("watched message rejected")
			}
			r.Enabled = false
			if d.Accept([]db.Rule{r}, true, true) {
				t.Fatal("disabled rule accepted")
			}
		})
	}
	if d.Accept(nil, true, true) || d.Accept([]db.Rule{rule("mailbox", "wrong")}, true, true) {
		t.Fatal("unwatched mail accepted")
	}
	for _, r := range []db.Rule{rule("blocklist_sender", "customer@other.test"), rule("blocklist_domain", "Other.Test")} {
		if d.Accept([]db.Rule{rule("mailbox", "a"), r}, true, true) {
			t.Fatal("blocklist missed")
		}
	}
}
func TestSpamProtection(t *testing.T) {
	rules := []db.Rule{rule("mailbox", "a")}
	base := Detail{Account: "a", From: "user@example.com"}
	reject := func(d Detail) {
		t.Helper()
		if d.Accept(rules, true, true) {
			t.Errorf("accepted %+v", d)
		}
	}
	for _, f := range []string{"SPAM", "junk", "Trash", "Sent", "Drafts", "[Gmail]/Spam", "INBOX.Junk"} {
		d := base
		d.Folder = f
		reject(d)
	}
	d := base
	d.Spam = true
	reject(d)
	d = base
	d.Deleted = true
	reject(d)
	for _, v := range []string{"spam", "Newsletter"} {
		d := base
		d.Enrichment.Category = v
		reject(d)
	}
	for k, values := range map[string][]string{
		"X-Spam-Flag": {"YES indeed"}, "x_spam_status": {"Yes, score=20"}, "Auto-Submitted": {"auto-generated", "auto-replied"},
		"Precedence": {"bulk", "list", "junk", "auto_reply"}, "List-Id": {"abc"}, "List-Unsubscribe": {"<mailto:unsubscribe@test>"}, "X-Auto-Response-Suppress": {"All"},
	} {
		t.Run(k, func(t *testing.T) {
			for _, v := range values {
				d := base
				d.Headers = map[string]string{k: v}
				if d.Accept(rules, true, true) {
					t.Fatal(v)
				}
			}
		})
	}
	d = base
	d.Headers = map[string]string{"auto_submitted": "no", "x_spam_status": "No"}
	if !d.Accept(rules, true, true) {
		t.Fatal("human message rejected")
	}
	for _, name := range []string{"noreply", "NO-REPLY", "donotreply", "mailer-daemon", "postmaster", "bounce-123", "notifications", "automated", "noreply+12"} {
		d := base
		d.From = name + "@example.com"
		reject(d)
		if !d.Accept(rules, false, true) {
			t.Fatal(name)
		}
	}
	d = base
	d.Subject = "[SPAM] promo"
	reject(d)
	if !d.Accept(rules, true, false) {
		t.Fatal("extra filter toggle ignored")
	}
}
func TestCleanAndThreadKeys(t *testing.T) {
	for _, tail := range []string{"> old", "On Monday, A wrote:\nold", "Am 1. Mai schrieb Max:\nalt", "-----Original Message-----\nold", "From: Me\nSent: Tuesday\nold", "-- \nSignature", "Sent from my iPhone"} {
		if s := Clean("New\r\n\r\n" + tail); s != "New" {
			t.Errorf("%q => %q", tail, s)
		}
	}
	if s := HTMLText("<p>Hello &amp; welcome</p><script>hidden</script><blockquote>quote</blockquote>"); s != "Hello & welcome" {
		t.Fatal(s)
	}
	if Normalize("  AW: Re: WG: Fwd:  Broken   App ") != "broken app" {
		t.Fatal("subject")
	}
	if Normalize("Re: [#1001] Broken App") != "broken app" || Normalize("AW: [FF-1042] Re: Broken App") != "broken app" {
		t.Fatal("ticket subject normalization")
	}
	if got := FormatOutboundSubject("Login", "#1001"); got != "Re: [#1001] Login" {
		t.Fatalf("FormatOutboundSubject = %q", got)
	}
	if got := FormatOutboundSubject("Re: [#1001] Login", "#1001"); got != "Re: [#1001] Login" {
		t.Fatalf("FormatOutboundSubject dedup = %q", got)
	}
	if !slices.Equal(Headers("<reply>", "<root> second"), []string{"reply", "root", "second"}) {
		t.Fatal("headers")
	}
}
func TestAutoTagsAndMailLabels(t *testing.T) {
	if got := AddressTags("legal@finalfactory.de"); !slices.Equal(got, []string{"finalfactory", "legal"}) {
		t.Fatalf("AddressTags(finalfactory) = %v", got)
	}
	if got := AddressTags("support+vip@gmail.com"); !slices.Equal(got, []string{"support"}) {
		t.Fatalf("AddressTags(gmail) = %v", got)
	}
	r := db.Rule{Kind: "email_mailbox", Value: "a", Enabled: true, Tags: []string{"Final Factory", "Legal"}}
	d := Detail{Account: "a", Address: "legal@finalfactory.de", Labels: []string{"VIP", "spam", "inbox"}}
	got := d.MatchTags([]db.Rule{r}, true, true)
	if !slices.Equal(got, []string{"Final Factory", "Legal", "finalfactory", "VIP"}) {
		t.Fatalf("MatchTags = %v", got)
	}
	if got := d.MatchTags([]db.Rule{r}, false, false); !slices.Equal(got, []string{"Final Factory", "Legal"}) {
		t.Fatalf("MatchTags(rule only) = %v", got)
	}
}
