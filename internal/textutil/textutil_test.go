package textutil

import (
	"strconv"
	"testing"
)

func TestTruncateRuneBoundaries(t *testing.T) {
	cases := []struct {
		name string
		s    string
		n    int
		want string
	}{
		{"empty", "", 0, ""},
		{"empty with positive n", "", 5, ""},
		{"zero n keeps ellipsis only", "abc", 0, "…"},
		{"one rune", "abc", 1, "a…"},
		{"two runes", "abc", 2, "ab…"},
		{"exact length", "abc", 3, "abc"},
		{"n one beyond length", "abc", 4, "abc"},
		{"n much larger", "abc", 100, "abc"},
		{"single rune truncated", "x", 0, "…"},
		{"single rune exact", "x", 1, "x"},
		{"spaces count as runes", "a b c", 3, "a b…"},
		{"newline counts as a rune", "a\nb", 1, "a…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Truncate(c.s, c.n); got != c.want {
				t.Fatalf("Truncate(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
			}
		})
	}
}

func TestTruncateUnicodeAndInvalidUTF8(t *testing.T) {
	cases := []struct {
		name string
		s    string
		n    int
		want string
	}{
		{"japanese exact", "日本語", 3, "日本語"},
		{"japanese cut", "日本語テスト", 3, "日本語…"},
		{"multibyte emoji", "👍🏽ab", 1, "👍…"},
		{"emoji sequence counted per rune", "👍🏽ab", 2, "👍🏽…"},
		{"combining mark counted separately", "e\u0301x", 1, "e…"},
		{"combining mark kept with base", "e\u0301x", 2, "e\u0301…"},
		{"invalid byte becomes one rune", "a\xffb", 2, "a\uFFFD…"},
		{"invalid byte below limit", "a\xffb", 3, "a\xffb"},
		{"zero width joiner is a rune", "a\u200Db", 2, "a\u200D…"},
		{"bidi control is a rune", "a\u202Eb", 1, "a…"},
		{"null byte is a rune", "a\x00b", 2, "a\x00…"},
		{"cjk punctuation", "你好，世界", 4, "你好，世…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Truncate(c.s, c.n); got != c.want {
				t.Fatalf("Truncate(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
			}
		})
	}
}

func TestShortDelegatesToTruncate(t *testing.T) {
	cases := []struct {
		s    string
		n    int
		want string
	}{
		{"abcdefghijklmnop", 12, "abcdefghijkl…"},
		{"short", 12, "short"},
		{"short", 5, "short"},
		{"short", 4, "shor…"},
		{"", 3, ""},
		{"日本語テスト", 3, "日本語…"},
		{"a\xffb", 2, "a\uFFFD…"},
		{"  spaced  ", 3, "  s…"},
	}
	for _, c := range cases {
		if got := Short(c.s, c.n); got != c.want {
			t.Fatalf("Short(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
		if got, want := Short(c.s, c.n), Truncate(c.s, c.n); got != want {
			t.Fatalf("Short(%q, %d) = %q but Truncate = %q", c.s, c.n, got, want)
		}
	}
}

func TestTruncateNegativeNPanics(t *testing.T) {
	// Current behaviour: []rune(s)[:n] panics for any negative n, even on an
	// empty string, because len(r) <= n is false when n is negative.
	for _, input := range []string{"abc", ""} {
		for _, n := range []int{-1, -5, -100} {
			t.Run("input_"+strconv.Quote(input)+"_n_"+strconv.Itoa(n), func(t *testing.T) {
				func() {
					defer func() {
						if recover() == nil {
							t.Fatalf("Truncate(%q, %d) did not panic", input, n)
						}
					}()
					_ = Truncate(input, n)
				}()
			})
		}
	}
}

func TestPlainStripsANSI(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"plain unchanged", "oat milk 1L", "oat milk 1L"},
		{"basic sgr", "\x1b[31mred\x1b[0m", "red"},
		{"multiple codes", "\x1b[1m\x1b[4mbold underline\x1b[0m", "bold underline"},
		{"compound params", "\x1b[1;32mgreen\x1b[0m", "green"},
		{"cursor codes", "\x1b[?25lX\x1b[?25h", "X"},
		{"erase line", "\x1b[1Krest", "rest"},
		{"unicode preserved", "\x1b[31m日本語 😀\x1b[0m", "日本語 😀"},
		{"trailing escape", "abc\x1b", "abc"},
		{"escape with params only", "a\x1b[123", "a"},
		{"nested escape", "\x1b[31\x1b[0mZ", "Z"},
		{"osc title stops at first letter", "\x1b]0;title\ahello", "itle\ahello"},
		{"invalid utf8 normalized", "\xffabc", "\uFFFDabc"},
		{"newline preserved", "a\nb", "a\nb"},
		{"tabs preserved", "a\tb", "a\tb"},
		{"double spaces preserved", "a  b", "a  b"},
		{"escape between words", "buy\x1b[0m now", "buy now"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Plain(c.in); got != c.want {
				t.Fatalf("Plain(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestPlainIdempotent(t *testing.T) {
	for _, s := range []string{
		"\x1b[31mred\x1b[0m",
		"\x1b]0;title\ahello",
		"日本語 café",
		"\x1b[1Krest\x1b[0m",
		"",
	} {
		once := Plain(s)
		if twice := Plain(once); twice != once {
			t.Fatalf("Plain is not idempotent for %q: %q -> %q", s, once, twice)
		}
	}
}
