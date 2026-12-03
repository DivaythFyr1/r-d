package tools

import (
	"strings"
	"testing"
)

func TestSearchString(t *testing.T) {
	got, err := SearchString(`<source src="http://a/b.m3u8" type="x">`, `<source src="`, `"`)
	if err != nil || got != "http://a/b.m3u8" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, s := range []string{`no start here at all, long enough`, `<source src="unterminated`} {
		if _, err := SearchString(s, `<source src="`, `"`); err == nil {
			t.Errorf("expected error for %q", s)
		}
	}
}

func TestPercentPrase(t *testing.T) {
	got := PercentPrase([]any{"55:00", "1:10:00", "1:30:00"})
	if got[0] < 61.1 || got[0] > 61.2 || got[1] < 77.7 || got[1] > 77.8 {
		t.Errorf("unexpected percentages: %v", got)
	}
	for name, in := range map[string][]any{
		"not a string": {1, 2, 3},
		"not a number": {"a", "b", "c"},
		"zero total":   {"1:00", "2:00", "0:00"},
	} {
		if got := PercentPrase(in); got != [2]float32{0, 100} {
			t.Errorf("%s: expected default, got %v", name, got)
		}
	}
}

func TestShortenString(t *testing.T) {
	if got := ShortenString("abcdef", 3); got != "abc" {
		t.Error(got)
	}
	if got := ShortenString("ab", 3); got != "ab" {
		t.Error(got)
	}
	if got := ShortenString("abc", -1); got != "" {
		t.Error(got)
	}
}

func TestFormat(t *testing.T) {
	cases := map[string]string{
		FormatMinutes(0.5):  "30.0 secs",
		FormatMinutes(30):   "30.0 mins",
		FormatMinutes(120):  "2.0 hours",
		FormatMinutes(2880): "2.0 days",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("got %q want %q", got, want)
		}
	}
	if got := FormatBytesPerSecond(2500000); got != "2.5 MB/s" {
		t.Error(got)
	}
}

func TestFormatedHeaderDoesNotMutateInput(t *testing.T) {
	in := map[string]string{"Cookie": "c", "User-Agent": "ua"}
	out := FormatedHeader(in, "", PLAYLIST_HEADER, nil)
	if _, ok := out["Cookie"]; ok {
		t.Error("playlist header must not send the cookie")
	}
	if in["Cookie"] != "c" || len(in) != 2 {
		t.Errorf("input modified: %v", in)
	}
	if !strings.Contains(FormatedHeader(in, "u", API_PLAYLIST_HEADER, nil)["Referer"], "u") {
		t.Error("referer missing")
	}
}
