package api

import (
	"testing"
	"time"
)

func TestResolveAnalyticsRange(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)

	r := resolveAnalyticsRange("this_month", "", "", now)
	if r.From != "2026-06-01" || r.To != "2026-06-15" || r.Months != 1 {
		t.Fatalf("this_month: got %+v", r)
	}
	if r.PrevFrom != "2026-05-17" || r.PrevTo != "2026-05-31" {
		t.Fatalf("this_month prev: got %+v", r)
	}

	r = resolveAnalyticsRange("last_month", "", "", now)
	if r.From != "2026-05-01" || r.To != "2026-05-31" || r.Months != 1 {
		t.Fatalf("last_month: got %+v", r)
	}

	r = resolveAnalyticsRange("6m", "", "", now)
	if r.From != "2026-01-01" || r.To != "2026-06-15" || r.Months != 6 {
		t.Fatalf("6m: got %+v", r)
	}

	r = resolveAnalyticsRange("ytd", "", "", now)
	if r.From != "2026-01-01" || r.To != "2026-06-15" || r.Months != 6 {
		t.Fatalf("ytd: got %+v", r)
	}

	r = resolveAnalyticsRange("last_year", "", "", now)
	if r.From != "2025-01-01" || r.To != "2025-12-31" || r.Months != 12 {
		t.Fatalf("last_year: got %+v", r)
	}

	// Custom inverted dates swap cleanly.
	r = resolveAnalyticsRange("", "2026-04-30", "2026-04-01", now)
	if r.From != "2026-04-01" || r.To != "2026-04-30" {
		t.Fatalf("inverted custom: got %+v", r)
	}
}
