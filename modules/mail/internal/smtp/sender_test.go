package smtp

import (
	"strings"
	"testing"
)

func TestRejectHeaderInjection(t *testing.T) {
	for _, field := range []string{"FromName", "FromAddress", "To", "Cc", "Bcc", "Subject", "InReplyTo"} {
		for _, sep := range []string{"\r", "\n", "\r\n"} {
			t.Run(field, func(t *testing.T) {
				acc := AccountConfig{FromAddress: "sender@example.org"}
				msg := OutgoingMessage{To: []string{"to@example.org"}}
				attack := "a@example.org" + sep + "Bcc: other@example.org"
				switch field {
				case "FromName":
					acc.FromName = attack
				case "FromAddress":
					acc.FromAddress = attack
				case "To":
					msg.To = []string{attack}
				case "Cc":
					msg.Cc = []string{attack}
				case "Bcc":
					msg.Bcc = []string{attack}
				case "Subject":
					msg.Subject = attack
				case "InReplyTo":
					msg.InReplyTo = attack
				}
				if _, _, err := prepare(acc, msg, "<id>"); err == nil {
					t.Fatal("accepted injected header")
				}
			})
		}
	}
}

func TestEnvelope(t *testing.T) {
	acc := AccountConfig{FromAddress: "a@example.org", FromName: "A, B"}
	msg := OutgoingMessage{To: []string{"Test <t@example.org>"}, Cc: []string{"t@example.org"}, Bcc: []string{"private@example.org"}, Subject: "Grüße", InReplyTo: "<id@example.org>"}
	raw, to, err := prepare(acc, msg, "<id>")
	if err != nil || strings.Join(to, ",") != "t@example.org,private@example.org" || strings.Contains(raw, "private") || strings.Contains(raw, "Bcc:") || !strings.Contains(raw, "Subject: =?utf-8?") {
		t.Fatal(raw, to, err)
	}
	msg.InReplyTo = "bad"
	if _, _, err := prepare(acc, msg, "<id>"); err == nil {
		t.Fatal("accepted bad reference")
	}
	msg.InReplyTo = ""
	msg.Bcc = make([]string, 100)
	for i := range msg.Bcc {
		msg.Bcc[i] = "b@example.org"
	}
	if _, _, err := prepare(acc, msg, "<id>"); err == nil {
		t.Fatal("accepted >100 recipients")
	}
}

func TestAutoReplyHeaders(t *testing.T) {
	acc := AccountConfig{FromAddress: "support@example.org", FromName: "Support"}
	normal, _, err := prepare(acc, OutgoingMessage{To: []string{"user@example.org"}, Subject: "Hi", BodyPlain: "Hello"}, "<id>")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(normal, "Auto-Submitted:") {
		t.Fatal("unexpected auto-reply header on normal message")
	}
	auto, _, err := prepare(acc, OutgoingMessage{To: []string{"user@example.org"}, Subject: "Re: [#1001] Hi", BodyPlain: "Received", AutoReply: true}, "<id>")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Auto-Submitted: auto-replied\r\n", "X-Auto-Response-Suppress: All\r\n", "Precedence: auto_reply\r\n"} {
		if !strings.Contains(auto, want) {
			t.Fatalf("missing %q in:\n%s", want, auto)
		}
	}
}
