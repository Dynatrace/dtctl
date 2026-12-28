package api

import "testing"

// TestQuoteArgIsShellSafe: suggestions echo the caller's own argv, so every
// value must paste into a POSIX shell as exactly one literal word.
func TestQuoteArgIsShellSafe(t *testing.T) {
	for in, want := range map[string]string{
		"staging":                "staging",
		"--context=staging":      "--context=staging",
		"dt.statistics.Analyzer": "dt.statistics.Analyzer",
		"seg-1":                  "seg-1",
		"":                       "''",
		"My API":                 "'My API'",
		"$(touch${IFS}/tmp/pwn)": "'$(touch${IFS}/tmp/pwn)'",
		"`id`":                   "'`id`'",
		"a;b":                    "'a;b'",
		"a|b":                    "'a|b'",
		"a&b":                    "'a&b'",
		`a"b`:                    `'a"b'`,
		"it's":                   `'it'\''s'`,
		"~":                      "'~'",
		"*":                      "'*'",
		"=ls":                    "'=ls'",
		"x\ny":                   "'x\ny'",
	} {
		if got := QuoteArg(in); got != want {
			t.Errorf("QuoteArg(%q) = %s, want %s", in, got, want)
		}
	}
}
