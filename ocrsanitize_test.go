package main

import (
	"encoding/json"
	"testing"
)

func TestNormalizeOCRQuantity(t *testing.T) {
	cases := []struct {
		raw       string
		wantNorm  string
		wantValue int64
		wantOK    bool
	}{
		// The two real low-resolution misreads: 142378 -> "14237B".
		{"14237B", "142378", 142378, true},
		{"14237b", "142378", 142378, true},
		{"  14237B\t", "142378", 142378, true},
		{"14237B\n", "142378", 142378, true},
		{"[14237B]", "142378", 142378, true},
		{"：142378", "142378", 142378, true},
		{"142378。", "142378", 142378, true},
		{"\"142378\"", "142378", 142378, true},

		// Pure ASCII digits are returned unchanged (no value is reinterpreted).
		{"142378", "142378", 142378, true},
		{"0", "0", 0, true},
		{"50097", "50097", 50097, true},
		{" 142378 ", "142378", 142378, true},
		{"123456789012", "123456789012", 123456789012, true},

		// Other members of the lookalike set, upper and lower case.
		{"1O2345", "102345", 102345, true},
		{"l23456", "123456", 123456, true},
		{"I23456", "123456", 123456, true},
		{"L23456", "123456", 123456, true},
		{"S23456", "523456", 523456, true},
		{"G23456", "623456", 623456, true},
		{"Z23456", "223456", 223456, true},
		{"A23456", "423456", 423456, true},
		{"B23456", "823456", 823456, true},
		{"23456o", "234560", 234560, true},

		// Empty / whitespace / text-only.
		{"", "", 0, false},
		{"   ", "", 0, false},
		{"\t\r\n", "", 0, false},
		{"空", "", 0, false},
		{"abc", "", 0, false},
		{"O", "", 0, false},
		{"B", "", 0, false},

		// Unsupported characters / Chinese / internal separators.
		{"14237X", "", 0, false},
		{"14237C", "", 0, false},
		{"14237B金", "", 0, false},
		{"约14237B", "", 0, false},
		{"一万二千", "", 0, false},
		{"1,234", "", 0, false},
		{"1 000", "", 0, false},
		{"14237 B", "", 0, false},
		{"14237.8", "", 0, false},
		{"-14237", "", 0, false},
		{"１４２３７８", "", 0, false}, // full-width digits are not ASCII

		// Letters too dominant -> ambiguous, reject rather than guess.
		{"1O", "", 0, false},
		{"AB12", "", 0, false},
		{"A1B2C3", "", 0, false},

		// Absurdly long digit run -> reject as noise.
		{"1234567890123", "", 0, false},
	}
	for _, tc := range cases {
		norm, value, ok := normalizeOCRQuantity(tc.raw)
		if ok != tc.wantOK || norm != tc.wantNorm || value != tc.wantValue {
			t.Errorf("normalizeOCRQuantity(%q) = (%q, %d, %v), want (%q, %d, %v)",
				tc.raw, norm, value, ok, tc.wantNorm, tc.wantValue, tc.wantOK)
		}
		if q, qok := sanitizeOCRQuantity(tc.raw); qok != tc.wantOK || (qok && q != tc.wantValue) {
			t.Errorf("sanitizeOCRQuantity(%q) = (%d, %v), want (%d, %v)", tc.raw, q, qok, tc.wantValue, tc.wantOK)
		}
	}
}

func TestExtractQuantityHandlesOCRLookalikesWithoutBreakingLegacy(t *testing.T) {
	cases := []struct {
		text string
		want int64
		ok   bool
	}{
		// New: lookalike repair instead of silent truncation.
		{"14237B", 142378, true},
		{"14237b", 142378, true},
		{" 14237B ", 142378, true},
		{"l42378", 142378, true},
		// Pure digits are untouched.
		{"142378", 142378, true},
		{"50097", 50097, true},
		{"0", 0, true},
		// Unrepairable mixed tokens are rejected (the old regex would have
		// recorded 14237, 1, 12, or 123 respectively).
		{"14237X", 0, false},
		{"14237B金", 0, false},
		{"1O", 0, false},
		{"abc123", 0, false},
		// Legacy contract for Chinese units, decimals and comma/space quirks.
		{"135万", 1350000, true},
		{"1.35万", 13500, true},
		{"约 12.5 万元", 12, true},
		{"12万3456", 120000, true},
		{"1,234", 234, true},
		{"1 000", 0, true},
		{"12.34.5万", 345000, true},
		// Plain rejection stays the same.
		{"", 0, false},
		{"   ", 0, false},
		{"abc", 0, false},
		{"空", 0, false},
		{"万", 0, false},
	}
	for _, tc := range cases {
		got, ok := extractQuantity(tc.text)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("extractQuantity(%q) = (%d, %v), want (%d, %v)", tc.text, got, ok, tc.want, tc.ok)
		}
	}
}

func TestFloatValueForOCRConfidence(t *testing.T) {
	cases := []struct {
		in   any
		want float64
		ok   bool
	}{
		{json.Number("0.95334"), 0.95334, true},
		{float64(0.937), 0.937, true},
		{"0.95", 0.95, true},
		{nil, 0, false},
		{"not-a-number", 0, false},
		{json.Number("oops"), 0, false},
		{true, 0, false},
	}
	for _, tc := range cases {
		got, ok := floatValue(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("floatValue(%#v) = (%v, %v), want (%v, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if got := formatConfidence(0.95334, true); got != "0.953" {
		t.Errorf("formatConfidence = %q, want 0.953", got)
	}
	if got := formatConfidence(0, false); got != "未知" {
		t.Errorf("formatConfidence(missing) = %q, want 未知", got)
	}
}
