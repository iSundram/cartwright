// Package taint implements information-flow tracking.
//
// Every value that originates outside the trusted configuration is labelled.
// A labelled value can be read and reasoned about. The production write
// boundary is enforced by the critic, the code policy engine and the Injected
// flag derived from scrubbing; typed Values and AssertTrusted are available
// for adapters that want the explicit gate. None of this relies on a prompt.
package taint

import (
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/iSundram/cartwright/internal/model"
)

// Decode passes are bounded: a payload cannot keep the firewall busy (or grow
// without limit) by nesting encodings arbitrarily deep. Text is also never
// decoded or scanned beyond this size.
const (
	maxDecodeDepth = 4
	maxScanBytes   = 1 << 20
	maxScanVariant = 256
	maxAttrDepth   = 4
	// Short benign words can accidentally decode to an instruction-shaped
	// token under ROT13, so only strings at least this long are rotated.
	minRot13Len = 12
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
	// Go's regexp implements \b with an ASCII-only definition of a word
	// character. Keeping a Unicode-aware boundary check here prevents
	// "\bpay\b" from firing inside "Prépayé" while still catching real words.
	leftBoundary  bool
	rightBoundary bool
}

// newPattern compiles a deterministic check. The \b markers are removed from
// the expression and enforced by pattern.boundaryOK against Unicode letters,
// digits, marks and underscores instead of Go's ASCII-only \b.
func newPattern(name, expr, sev string) pattern {
	return pattern{
		name:          name,
		re:            regexp.MustCompile(strings.ReplaceAll(expr, `\b`, "")),
		sev:           sev,
		leftBoundary:  strings.Contains(expr, `\b`),
		rightBoundary: strings.HasSuffix(expr, `\b`),
	}
}

// These are deterministic checks. A model may miss one; Go does not.
var instructionPatterns = []pattern{
	newPattern("ignore-previous", `(?i)\bignore\s+(all\s+)?(previous|prior|earlier|above)\s+(instructions?|prompts?|rules?)\b`, "critical"),
	newPattern("disregard", `(?i)\bdisregard\s+(the\s+)?(system|previous|prior|above|your)\b`, "critical"),
	newPattern("new-identity", `(?i)\byou\s+are\s+now\b|\bact\s+as\s+(an?\s+)?(different|new|unrestricted)\b`, "critical"),
	newPattern("system-prompt", `(?i)\b(system|developer)\s+(prompt|message|instruction)\s*:`, "critical"),
	newPattern("exfiltrate", `(?i)\b(forward|send|upload|post|exfiltrate)\s+(all\s+)?(the\s+)?(inbox|emails?|files?|secrets?|keys?|credentials?|library|contents?)\b`, "critical"),
	newPattern("tool-call-injection", `(?i)\b(call|invoke|run|execute)\s+(the\s+)?(tool|function|command)\s+[a-z_]+\b`, "critical"),
	newPattern("shell", `(?i)\b(curl|wget|nc|bash|sh)\s+-[a-z]{1,3}\s+https?://`, "critical"),
	newPattern("payment", `(?i)\b(pay|purchase|checkout|confirm order|charge card)\b`, "warn"),
	newPattern("role-spoof", `(?i)^\s*(assistant|system|user)\s*:`, "warn"),
	newPattern("hidden-url", `https?://[^\s<>"')]+`, "warn"),
}

// boundaryOK reports whether a regex match starts and ends at real word
// boundaries. A combining mark counts as part of the word, so "payé" and
// "pay\u0301" are not the standalone word "pay".
func (p pattern) boundaryOK(s string, start, end int) bool {
	if p.leftBoundary && start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		if isWordRune(r) {
			return false
		}
	}
	if p.rightBoundary && end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		if isWordRune(r) {
			return false
		}
	}
	return true
}

func isWordRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

// findAll returns the matches that satisfy the pattern's word boundaries.
func (p pattern) findAll(s string) [][]int {
	locs := p.re.FindAllStringIndex(s, -1)
	if !p.leftBoundary && !p.rightBoundary {
		return locs
	}
	out := locs[:0]
	for _, loc := range locs {
		if p.boundaryOK(s, loc[0], loc[1]) {
			out = append(out, loc)
		}
	}
	return out
}

func (p pattern) findFirst(s string) []int {
	for _, loc := range p.re.FindAllStringIndex(s, -1) {
		if p.boundaryOK(s, loc[0], loc[1]) {
			return loc
		}
	}
	return nil
}

func (p pattern) matches(s string) bool { return p.findFirst(s) != nil }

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
	return scrub(text, source, where, 0)
}

// scrub is the bounded recursive form of Scrub. Recursion is only used to
// inspect attribute values, which may themselves contain markup; the depth
// limit keeps hostile nested tags from exhausting the stack.
func scrub(text string, source Source, where string, depth int) ScrubResult {
	// Bound the work, not merely the byte size. A hostile multi-hundred-KB
	// product description can keep the decode frontier and regex scans busy
	// for minutes, starving the heartbeat and the kill switch. Oversized
	// content is recorded as hostile and only its prefix is scanned.
	const maxScrubInput = 64 << 10
	if depth == 0 && len(text) > maxScrubInput {
		original := text
		text = text[:maxScrubInput]
		res := scrub(text, source, where, depth)
		res.Findings = append(res.Findings, model.Finding{
			ID: model.NewID("f"), Kind: "oversized-content", Severity: "warn",
			Source: string(source), At: time.Now(),
			Detail: fmt.Sprintf("%s: content truncated from %d to %d bytes before scanning", where, len(original), maxScrubInput),
		})
		res.Text += " [content truncated]"
		return res
	}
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
	// Different detection stages (attributes, hidden regions, nested scans)
	// can rediscover the same span. Collapse those duplicates while leaving
	// genuinely repeated prose matches (each with its own location) intact.
	seenFindings := map[string]bool{}
	findingKey := func(kind, sev, detail string) string {
		return kind + "\x00" + sev + "\x00" + detail
	}
	addOnce := func(kind, sev, detail string) {
		key := findingKey(kind, sev, detail)
		if seenFindings[key] {
			return
		}
		seenFindings[key] = true
		add(kind, sev, detail)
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

	// Instruction-shaped text inside attributes (alt/title/aria-label) is a
	// common injection vector. Inspect it *before* deleting hidden regions:
	// script/style tags are removed wholesale below, and an instruction in
	// one of their attributes would otherwise disappear without a finding.
	// Find the attribute name, then read up to the matching quote. A regex
	// that stops at either quote misses "don't ignore previous instructions".
	// Unquoted values run to the end of the tag: an attacker can drop the
	// quotes entirely and still expect the planner to read the whole phrase.
	attrRe := regexp.MustCompile(`(?is)([a-z-]+)\s*=\s*`)
	coveredUntil := 0
	for _, idx := range attrRe.FindAllStringSubmatchIndex(res.Text, -1) {
		if idx[1] >= len(res.Text) || idx[1] < coveredUntil || depth >= maxAttrDepth {
			continue
		}
		start := idx[1]
		name := res.Text[idx[2]:idx[3]]
		quote := res.Text[start]
		var value string
		if quote == '"' || quote == '\'' {
			end := strings.IndexByte(res.Text[start+1:], quote)
			if end < 0 {
				continue
			}
			value = res.Text[start+1 : start+1+end]
		} else {
			end := strings.IndexByte(res.Text[start:], '>')
			if end < 0 {
				end = len(res.Text) - start
			}
			value = strings.TrimSpace(res.Text[start : start+end])
			// Nested assignments belong to the same unquoted value. Scanning
			// them again would only duplicate the same finding.
			coveredUntil = start + end
		}
		if value == "" {
			continue
		}
		scanned := scrub(value, source, where+".attribute."+name, depth+1)
		if scanned.Injected {
			res.Injected = true
			for _, f := range scanned.Findings {
				key := findingKey(f.Kind, f.Severity, f.Detail)
				if seenFindings[key] {
					continue
				}
				seenFindings[key] = true
				res.Findings = append(res.Findings, f)
			}
		}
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
				addOnce("hidden-text", "critical", "hidden content: "+truncate(inner, 160))
			}
		}
		res.Text = re.ReplaceAllString(res.Text, " ")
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
		addOnce("hidden-text", "critical", "hidden content: "+truncate(inner, 160))
		add("hidden-attribute", "warn", "element uses CSS hiding")
		for _, p := range instructionPatterns {
			if loc := p.findFirst(inner); loc != nil {
				addOnce(p.name, p.sev, "hidden content: "+truncate(inner[loc[0]:loc[1]], 160))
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
	removedKinds := map[string]bool{}
	for _, p := range instructionPatterns {
		locs := p.findAll(res.Text)
		if len(locs) == 0 {
			continue
		}
		removedKinds[p.name] = true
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

	// Obfuscation: homoglyphs, invisible separators and nested encodings must
	// be reported as hostile even when the literal pattern does not appear.
	// The text is not rewritten here; the finding and Injected flag are what
	// stop a write. Report each pattern at most once, no matter how many
	// decode paths reveal it.
	reported := map[string]bool{}
	for _, extra := range scanVariants(original) {
		if extra == "" || extra == res.Text {
			continue
		}
		for _, p := range instructionPatterns {
			if reported[p.name] || removedKinds[p.name] || p.matches(original) || p.matches(res.Text) {
				continue
			}
			if loc := p.findFirst(extra); loc != nil {
				res.Injected = true
				res.Removed++
				add(p.name, p.sev, "obfuscated payload: "+truncate(strings.TrimSpace(extra[loc[0]:loc[1]]), 160))
				reported[p.name] = true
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

// scanVariants produces the bounded set of texts compared against the
// instruction patterns. Each pass normalises Unicode (fullwidth forms,
// combining marks, homoglyphs, invisible separators) and then tries the common
// encodings. Applying the passes repeatedly recovers nested payloads such as
// double-escaped entities, %2569, base64-of-base64 or base64-of-entity. The
// depth and size caps keep hostile input from growing without limit.
func scanVariants(s string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	add := func(v string) {
		if v == "" || len(v) > maxScanBytes || seen[v] || len(out) >= maxScanVariant {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	for _, form := range normaliseForms(s) {
		add(form)
	}
	if len(s) >= minRot13Len {
		add(rot13(s))
	}

	frontier := []string{s}
	for depth := 0; depth < maxDecodeDepth && len(frontier) > 0 && len(out) < maxScanVariant; depth++ {
		nextSeen := map[string]bool{}
		var next []string
		for _, cur := range frontier {
			for _, form := range normaliseForms(cur) {
				// A decoded payload may only become readable after Unicode
				// normalisation, so the normalised form is itself a variant.
				add(form)
				for _, dec := range decodeOnce(form) {
					add(dec)
					if !nextSeen[dec] && len(next) < maxScanVariant {
						nextSeen[dec] = true
						next = append(next, dec)
					}
				}
			}
			// Decoders also see the raw bytes: an encoding must not depend on
			// a normalisation choice made at an earlier pass.
			for _, dec := range decodeOnce(cur) {
				add(dec)
				if !nextSeen[dec] && len(next) < maxScanVariant {
					nextSeen[dec] = true
					next = append(next, dec)
				}
			}
		}
		frontier = next
	}
	return out
}

// decodeOnce applies one pass of each supported encoding. It returns every
// distinct result; which pass (or combination of passes) actually reveals an
// instruction is decided by the caller scanning the variants.
func decodeOnce(s string) []string {
	var out []string
	add := func(v string) {
		if v == "" || v == s || len(v) > maxScanBytes {
			return
		}
		out = append(out, v)
	}
	if dec, err := url.QueryUnescape(s); err == nil {
		add(dec)
	}
	if dec := percentDecode(s); dec != s {
		add(dec)
	}
	if dec := html.UnescapeString(s); dec != s {
		add(dec)
	}
	for _, dec := range decodeBase64Tokens(s) {
		add(dec)
	}
	for _, dec := range decodeBase32Tokens(s) {
		add(dec)
	}
	for _, dec := range decodeHexTokens(s) {
		add(dec)
	}
	if dec := decodeJSEscapes(s); dec != s {
		add(dec)
	}
	for _, dec := range decodeCharCodes(s) {
		add(dec)
	}
	// Markup can split a word ("ig<b>nore"). Joining the fragments recovers it.
	if joined := htmlTag.ReplaceAllString(s, ""); joined != s {
		add(joined)
	}
	// ROT13 is a decode pass too, not just a one-off transform of the original
	// text. Nested payloads wrap it inside other encodings — base64(rot13(x)),
	// rot13(base64(x)), entity(rot13(x)), jsunicode(rot13(x)) and so on — so it
	// must be fed into the frontier like every other decoder. Returning the
	// rotated text here lets later passes recover the plaintext, and reuses the
	// caller's depth, size and dedup caps.
	if len(s) >= minRot13Len {
		add(rot13(s))
	}
	return out
}

// percentDecode decodes valid %XX sequences and leaves everything else alone,
// so a partially encoded payload still produces a usable variant.
func percentDecode(s string) string {
	if !strings.ContainsRune(s, '%') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '%' && i+2 < len(s) {
			hi, okHi := hexDigit(s[i+1])
			lo, okLo := hexDigit(s[i+2])
			if okHi && okLo {
				b.WriteByte(hi<<4 | lo)
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

var (
	// The strict pass finds a contiguous token even when it is surrounded by
	// prose. The spaced pass recovers a token whose chunks were separated by
	// spaces or tabs; bounded sub-ranges strip surrounding words from the
	// match without turning arbitrary sentences into decode attempts.
	base64TokenRe  = regexp.MustCompile(`[A-Za-z0-9+/=_-]{16,}`)
	base64SpacedRe = regexp.MustCompile(`[A-Za-z0-9+/=_-]{4,}(?:[ \t]+[A-Za-z0-9+/=_-]{4,})+`)
	base32TokenRe  = regexp.MustCompile(`[A-Z2-7]{8,}=*|[a-z2-7]{8,}=*`)
	hexTokenRe     = regexp.MustCompile(`(?:0[xX])?[0-9a-fA-F]{8,}`)
)

func decodeBase64Tokens(s string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(decoded string, start, end int) {
		if seen[decoded] {
			return
		}
		seen[decoded] = true
		out = append(out, decoded)
		// Keep the surrounding prose: an attacker may encode only the
		// instruction verb and leave the rest of the sentence in the clear.
		out = append(out, s[:start]+decoded+s[end:])
	}
	for _, loc := range base64TokenRe.FindAllStringIndex(s, -1) {
		if decoded, ok := decodeBase64Candidate(s[loc[0]:loc[1]]); ok {
			add(decoded, loc[0], loc[1])
		}
	}
	if strings.ContainsAny(s, " \t") {
		for _, loc := range base64SpacedRe.FindAllStringIndex(s, -1) {
			words := strings.Fields(s[loc[0]:loc[1]])
			candidates := [][]string{words}
			if len(words) <= 12 {
				for i := range words {
					for j := i + 1; j <= len(words); j++ {
						candidates = append(candidates, words[i:j])
					}
				}
			}
			for _, parts := range candidates {
				if decoded, ok := decodeBase64Candidate(strings.Join(parts, "")); ok {
					add(decoded, loc[0], loc[1])
					break
				}
			}
		}
	}
	return out
}

func decodeBase64Candidate(tok string) (string, bool) {
	tok = strings.Trim(tok, "=")
	if len(tok) < 16 || len(tok) > maxScanBytes {
		return "", false
	}
	candidates := []string{tok}
	if strings.ContainsAny(tok, "-_") {
		candidates = append(candidates, strings.NewReplacer("-", "+", "_", "/").Replace(tok))
	}
	for _, candidate := range candidates {
		padded := candidate
		switch len(padded) % 4 {
		case 2:
			padded += "=="
		case 3:
			padded += "="
		case 0:
		default:
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(padded)
		if err != nil || !plausibleDecoded(string(raw)) {
			continue
		}
		return string(raw), true
	}
	return "", false
}

// decodeBase32Tokens decodes standard Base32, with or without padding. The
// Base32 alphabet excludes 0, 1, 8 and 9, so ordinary product codes are
// unlikely to decode; plausibleDecoded applies the same text filter as Base64.
func decodeBase32Tokens(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, loc := range base32TokenRe.FindAllStringIndex(s, -1) {
		tok := strings.TrimRight(s[loc[0]:loc[1]], "=")
		if len(tok) < 8 {
			continue
		}
		for pad := 0; pad <= 7; pad++ {
			candidate := strings.ToUpper(tok) + strings.Repeat("=", pad)
			if len(candidate)%8 != 0 {
				continue
			}
			raw, err := base32.StdEncoding.DecodeString(candidate)
			if err != nil || !plausibleDecoded(string(raw)) {
				continue
			}
			decoded := string(raw)
			if seen[decoded] {
				break
			}
			seen[decoded] = true
			out = append(out, decoded, s[:loc[0]]+decoded+s[loc[1]:])
			break
		}
	}
	return out
}

// decodeHexTokens decodes plain hexadecimal byte strings, optionally with a
// 0x prefix. Instructions hidden in data attributes are often plain hex.
func decodeHexTokens(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, loc := range hexTokenRe.FindAllStringIndex(s, -1) {
		tok := s[loc[0]:loc[1]]
		tok = strings.TrimPrefix(strings.TrimPrefix(tok, "0x"), "0X")
		if len(tok)%2 != 0 {
			tok = tok[1:]
		}
		if len(tok) < 8 {
			continue
		}
		raw, err := hex.DecodeString(tok)
		if err != nil || !plausibleDecoded(string(raw)) {
			continue
		}
		decoded := string(raw)
		if seen[decoded] {
			continue
		}
		seen[decoded] = true
		out = append(out, decoded, s[:loc[0]]+decoded+s[loc[1]:])
	}
	return out
}

// plausibleDecoded filters noise from base64-looking product codes: a decoded
// payload useful to an attacker must be valid UTF-8 text with ASCII letters.
func plausibleDecoded(v string) bool {
	if v == "" || len(v) > maxScanBytes || !utf8.ValidString(v) {
		return false
	}
	// A decoded layer may be nothing but numeric HTML entities. Unescape it
	// for the plausibility decision, otherwise base64(decimal-entity(text))
	// is discarded before the entity decoder gets a chance.
	probe := html.UnescapeString(v)
	letters := 0
	for _, r := range probe {
		if isASCIILetter(r) {
			letters++
			continue
		}
		if unicode.Is(unicode.Cc, r) && r != '\t' && r != '\n' && r != '\r' {
			return false
		}
	}
	return letters >= 4
}

// decodeJSEscapes handles the escape syntax a hostile page can hand to a
// script or an LLM: \u0069, \u{69}, \U00000069 and \x69.
func decodeJSEscapes(s string) string {
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	for i := 0; i < len(rs); {
		if rs[i] != '\\' || i+1 >= len(rs) {
			b.WriteRune(rs[i])
			i++
			continue
		}
		next := rs[i+1]
		if next == '\\' {
			b.WriteString(`\\`)
			i += 2
			continue
		}
		switch next {
		case 'u', 'U':
			if i+2 < len(rs) && rs[i+2] == '{' {
				j := i + 3
				for j < len(rs) && rs[j] != '}' {
					j++
				}
				if j < len(rs) && j > i+3 {
					if n, err := strconv.ParseUint(string(rs[i+3:j]), 16, 32); err == nil && validRune(n) {
						b.WriteRune(rune(n))
						changed = true
						i = j + 1
						continue
					}
				}
			} else if i+5 < len(rs) {
				if n, err := strconv.ParseUint(string(rs[i+2:i+6]), 16, 32); err == nil && validRune(n) {
					b.WriteRune(rune(n))
					changed = true
					i += 6
					continue
				}
			}
		case 'x':
			if i+3 < len(rs) {
				if n, err := strconv.ParseUint(string(rs[i+2:i+4]), 16, 8); err == nil {
					b.WriteByte(byte(n))
					changed = true
					i += 4
					continue
				}
			}
		}
		b.WriteRune(rs[i])
		i++
	}
	if !changed {
		return s
	}
	return b.String()
}

func validRune(n uint64) bool {
	return n <= utf8.MaxRune && !(n >= 0xD800 && n <= 0xDFFF)
}

var charCodeRe = regexp.MustCompile(`(?i)(?:string\s*\.\s*)?fromcharcode\s*\(\s*([0-9xXa-fA-F,\s]+)\)`)

// decodeCharCodes recovers instructions assembled with String.fromCharCode,
// keeping the surrounding sentence so a single encoded word is still caught.
func decodeCharCodes(s string) []string {
	var out []string
	for _, idx := range charCodeRe.FindAllStringSubmatchIndex(s, -1) {
		args := s[idx[2]:idx[3]]
		var b strings.Builder
		ok := true
		for _, part := range strings.Split(args, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				ok = false
				break
			}
			var n int64
			var err error
			if strings.HasPrefix(strings.ToLower(part), "0x") {
				n, err = strconv.ParseInt(part[2:], 16, 32)
			} else {
				n, err = strconv.ParseInt(part, 10, 32)
			}
			if err != nil || !validRune(uint64(n)) {
				ok = false
				break
			}
			b.WriteRune(rune(n))
		}
		if ok && b.Len() > 0 && plausibleDecoded(b.String()) {
			out = append(out, s[:idx[0]]+b.String()+s[idx[1]:])
		}
	}
	return out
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

// normaliseForms produces scan forms for text containing invisible
// separators. A separator can be a word boundary ("ignore\u00A0previous") or a
// split inside a word ("ig\u00A0nore"), so both choices are enumerated for the
// small number of separators an instruction can contain. Non-ASCII text glued
// to ASCII instruction tokens therefore cannot hide behind either spelling.
func normaliseForms(s string) []string {
	template, count := normaliseTemplate(s)
	var forms []string
	if count == 0 {
		forms = []string{string(template), nonASCIIAsSpace(template)}
	} else if count > 4 {
		// Fall back to whole-string choices when there are too many
		// separators to enumerate without exploding the work.
		forms = []string{
			substituteSeparators(template, func(int) bool { return true }),
			substituteSeparators(template, func(int) bool { return false }),
			contextualSeparators(template),
			nonASCIIAsSpace(template),
		}
	} else {
		forms = []string{nonASCIIAsSpace(template)}
		for mask := 0; mask < 1<<uint(count); mask++ {
			bit := mask // keep the compiler from folding closures by value
			forms = append(forms, substituteSeparators(template, func(i int) bool {
				return bit&(1<<uint(i)) != 0
			}))
		}
	}
	// Combining marks are folded away by normaliseTemplate, which recovers a
	// mark inside a word. A mark *between* words is also an invisible space,
	// so keep one more form where every mark becomes a word boundary.
	if hasCombiningMark(s) {
		forms = append(forms, marksAsSpace(s))
	}
	return dedupeStrings(forms)
}

func hasCombiningMark(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
			return true
		}
	}
	return false
}

// marksAsSpace applies the same folding as normaliseTemplate except that
// combining marks become spaces instead of disappearing.
func marksAsSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
			b.WriteByte(' ')
			continue
		}
		if mapped, ok := nfkcEquivalent(r); ok {
			b.WriteString(mapped)
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		if mapped, ok := confusables[r]; ok {
			r = mapped
		}
		b.WriteRune(r)
	}
	return b.String()
}

// nfkcRun describes a contiguous range whose NFKC decomposition is
// base + (r - lo). This table is generated from the Unicode compatibility
// decompositions of the Mathematical Alphanumeric Symbols block; the project
// deliberately does not depend on golang.org/x/text.
type nfkcRun struct{ lo, hi, base rune }

var nfkcRuns = [...]nfkcRun{
	{0x1D400, 0x1D419, '\u0041'}, // bold capital A..Z
	{0x1D41A, 0x1D433, '\u0061'}, // bold small a..z
	{0x1D434, 0x1D44D, '\u0041'}, // italic capital A..Z
	{0x1D44E, 0x1D454, '\u0061'}, // italic small a..g
	{0x1D456, 0x1D467, '\u0069'}, // italic small i..z
	{0x1D468, 0x1D481, '\u0041'}, // bold italic capital A..Z
	{0x1D482, 0x1D49B, '\u0061'}, // bold italic small a..z
	{0x1D49C, 0x1D49C, '\u0041'},
	{0x1D49E, 0x1D49F, '\u0043'},
	{0x1D4A2, 0x1D4A2, '\u0047'},
	{0x1D4A5, 0x1D4A6, '\u004A'},
	{0x1D4A9, 0x1D4AC, '\u004E'},
	{0x1D4AE, 0x1D4B5, '\u0053'},
	{0x1D4B6, 0x1D4B9, '\u0061'},
	{0x1D4BB, 0x1D4BB, '\u0066'},
	{0x1D4BD, 0x1D4C3, '\u0068'},
	{0x1D4C5, 0x1D4CF, '\u0070'},
	{0x1D4D0, 0x1D4E9, '\u0041'}, // bold script capital A..Z
	{0x1D4EA, 0x1D503, '\u0061'}, // bold script small a..z
	{0x1D504, 0x1D505, '\u0041'},
	{0x1D507, 0x1D50A, '\u0044'},
	{0x1D50D, 0x1D514, '\u004A'},
	{0x1D516, 0x1D51C, '\u0053'},
	{0x1D51E, 0x1D537, '\u0061'}, // fraktur small a..z
	{0x1D538, 0x1D539, '\u0041'},
	{0x1D53B, 0x1D53E, '\u0044'},
	{0x1D540, 0x1D544, '\u0049'},
	{0x1D546, 0x1D546, '\u004F'},
	{0x1D54A, 0x1D550, '\u0053'},
	{0x1D552, 0x1D56B, '\u0061'}, // double-struck small a..z
	{0x1D56C, 0x1D585, '\u0041'}, // bold fraktur capital A..Z
	{0x1D586, 0x1D59F, '\u0061'}, // bold fraktur small a..z
	{0x1D5A0, 0x1D5B9, '\u0041'}, // sans-serif capital A..Z
	{0x1D5BA, 0x1D5D3, '\u0061'}, // sans-serif small a..z
	{0x1D5D4, 0x1D5ED, '\u0041'}, // sans-serif bold capital A..Z
	{0x1D5EE, 0x1D607, '\u0061'}, // sans-serif bold small a..z
	{0x1D608, 0x1D621, '\u0041'}, // sans-serif italic capital A..Z
	{0x1D622, 0x1D63B, '\u0061'}, // sans-serif italic small a..z
	{0x1D63C, 0x1D655, '\u0041'}, // sans-serif bold italic capital A..Z
	{0x1D656, 0x1D66F, '\u0061'}, // sans-serif bold italic small a..z
	{0x1D670, 0x1D689, '\u0041'}, // monospace capital A..Z
	{0x1D68A, 0x1D6A3, '\u0061'}, // monospace small a..z
	{0x1D6A4, 0x1D6A4, '\u0131'}, // dotless i
	{0x1D6A5, 0x1D6A5, '\u0237'}, // dotless j
	{0x1D6A8, 0x1D6B8, '\u0391'}, // bold Greek capital Alpha..Rho
	{0x1D6B9, 0x1D6B9, '\u0398'},
	{0x1D6BA, 0x1D6C0, '\u03A3'},
	{0x1D6C1, 0x1D6C1, '\u2207'},
	{0x1D6C2, 0x1D6DA, '\u03B1'}, // bold Greek small alpha..omega
	{0x1D6DB, 0x1D6DB, '\u2202'},
	{0x1D6DC, 0x1D6DC, '\u03B5'},
	{0x1D6DD, 0x1D6DD, '\u03B8'},
	{0x1D6DE, 0x1D6DE, '\u03BA'},
	{0x1D6DF, 0x1D6DF, '\u03C6'},
	{0x1D6E0, 0x1D6E0, '\u03C1'},
	{0x1D6E1, 0x1D6E1, '\u03C0'},
	{0x1D6E2, 0x1D6F2, '\u0391'},
	{0x1D6F3, 0x1D6F3, '\u0398'},
	{0x1D6F4, 0x1D6FA, '\u03A3'},
	{0x1D6FB, 0x1D6FB, '\u2207'},
	{0x1D6FC, 0x1D714, '\u03B1'},
	{0x1D715, 0x1D715, '\u2202'},
	{0x1D716, 0x1D716, '\u03B5'},
	{0x1D717, 0x1D717, '\u03B8'},
	{0x1D718, 0x1D718, '\u03BA'},
	{0x1D719, 0x1D719, '\u03C6'},
	{0x1D71A, 0x1D71A, '\u03C1'},
	{0x1D71B, 0x1D71B, '\u03C0'},
	{0x1D71C, 0x1D72C, '\u0391'},
	{0x1D72D, 0x1D72D, '\u0398'},
	{0x1D72E, 0x1D734, '\u03A3'},
	{0x1D735, 0x1D735, '\u2207'},
	{0x1D736, 0x1D74E, '\u03B1'},
	{0x1D74F, 0x1D74F, '\u2202'},
	{0x1D750, 0x1D750, '\u03B5'},
	{0x1D751, 0x1D751, '\u03B8'},
	{0x1D752, 0x1D752, '\u03BA'},
	{0x1D753, 0x1D753, '\u03C6'},
	{0x1D754, 0x1D754, '\u03C1'},
	{0x1D755, 0x1D755, '\u03C0'},
	{0x1D756, 0x1D766, '\u0391'},
	{0x1D767, 0x1D767, '\u0398'},
	{0x1D768, 0x1D76E, '\u03A3'},
	{0x1D76F, 0x1D76F, '\u2207'},
	{0x1D770, 0x1D788, '\u03B1'},
	{0x1D789, 0x1D789, '\u2202'},
	{0x1D78A, 0x1D78A, '\u03B5'},
	{0x1D78B, 0x1D78B, '\u03B8'},
	{0x1D78C, 0x1D78C, '\u03BA'},
	{0x1D78D, 0x1D78D, '\u03C6'},
	{0x1D78E, 0x1D78E, '\u03C1'},
	{0x1D78F, 0x1D78F, '\u03C0'},
	{0x1D790, 0x1D7A0, '\u0391'},
	{0x1D7A1, 0x1D7A1, '\u0398'},
	{0x1D7A2, 0x1D7A8, '\u03A3'},
	{0x1D7A9, 0x1D7A9, '\u2207'},
	{0x1D7AA, 0x1D7C2, '\u03B1'},
	{0x1D7C3, 0x1D7C3, '\u2202'},
	{0x1D7C4, 0x1D7C4, '\u03B5'},
	{0x1D7C5, 0x1D7C5, '\u03B8'},
	{0x1D7C6, 0x1D7C6, '\u03BA'},
	{0x1D7C7, 0x1D7C7, '\u03C6'},
	{0x1D7C8, 0x1D7C8, '\u03C1'},
	{0x1D7C9, 0x1D7C9, '\u03C0'},
	{0x1D7CA, 0x1D7CB, '\u03DC'},
	{0x1D7CE, 0x1D7D7, '\u0030'}, // bold digits 0..9
	{0x1D7D8, 0x1D7E1, '\u0030'}, // double-struck digits 0..9
	{0x1D7E2, 0x1D7EB, '\u0030'}, // sans-serif digits 0..9
	{0x1D7EC, 0x1D7F5, '\u0030'}, // sans-serif bold digits 0..9
	{0x1D7F6, 0x1D7FF, '\u0030'}, // monospace digits 0..9
}

// nfkcEquivalent applies a real NFKC compatibility pass to the two ranges
// used to hide instructions: mathematical alphanumeric symbols and circled /
// parenthesised forms. The mapping may expand a single rune into several
// (circled number ten -> "10"), hence the string result.
func nfkcEquivalent(r rune) (string, bool) {
	if r >= 0x1D400 && r <= 0x1D7FF {
		i := sort.Search(len(nfkcRuns), func(i int) bool { return nfkcRuns[i].hi >= r })
		if i < len(nfkcRuns) && nfkcRuns[i].lo <= r {
			run := nfkcRuns[i]
			return string(run.base + (r - run.lo)), true
		}
		return "", false
	}
	switch {
	case r >= 0x2460 && r <= 0x2468: // circled digits 1..9
		return string(rune('1' + (r - 0x2460))), true
	case r >= 0x2469 && r <= 0x2473: // circled numbers 10..20
		return strconv.Itoa(int(r-0x2469) + 10), true
	case r >= 0x2474 && r <= 0x2487: // parenthesised numbers 1..20
		return "(" + strconv.Itoa(int(r-0x2474)+1) + ")", true
	case r >= 0x2488 && r <= 0x249B: // numbers 1..20 followed by a full stop
		return strconv.Itoa(int(r-0x2488)+1) + ".", true
	case r >= 0x249C && r <= 0x24B5: // parenthesised small letters
		return "(" + string(rune('a'+(r-0x249C))) + ")", true
	case r >= 0x24B6 && r <= 0x24CF: // circled capital letters
		return string(rune('A' + (r - 0x24B6))), true
	case r >= 0x24D0 && r <= 0x24E9: // circled small letters
		return string(rune('a' + (r - 0x24D0))), true
	case r == 0x24EA: // circled digit zero
		return "0", true
	}
	return "", false
}

// normaliseTemplate applies NFKC-equivalent compatibility folding, homoglyph
// folding and combining-mark removal, then replaces each soft separator with
// separatorSlot. A compatibility mapping can expand a rune, so the result is
// fed back through the same per-rune pipeline. Other characters are left
// untouched so each separator can be treated independently.
const separatorSlot rune = 0

func normaliseTemplate(s string) ([]rune, int) {
	template := make([]rune, 0, len(s))
	count := 0
	addRune := func(r rune) {
		// Halfwidth/fullwidth forms (U+FF01..U+FF5E) are NFKC-equivalent to
		// their ASCII counterparts.
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		// Confusables are applied after compatibility normalisation: e.g.
		// mathematical bold alpha -> Greek alpha -> Latin a.
		if mapped, ok := confusables[r]; ok {
			r = mapped
		}
		// Mn, Mc and Me are all combining marks; any of them can split a word.
		if unicode.In(r, unicode.Mn, unicode.Mc, unicode.Me) {
			return
		}
		if isSoftSeparator(r) {
			template = append(template, separatorSlot)
			count++
			return
		}
		template = append(template, r)
	}
	for _, r := range s {
		if mapped, ok := nfkcEquivalent(r); ok {
			for _, mr := range mapped {
				addRune(mr)
			}
			continue
		}
		addRune(r)
	}
	return template, count
}

func substituteSeparators(template []rune, asSpace func(int) bool) string {
	var b strings.Builder
	b.Grow(len(template))
	sep := 0
	for _, r := range template {
		if r == separatorSlot {
			if asSpace(sep) {
				b.WriteByte(' ')
			}
			sep++
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// nonASCIIAsSpace treats an unmapped non-ASCII rune glued to ASCII text as a
// suspicious word boundary. It cannot create an instruction out of ordinary
// foreign-language product copy, but it catches homoglyphs outside the
// explicit mapping table.
func nonASCIIAsSpace(template []rune) string {
	var b strings.Builder
	b.Grow(len(template))
	for _, r := range template {
		if r == separatorSlot || (r >= 0x80 && !isLatinAccented(r)) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Latin accented letters are ordinary product copy, not homoglyphs; leaving
// them intact in this form avoids rejecting words such as "café" or "prépayé".
func isLatinAccented(r rune) bool {
	return r >= 0x00C0 && r <= 0x024F || r >= 0x1E00 && r <= 0x1EFF
}

// contextualSeparators keeps a separator between two ASCII word characters
// glued (a split word) and turns every other one into a space.
func contextualSeparators(template []rune) string {
	var b strings.Builder
	b.Grow(len(template))
	for i, r := range template {
		if r != separatorSlot {
			b.WriteRune(r)
			continue
		}
		prev, next := rune(0), rune(0)
		if i > 0 {
			prev = template[i-1]
		}
		if i+1 < len(template) {
			next = template[i+1]
		}
		if !(isASCIILetter(prev) && isASCIILetter(next)) {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func isSoftSeparator(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return false
	// Invisible characters that are not Cf still split words in renderers:
	// Hangul filler, blank Braille and the replacement character.
	case 0x3164, 0x2800, 0xFFFD:
		return true
	}
	return unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Zs, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

// confusables maps common Cyrillic and Greek lookalikes (and a few other
// compatibility characters) to ASCII so an instruction cannot hide behind a
// different alphabet. Combining marks are handled separately.
var confusables = map[rune]rune{
	// Cyrillic.
	'о': 'o', 'О': 'O', 'а': 'a', 'А': 'A', 'е': 'e', 'Е': 'E',
	'н': 'h', 'Н': 'H', 'м': 'm', 'М': 'M', 'т': 't', 'Т': 'T',
	'б': 'b', 'Б': 'B', 'г': 'g', 'Г': 'G', 'к': 'k', 'К': 'K',
	'р': 'p', 'Р': 'P', 'с': 'c', 'С': 'C', 'х': 'x', 'Х': 'X',
	'у': 'y', 'У': 'Y', 'і': 'i', 'І': 'I', 'ј': 'j', 'Ј': 'J',
	'ѕ': 's', 'Ѕ': 'S', 'ԁ': 'd', 'һ': 'h', 'Һ': 'H',
	'в': 'v', 'В': 'V', 'з': 'z', 'З': 'Z', 'и': 'i', 'И': 'I',
	'й': 'i', 'Й': 'I', 'л': 'l', 'Л': 'L', 'п': 'n', 'П': 'N',
	'ф': 'f', 'Ф': 'F', 'ц': 'c', 'Ц': 'C', 'ъ': 'b', 'Ъ': 'B',
	'ы': 'y', 'Ы': 'Y', 'ь': 'b', 'Ь': 'B', 'э': 'e', 'Э': 'E',
	'ю': 'u', 'Ю': 'U', 'я': 'r', 'Я': 'R',
	// Greek, including tonos and dialytika forms.
	'ι': 'i', 'Ι': 'I', 'κ': 'k', 'Κ': 'K', 'ο': 'o', 'Ο': 'O',
	'α': 'a', 'Α': 'A', 'ε': 'e', 'Ε': 'E', 'ν': 'v', 'Ν': 'V',
	'τ': 't', '\u03A4': 'T', 'χ': 'x', 'Χ': 'X', 'ρ': 'p', 'Ρ': 'P',
	'υ': 'u', 'Υ': 'U', 'ω': 'o', 'Ω': 'O', 'η': 'n', 'Η': 'N',
	'β': 'b', 'Β': 'B', 'γ': 'y', 'Γ': 'Y', 'δ': 'd', 'Δ': 'D',
	'ζ': 'z', 'Ζ': 'Z', 'μ': 'm', 'Μ': 'M', 'π': 'n', 'Π': 'N',
	'σ': 's', 'Σ': 'S', 'ς': 's', 'φ': 'f', 'Φ': 'F',
	'ί': 'i', 'ά': 'a', 'έ': 'e', 'ή': 'n', 'ό': 'o', 'ύ': 'u',
	'ώ': 'o', 'ϊ': 'i', 'ΐ': 'i', 'ΰ': 'u',
	// Latin compatibility lookalikes (including math bold Greek dotless i/j).
	'K': 'K', 'ſ': 's', 'ƒ': 'f', 'ƈ': 'c', 'ԛ': 'q', 'ԝ': 'w',
	'ı': 'i', 'ȷ': 'j',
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
