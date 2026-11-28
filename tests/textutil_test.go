package tests

import (
	"testing"

	"github.com/iSundram/cartwright/internal/textutil"
)

func TestTextUtil(t *testing.T) {
	if got := textutil.Short("abcdefghijklmnop", 12); got != "abcdefghijkl…" {
		t.Fatalf("bad short: %q", got)
	}
	if got := textutil.Short("short", 12); got != "short" {
		t.Fatalf("short string changed: %q", got)
	}
	if got := textutil.Plain("\x1b[31mred\x1b[0m"); got != "red" {
		t.Fatalf("ANSI not stripped: %q", got)
	}
	if got := textutil.Truncate("日本語テスト", 3); got != "日本語…" {
		t.Fatalf("rune truncation broke: %q", got)
	}
}
