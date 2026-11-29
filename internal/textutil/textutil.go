// Package textutil contains tiny display helpers shared by CLI, report and
// monitor code. None of it is used to make safety decisions.
package textutil

import "strings"

// Short truncates to n runes with an ellipsis, safe for UTF-8.
func Short(s string, n int) string {
	return Truncate(s, n)
}

// Truncate limits a string to n runes and appends an ellipsis when cut.
func Truncate(s string, n int) string {
	if n < 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Plain strips ANSI escape sequences from terminal output.
func Plain(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		if r == 0x1b {
			in = true
			continue
		}
		if in {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				in = false
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
