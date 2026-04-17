package quota

import (
	"testing"
	"time"
)

func TestPeriodKeyInLocation_crossesAt0115(t *testing.T) {
	loc := time.FixedZone("test", -5*3600)
	// Still in window that opened previous calendar day at 01:05
	before := time.Date(2026, 4, 16, 1, 14, 0, 0, loc)
	got := PeriodKeyInLocation(before, loc)
	if got != "2026-04-15" {
		t.Fatalf("before 01:15: got key %q want 2026-04-15", got)
	}
	after := time.Date(2026, 4, 16, 1, 15, 0, 0, loc)
	got2 := PeriodKeyInLocation(after, loc)
	if got2 != "2026-04-16" {
		t.Fatalf("at 01:15: got key %q want 2026-04-16", got2)
	}
}

func TestPeriodKeyInLocation_sydneyExample(t *testing.T) {
	loc, err := time.LoadLocation("Australia/Sydney")
	if err != nil {
		t.Skip("tzdata missing:", err)
	}
	// Same instant globally: choose UTC time that is 01:04 in Sydney on a fixed date
	// (approximate; DST affects offset — use a midsummer date in Sydney if needed)
	sydney := time.Date(2026, 7, 16, 1, 14, 0, 0, loc)
	if PeriodKeyInLocation(sydney, loc) != "2026-07-15" {
		t.Fatalf("before Sydney 01:15: got %q", PeriodKeyInLocation(sydney, loc))
	}
	sydney2 := time.Date(2026, 7, 16, 1, 15, 0, 0, loc)
	if PeriodKeyInLocation(sydney2, loc) != "2026-07-16" {
		t.Fatalf("at Sydney 01:15: got %q", PeriodKeyInLocation(sydney2, loc))
	}
}

func TestIsAPISubmissionQuotaExhausted(t *testing.T) {
	if !IsAPISubmissionQuotaExhausted(1002, "x") {
		t.Fatal("1002")
	}
	if !IsAPISubmissionQuotaExhausted(1008, "x") {
		t.Fatal("1008")
	}
	if !IsAPISubmissionQuotaExhausted(0, "Daily quota exceeded") {
		t.Fatal("msg quota")
	}
	if IsAPISubmissionQuotaExhausted(2013, "bad params") {
		t.Fatal("2013 should not defer as quota")
	}
}
