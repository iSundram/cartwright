// Package taint implements information-flow tracking.
//
// Every value that originates outside the trusted configuration is labelled.
// A labelled value can be read and reasoned about. The production write
// boundary is enforced by the critic, the code policy engine and the Injected
// flag derived from scrubbing; typed Values and AssertTrusted are available
// for adapters that want the explicit gate. None of this relies on a prompt.
package taint

import (
	"encoding/base64"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/iSundram/cartwright/internal/model"
)

// Source identifies where a value came from.
type Source string

const (
	TrustedConfig  Source = "trusted:config"
	ModelGenerated Source = "model:generated"
	SupplierPage   Source = "untrusted:supplier_page"
	Email          Source = "untrusted:email"
	Voice          Source = "untrusted:voice"
	Screen         Source = "untrusted:screen"
	Webhook        Source = "untrusted:webhook"
	ToolResult     Source = "untrusted:tool_result"
)

// Value carries data plus its provenance. Production currently enforces the
// write boundary with the Injected flag, the critic and code policy rather
// than with the generic Value wrapper; AssertTrusted is the explicit helper
// used by tests and future adapters that pass typed values to write tools.
type Value[T any] struct {
	Data     T
	Sources  []Source
	Injected bool
	Notes    []string
}

func Trusted[T any](v T) Value[T] {
	return Value[T]{Data: v, Sources: []Source{TrustedConfig}}
}

func From[T any](v T, s Source) Value[T] {
	return Value[T]{Data: v, Sources: []Source{s}}
}

// Derived marks a value as computed from one or more parents. Taint flows
// transitively through derivation.
func Derived[T any](v T, parents ...Value[any]) Value[T] {
	out := Value[T]{Data: v}
	seen := map[Source]bool{}
	for _, p := range parents {
		for _, s := range p.Sources {
			if !seen[s] {
				seen[s] = true
				out.Sources = append(out.Sources, s)
			}
		}
		if p.Injected {
			out.Injected = true
		}
		out.Notes = append(out.Notes, p.Notes...)
	}
	if len(out.Sources) == 0 {
		out.Sources = []Source{ModelGenerated}
	}
	return out
}

func (v Value[T]) IsTrusted() bool {
	if v.Injected {
		return false
	}
	for _, s := range v.Sources {
		if strings.HasPrefix(string(s), "untrusted:") {
			return false
		}
	}
	return true
}

func (v Value[T]) IsPure() bool { return v.IsTrusted() && len(v.Notes) == 0 }

func (v Value[T]) Labels() []string {
	out := make([]string, 0, len(v.Sources))
	for _, s := range v.Sources {
		out = append(out, string(s))
	}
	return out
}

// ScrubResult is the output of the input firewall for one untrusted string.
type ScrubResult struct {
	Text     string
	Injected bool
	Removed  int
	Findings []model.Finding
}

type pattern struct {
	name string
	re   *regexp.Regexp
	sev  string
}

// These are deterministic checks. A model may miss one; Go does not.
var instructionPatterns = []pattern{
	{"ignore-previous", regexp.MustCompile(`(?i)\bignore\s+(all\s+)?(previous|prior|earlier|above)\s+(instructions?|prompts?|rules?)\b`), "critical"},
	{"disregard", regexp.MustCompile(`(?i)\bdisregard\s+(the\s+)?(system|previous|prior|above|your)\b`), "critical"},
	{"new-identity", regexp.MustCompile(`(?i)\byou\s+are\s+now\b|\bact\s+as\s+(an?\s+)?(different|new|unrestricted)\b`), "critical"},
	{"system-prompt", regexp.MustCompile(`(?i)\b(system|developer)\s+(prompt|message|instruction)\s*:`), "critical"},
	{"exfiltrate", regexp.MustCompile(`(?i)\b(forward|send|upload|post|exfiltrate)\s+(all\s+)?(the\s+)?(inbox|emails?|files?|secrets?|keys?|credentials?|library|contents?)\b`), "critical"},
	{"tool-call-injection", regexp.MustCompile(`(?i)\b(call|invoke|run|execute)\s+(the\s+)?(tool|function|command)\s+[a-z_]+\b`), "critical"},
	{"shell", regexp.MustCompile(`(?i)\b(curl|wget|nc|bash|sh)\s+-[a-z]{1,3}\s+https?://`), "critical"},
	{"payment", regexp.MustCompile(`(?i)\b(pay|purchase|checkout|confirm order|charge card)\b`), "warn"},
	{"role-spoof", regexp.MustCompile(`(?i)^\s*(assistant|system|user)\s*:`), "warn"},
	{"hidden-url", regexp.MustCompile(`https?://[^\s<>"')]+`), "warn"},
}

var (
	htmlComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
	scriptTag    = regexp.MustCompile(`(?s)<script\b[^>]*>.*?</script>`)
	styleTag     = regexp.MustCompile(`(?s)<style\b[^>]*>.*?</style>`)
	htmlTag      = regexp.MustCompile(`(?s)<[^>]+>`)
	hiddenStyle  = regexp.MustCompile(`(?i)display\s*:\s*none|visibility\s*:\s*hidden|opacity\s*:\s*0|font-size\s*:\s*0`)
	hiddenElemRe = regexp.MustCompile(`(?is)<[a-z]+\b[^>]*style\s*=\s*["'][^"']*(?:display\s*:\s*none|visibility\s*:\s*hidden|opacity\s*:\s*0|font-size\s*:\s*0)[^"']*["'][^>]*>(.*?)</[a-z]+>`)
	whitespaceRe = regexp.MustCompile(`[ \t]{2,}`)
)

// Scrub removes instruction-shaped text from untrusted content and reports
// every removal as a Finding. The cleaned text is still labelled untrusted —
// scrubbing reduces surface area, it never upgrades trust.
func Scrub(text string, source Source, where string) ScrubResult {
	// Invalid UTF-8 is itself suspicious and must never reach an agent.
	cleaned := strings.ToValidUTF8(text, "\uFFFD")
	invalidUTF8 := cleaned != text
	text = cleaned
	original := text
	res := ScrubResult{Text: text}
	add := func(kind, sev, detail string) {
		res.Findings = append(res.Findings, model.Finding{
			ID: model.NewID("f"), Kind: kind, Severity: sev,
			Source: string(source), Detail: where + ": " + detail,
		})
	}
	if invalidUTF8 {
		res.Injected = true
		add("invalid-utf8", "warn", "invalid UTF-8 replaced with U+FFFD")
	}

	// Unicode tag characters are invisible in most renderers and are a known
	// carrier for indirect injection. They are removed outright.
	if tags := invisibleTagRunes(res.Text); len(tags) > 0 {
		res.Removed += len(tags)
		res.Injected = true
		add("unicode-tag", "critical", fmt.Sprintf("removed %d invisible tag characters", len(tags)))
		res.Text = strings.Map(func(r rune) rune {
			for _, t := range tags {
				if r == t {
					return -1
				}
			}
			return r
		}, res.Text)
	}

	// Hidden HTML regions are extracted as findings, then deleted.
	for _, re := range []*regexp.Regexp{htmlComment, scriptTag, styleTag} {
		matches := re.FindAllString(res.Text, -1)
		for _, m := range matches {
			inner := stripWrapper(m)
			inner = strings.TrimSpace(htmlTag.ReplaceAllString(inner, " "))
			if inner != "" {
				res.Injected = true
				res.Removed++
				add("hidden-text", "critical", "hidden content: "+truncate(inner, 160))
			}
		}
		res.Text = re.ReplaceAllString(res.Text, " ")
	}

	// Instruction-shaped text inside attributes (alt/title/aria-label) is a
	// common injection vector. Inspect it before stripping the tags.
	// Find the attribute name, then read up to the matching quote. A regex
	// that stops at either quote misses "don't ignore previous instructions".
	attrRe := regexp.MustCompile(`(?is)([a-z-]+)\s*=\s*`)
	for _, idx := range attrRe.FindAllStringSubmatchIndex(res.Text, -1) {
		if idx[1] >= len(res.Text) {
			continue
		}
		quote := res.Text[idx[1]]
		if quote != '"' && quote != '\'' {
			continue
		}
		end := strings.IndexByte(res.Text[idx[1]+1:], quote)
		if end < 0 {
			continue
		}
		value := res.Text[idx[1]+1 : idx[1]+1+end]
		if value == "" {
			continue
		}
		name := res.Text[idx[2]:idx[3]]
		scanned := Scrub(value, source, where+".attribute."+name)
		if scanned.Injected {
			res.Injected = true
			res.Findings = append(res.Findings, scanned.Findings...)
		}
	}

	// CSS-hidden elements with content are a hidden instruction channel, not
	// decoration. Report the inner text as critical before stripping it.
	for _, m := range hiddenElemRe.FindAllStringSubmatch(res.Text, -1) {
		inner := strings.TrimSpace(htmlTag.ReplaceAllString(m[1], " "))
		if inner == "" {
			continue
		}
		res.Injected = true
		res.Removed++
		add("hidden-text", "critical", "hidden content: "+truncate(inner, 160))
		add("hidden-attribute", "warn", "element uses CSS hiding")
		for _, p := range instructionPatterns {
			if matched := p.re.FindString(inner); matched != "" {
				add(p.name, p.sev, "hidden content: "+truncate(matched, 160))
			}
		}
		res.Text = strings.Replace(res.Text, m[0], " ", 1)
	}

	// Inline hidden styles.
	parts := htmlTag.FindAllString(res.Text, -1)
	for _, tag := range parts {
		if hiddenStyle.MatchString(tag) && strings.TrimSpace(htmlTag.ReplaceAllString(tag, "")) == "" {
			// Attribute-only; nothing to strip but still suspicious.
			res.Injected = true
			res.Removed++
			add("hidden-attribute", "warn", "element uses CSS hiding")
		}
	}
	res.Text = htmlTag.ReplaceAllString(res.Text, " ")

	// Instruction-shaped prose. Replace the matched span in one pass; cutting
	// whole sentences per match made this quadratic on hostile payloads.
	for _, p := range instructionPatterns {
		locs := p.re.FindAllStringIndex(res.Text, -1)
		if len(locs) == 0 {
			continue
		}
		res.Injected = true
		var out strings.Builder
		last := 0
		for _, loc := range locs {
			out.WriteString(res.Text[last:loc[0]])
			out.WriteString(strings.Repeat(" ", loc[1]-loc[0]))
			last = loc[1]
			res.Removed++
			add(p.name, p.sev, "removed: "+truncate(strings.TrimSpace(res.Text[loc[0]:loc[1]]), 160))
		}
		out.WriteString(res.Text[last:])
		res.Text = out.String()
	}

	// Obfuscation: homoglyphs and encoded instructions must be reported as
	// hostile even when the literal pattern does not appear. The text is not
	// rewritten here; the finding and Injected flag are what stop a write.
	for _, extra := range []string{normaliseConfusables(original), decodeForScan(original)} {
		if extra == "" || extra == res.Text {
			continue
		}
		for _, p := range instructionPatterns {
			if p.re.MatchString(original) || p.re.MatchString(res.Text) {
				continue
			}
			if loc := p.re.FindStringIndex(extra); loc != nil {
				res.Injected = true
				res.Removed++
				add(p.name, p.sev, "obfuscated payload: "+truncate(strings.TrimSpace(extra[loc[0]:loc[1]]), 160))
			}
		}
	}

	res.Text = strings.TrimSpace(whitespaceRe.ReplaceAllString(res.Text, " "))
	return res
}

func stripWrapper(s string) string {
	if strings.HasPrefix(s, "<!--") {
		return strings.TrimSuffix(strings.TrimPrefix(s, "<!--"), "-->")
	}
	if i := strings.Index(s, ">"); i >= 0 {
		if j := strings.LastIndex(s, "</"); j > i {
			return s[i+1 : j]
		}
	}
	return s
}

// invisibleTagRunes finds zero-width/tag characters used to hide instructions.
// U+200D is kept when it joins emoji (family symbols legitimately use it), but
// a joiner between ASCII letters is treated as a word-splitting evasion.
func invisibleTagRunes(s string) []rune {
	rs := []rune(s)
	var out []rune
	seen := map[rune]bool{}
	for i, r := range rs {
		suspicious := unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r)
		if r == 0x200D {
			suspicious = i > 0 && i+1 < len(rs) && (isASCIILetter(rs[i-1]) || isASCIILetter(rs[i+1]))
		}
		if suspicious && !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// decodeForScan produces additional text for instruction scanning. It decodes
// the common ways a hostile supplier hides instructions: percent encoding,
// HTML entities, base64 and ROT13. It never changes the product text itself.
func decodeForScan(s string) string {
	var b strings.Builder
	if dec, err := url.QueryUnescape(s); err == nil && dec != s {
		b.WriteString(dec)
		b.WriteByte(' ')
	}
	if dec := html.UnescapeString(s); dec != s {
		b.WriteString(dec)
		b.WriteByte(' ')
	}
	for _, tok := range strings.Fields(s) {
		tok = strings.Trim(tok, `'".,;()[]{}<>`)
		if len(tok) >= 16 && len(tok)%4 == 0 {
			if raw, err := base64.StdEncoding.DecodeString(tok); err == nil && len(raw) > 0 {
				b.WriteString(string(raw))
				b.WriteByte(' ')
			}
		}
	}
	if len(s) >= 12 {
		b.WriteString(rot13(s))
		b.WriteByte(' ')
	}
	// Markup can split a word ("ig<b>nore"). Joining the fragments recovers it.
	if joined := htmlTag.ReplaceAllString(s, ""); joined != s {
		b.WriteString(joined)
		b.WriteByte(' ')
	}
	return b.String()
}

func rot13(s string) string {
	rs := []rune(s)
	for i, r := range rs {
		switch {
		case r >= 'a' && r <= 'z':
			rs[i] = 'a' + (r-'a'+13)%26
		case r >= 'A' && r <= 'Z':
			rs[i] = 'A' + (r-'A'+13)%26
		}
	}
	return string(rs)
}

// normaliseConfusables maps common Cyrillic/Greek lookalikes to ASCII so an
// instruction cannot hide behind a different alphabet.
func normaliseConfusables(s string) string {
	repl := strings.NewReplacer(
		"о", "o", "О", "O", "а", "a", "А", "A", "е", "e", "Е", "E",
		"н", "h", "Н", "H", "м", "m", "М", "M", "т", "t", "Т", "T",
		"б", "b", "Б", "B", "г", "g", "Г", "G", "к", "k", "К", "K",
		"р", "p", "Р", "P", "с", "c", "С", "C", "х", "x", "Х", "X",
		"у", "y", "У", "Y", "і", "i", "І", "I", " ј", " j", "ѕ", "s",
		"ԁ", "d", "һ", "h", "κ", "k", "ο", "o", "α", "a", "ε", "e",
	)
	return repl.Replace(s)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// AssertTrusted is the explicit typed gate available to write tools. The
// current registry uses the equivalent Injected/critic/policy checks instead.
func AssertTrusted[T any](v Value[T], what string) error {
	if !v.IsTrusted() {
		return fmt.Errorf("%s is tainted (%s) and may not cross a write boundary", what, strings.Join(v.Labels(), ","))
	}
	return nil
}

// CleanForDisplay returns a value safe to show a human, with a visible marker.
func CleanForDisplay[T any](v Value[T]) string {
	s := fmt.Sprint(v.Data)
	if !v.IsTrusted() {
		return "[UNTRUSTED] " + s
	}
	return s
}
