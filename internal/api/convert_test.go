package api

import "testing"

func TestFormatUSD(t *testing.T) {
	tests := []struct {
		pusd int64
		want string
	}{
		{0, "0"},
		{1, "0.000000000001"},
		{37_500, "0.0000000375"},    // one token at 0.0375 USD per million
		{67_500_000, "0.0000675"},   // 1000 tokens at 0.0375 + 200 at 0.15
		{3 * picoPerUSD, "3"},       // whole dollars
		{1_250_000_000_000, "1.25"}, // trailing zeros trimmed
		{9_223_372_036_854_775_807, "9223372.036854775807"},
		{-1_500_000_000_000, "-1.5"},
	}
	for _, tt := range tests {
		if got := formatUSD(tt.pusd); got != tt.want {
			t.Errorf("formatUSD(%d) = %q, want %q", tt.pusd, got, tt.want)
		}
	}
}
