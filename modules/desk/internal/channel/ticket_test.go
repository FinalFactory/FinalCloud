package channel

import (
	"testing"

	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
)

func TestExtractTicketNumber(t *testing.T) {
	cases := []struct {
		prefix string
		text   string
		want   int64
	}{
		{"#", "Re: [#1001] Login issue", 1001},
		{"#", "Adding details for #1042.", 1042},
		{"#", "See ticket 2055 please", 2055},
		{"FF-", "Re: [FF-1088] Billing question", 1088},
		{"FF-", "ff-1099 update", 1099},
		{"#", "Color #1234ab is broken", 0},
		{"#", "Error in 2026 release", 0},
		{"#", "No ticket here", 0},
	}
	for _, tc := range cases {
		if got := ExtractTicketNumber(tc.prefix, tc.text); got != tc.want {
			t.Errorf("ExtractTicketNumber(%q, %q) = %d, want %d", tc.prefix, tc.text, got, tc.want)
		}
	}
}

func TestParseSelfClose(t *testing.T) {
	cases := []struct {
		prefix, subject, body string
		wantClose             bool
		wantTicket            int64
	}{
		{"#", "Re: [#1001] Login", "close", true, 1001},
		{"#", "Re: [#1001] Login", "CLOSE!", true, 1001},
		{"#", "New email", "#1042 close", true, 1042},
		{"#", "New email", "close #1042", true, 1042},
		{"#", "New email", "1042 close", true, 1042},
		{"FF-", "New email", "FF-1088 close", true, 1088},
		{"FF-", "New email", "close ff-1088", true, 1088},
		{"#", "Re: [#1001] Frage", "Erledigt.", true, 1001},
		{"#", "New email", "#1050 schließen", true, 1050},
		{"#", "#1099 close", "", true, 1099},
		// False-positive checks: normal messages mentioning "close" must NOT close the ticket.
		{"#", "Re: [#1001] Login", "Please don't close this yet", false, 0},
		{"#", "Re: [#1001] UI", "The button is too close to the edge", false, 0},
		{"#", "Re: [#1001] Login", "We are close to reproducing it on Android", false, 0},
		{"#", "Re: [#1001] Login", "Not resolved yet", false, 0},
	}
	for _, tc := range cases {
		gotClose, gotTicket := ParseSelfClose(tc.prefix, tc.subject, tc.body)
		if gotClose != tc.wantClose || gotTicket != tc.wantTicket {
			t.Errorf("ParseSelfClose(%q, %q, %q) = (%v, %d), want (%v, %d)",
				tc.prefix, tc.subject, tc.body, gotClose, gotTicket, tc.wantClose, tc.wantTicket)
		}
	}
}

func TestRenderTemplate(t *testing.T) {
	c := db.Conversation{TicketNumber: 1042, Name: "Alice Example", Subject: "Login issue"}
	got := RenderTemplate("Hi {{first_name}}, ticket {{ticket_id}} ({{ticket_number}}) for {{subject}}", "FF-", c)
	want := "Hi Alice, ticket FF-1042 (1042) for Login issue"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
