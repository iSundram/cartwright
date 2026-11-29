package capability

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var testSecret = []byte("cartwright-test-secret-0123456789")

// ---------------------------------------------------------------------------
// Issue
// ---------------------------------------------------------------------------

func TestIssuePopulatesScopeExactly(t *testing.T) {
	before := time.Now()
	tok := Issue(testSecret, "scout", []string{"navigate", "cart_add"}, []string{"local"}, time.Hour)
	after := time.Now()

	if tok.Scope.Agent != "scout" {
		t.Fatalf("agent: %q", tok.Scope.Agent)
	}
	if !reflectStringSliceEqual(tok.Scope.Tools, []string{"cart_add", "navigate"}) {
		t.Fatalf("tools must be sorted: %v", tok.Scope.Tools)
	}
	if !reflectStringSliceEqual(tok.Scope.Domains, []string{"local"}) {
		t.Fatalf("domains: %v", tok.Scope.Domains)
	}
	if tok.Scope.Expires < before.Add(time.Hour).UnixNano() || tok.Scope.Expires > after.Add(time.Hour).UnixNano() {
		t.Fatalf("expiry %d outside [%d,%d]", tok.Scope.Expires, before.Add(time.Hour).UnixNano(), after.Add(time.Hour).UnixNano())
	}
	if len(tok.Scope.Nonce) != 24 {
		t.Fatalf("nonce must be 12 random bytes hex-encoded, got %q", tok.Scope.Nonce)
	}
	if _, err := hex.DecodeString(tok.Scope.Nonce); err != nil {
		t.Fatalf("nonce is not hex: %v", err)
	}
	if len(tok.Sig) != sha256.Size*2 {
		t.Fatalf("signature must be hex sha256, got %q", tok.Sig)
	}
	if _, err := hex.DecodeString(tok.Sig); err != nil {
		t.Fatalf("signature is not hex: %v", err)
	}
}

func reflectStringSliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestIssueMutatesCallerSlicesBySorting(t *testing.T) {
	tools := []string{"search", "cart_add", "navigate"}
	domains := []string{"z.example", ".example.com", "local"}
	_ = Issue(testSecret, "scout", tools, domains, time.Minute)
	if !reflectStringSliceEqual(tools, []string{"cart_add", "navigate", "search"}) {
		t.Fatalf("Issue did not sort the caller's tools slice: %v", tools)
	}
	if !reflectStringSliceEqual(domains, []string{".example.com", "local", "z.example"}) {
		t.Fatalf("Issue did not sort the caller's domains slice: %v", domains)
	}
}

func TestIssueNonceAndSignatureAreUnique(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 64; i++ {
		tok := Issue(testSecret, "scout", []string{"navigate"}, []string{"local"}, time.Hour)
		if seen[tok.Scope.Nonce] {
			t.Fatalf("duplicate nonce %q", tok.Scope.Nonce)
		}
		seen[tok.Scope.Nonce] = true
	}
}

func TestIssueUsesSuppliedSecret(t *testing.T) {
	a := Issue([]byte("secret-a"), "scout", []string{"navigate"}, nil, time.Hour)
	b := Issue([]byte("secret-b"), "scout", []string{"navigate"}, nil, time.Hour)
	if a.Sig == b.Sig {
		t.Fatal("different secrets produced identical signatures")
	}
	if err := Verify([]byte("secret-a"), a); err != nil {
		t.Fatalf("own token rejected: %v", err)
	}
	if err := Verify([]byte("secret-b"), a); err == nil {
		t.Fatal("token accepted under a different secret")
	}
}

// ---------------------------------------------------------------------------
// Verify / forgery
// ---------------------------------------------------------------------------

func TestVerifyAcceptsFreshToken(t *testing.T) {
	tok := Issue(testSecret, "buyer", []string{"cart_add"}, []string{"local"}, time.Hour)
	if err := Verify(testSecret, tok); err != nil {
		t.Fatalf("fresh token rejected: %v", err)
	}
}

func TestVerifyRejectsWrongSecret(t *testing.T) {
	tok := Issue(testSecret, "scout", []string{"navigate"}, []string{"local"}, time.Hour)
	err := Verify([]byte("other-secret"), tok)
	if err == nil || !strings.Contains(err.Error(), "invalid capability signature") {
		t.Fatalf("wrong secret must be rejected: %v", err)
	}
}

func TestVerifyRejectsScopeEscalation(t *testing.T) {
	base := Issue(testSecret, "scout", []string{"navigate"}, []string{"local"}, time.Hour)
	cases := []struct {
		name   string
		mutate func(*Scope)
	}{
		{"add tool", func(s *Scope) { s.Tools = append(s.Tools, "cart_add") }},
		{"replace tool", func(s *Scope) { s.Tools = []string{"pay"} }},
		{"add domain", func(s *Scope) { s.Domains = append(s.Domains, "evil.example") }},
		{"widen domain", func(s *Scope) { s.Domains = []string{"*"} }},
		{"change agent", func(s *Scope) { s.Agent = "buyer" }},
		{"extend expiry", func(s *Scope) { s.Expires += int64(100 * time.Hour) }},
		{"swap nonce", func(s *Scope) { s.Nonce = strings.Repeat("a", 24) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			forged := base
			forged.Scope = base.Scope
			forged.Scope.Tools = append([]string(nil), base.Scope.Tools...)
			forged.Scope.Domains = append([]string(nil), base.Scope.Domains...)
			tc.mutate(&forged.Scope)
			err := Verify(testSecret, forged)
			if err == nil || !strings.Contains(err.Error(), "invalid capability signature") {
				t.Fatalf("scope escalation not detected (%s): %v", tc.name, err)
			}
		})
	}
}

func TestVerifyRejectsTamperedSignature(t *testing.T) {
	tok := Issue(testSecret, "scout", []string{"navigate"}, []string{"local"}, time.Hour)
	for _, tc := range []struct {
		name string
		sig  string
	}{
		{"empty", ""},
		{"truncated", tok.Sig[:len(tok.Sig)-2]},
		{"appended", tok.Sig + "00"},
		{"other token", Issue([]byte("x"), "scout", []string{"navigate"}, nil, time.Hour).Sig},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forged := tok
			forged.Sig = tc.sig
			if err := Verify(testSecret, forged); err == nil {
				t.Fatalf("tampered signature accepted (%s)", tc.name)
			}
		})
	}
}

func TestVerifyRejectsExpiredToken(t *testing.T) {
	tok := Issue(testSecret, "scout", []string{"navigate"}, []string{"local"}, -time.Second)
	err := Verify(testSecret, tok)
	if err == nil || !strings.Contains(err.Error(), "capability expired") {
		t.Fatalf("expired token must be rejected: %v", err)
	}
}

func TestExpiryIsCheckedBeforeSignature(t *testing.T) {
	tok := Issue(testSecret, "scout", []string{"navigate"}, []string{"local"}, -time.Second)
	tok.Sig = "deadbeef"
	err := Verify([]byte("wrong"), tok)
	if err == nil || !strings.Contains(err.Error(), "capability expired") {
		t.Fatalf("expiry should be reported first: %v", err)
	}
}

func TestVerifyRejectsEmptyScope(t *testing.T) {
	base := Issue(testSecret, "scout", []string{"navigate"}, []string{"local"}, time.Hour)
	cases := []struct {
		name   string
		mutate func(*Token)
	}{
		{"empty agent", func(tk *Token) { tk.Scope.Agent = "" }},
		{"no tools", func(tk *Token) { tk.Scope.Tools = nil }},
		{"empty tool list", func(tk *Token) { tk.Scope.Tools = []string{} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := base
			tok.Scope = base.Scope
			tok.Scope.Tools = append([]string(nil), base.Scope.Tools...)
			tok.Scope.Domains = append([]string(nil), base.Scope.Domains...)
			tc.mutate(&tok)
			tok.Sig = sign(testSecret, tok.Scope) // signed correctly, but scope is empty
			err := Verify(testSecret, tok)
			if err == nil || !strings.Contains(err.Error(), "empty capability scope") {
				t.Fatalf("empty scope not rejected (%s): %v", tc.name, err)
			}
		})
	}
}

func TestVerifyEmptyToken(t *testing.T) {
	err := Verify(testSecret, Token{})
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("zero-value token must fail: %v", err)
	}
}

func TestVerifyAllowsEmptyDomainsScope(t *testing.T) {
	// Documenting current behaviour: a token issued without domain
	// restrictions can reach any domain because Allows skips the check when
	// Scope.Domains is empty.
	tok := Issue(testSecret, "scout", []string{"navigate"}, nil, time.Hour)
	if err := Verify(testSecret, tok); err != nil {
		t.Fatalf("token with no domains should still verify: %v", err)
	}
	if err := tok.Allows("navigate", "http://evil.example/"); err != nil {
		t.Fatalf("no-domain scope is unrestricted today: %v", err)
	}
}

func TestVerifyWithEmptySecret(t *testing.T) {
	tok := Issue(nil, "scout", []string{"navigate"}, []string{"local"}, time.Hour)
	if err := Verify(nil, tok); err != nil {
		t.Fatalf("empty secret still signs deterministically: %v", err)
	}
	if err := Verify([]byte("x"), tok); err == nil {
		t.Fatal("empty-secret token accepted under another key")
	}
}

func TestSignIsDeterministicAndJSONBased(t *testing.T) {
	s := Scope{Agent: "scout", Tools: []string{"a", "b"}, Domains: []string{"local"}, Expires: 123, Nonce: "abc"}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, testSecret)
	_, _ = mac.Write(raw)
	want := hex.EncodeToString(mac.Sum(nil))
	if got := sign(testSecret, s); got != want {
		t.Fatalf("sign mismatch: %s vs %s", got, want)
	}
	first, second := sign(testSecret, s), sign(testSecret, s)
	if first != second {
		t.Fatal("sign is not deterministic")
	}
}

// ---------------------------------------------------------------------------
// Allows / domain matching
// ---------------------------------------------------------------------------

func TestAllowsTools(t *testing.T) {
	tok := Issue(testSecret, "scout", []string{"navigate", "cart_add"}, []string{"local"}, time.Hour)
	for _, tool := range []string{"navigate", "cart_add"} {
		if err := tok.Allows(tool, ""); err != nil {
			t.Fatalf("tool %q should be allowed: %v", tool, err)
		}
	}
	for _, tool := range []string{"pay", "NAVIGATE", "", "cart"} {
		if err := tok.Allows(tool, ""); err == nil {
			t.Fatalf("tool %q must be denied", tool)
		} else if !strings.Contains(err.Error(), "no capability for tool") {
			t.Fatalf("wrong error for tool %q: %v", tool, err)
		}
	}
}

func TestAllowsDomainMatching(t *testing.T) {
	cases := []struct {
		name    string
		domains []string
		raw     string
		want    bool
	}{
		{"exact", []string{"local"}, "http://local/x", true},
		{"exact case-insensitive", []string{"local"}, "http://LOCAL/x", true},
		{"lookalike substring", []string{"local"}, "http://evil.example/local", false},
		{"lookalike prefix", []string{"local"}, "http://local.evil.example/", false},
		{"userinfo does not bypass", []string{"local"}, "http://evil.example@local/x", true},
		{"userinfo host is authoritative", []string{"local"}, "http://local@evil.example/x", false},
		{"port breaks exact match", []string{"local"}, "http://local:8080/x", false},
		{"port in allowlist", []string{"local:8080"}, "http://local:8080/x", true},
		{"wildcard", []string{"*"}, "http://anything.test/x", true},
		{"dot suffix", []string{".example.com"}, "http://api.example.com/x", true},
		{"dot suffix case", []string{".example.com"}, "http://API.EXAMPLE.COM/x", true},
		{"dot suffix apex excluded", []string{".example.com"}, "http://example.com/x", false},
		{"dot suffix lookalike", []string{".example.com"}, "http://notexample.com/x", false},
		{"no scheme", []string{"local"}, "local/x", true},
		{"empty domain skips check", []string{"local"}, "", true},
		{"fragment path", []string{"local"}, "http://local/#frag", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := Issue(testSecret, "scout", []string{"navigate"}, tc.domains, time.Hour)
			err := tok.Allows("navigate", tc.raw)
			if (err == nil) != tc.want {
				t.Fatalf("Allows(%q) error=%v, want allowed=%v", tc.raw, err, tc.want)
			}
		})
	}
}

func TestMatchesDomainDirectTable(t *testing.T) {
	domains := []string{"local", "127.0.0.1:8081", ".example.com"}
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"local", true},
		{"http://local/x", true},
		{"https://LOCAL/x", true},
		{"http://127.0.0.1:8081/x", true},
		{"http://sub.example.com/x", true},
		{"http://example.com/x", false}, // dot-suffix does not cover the apex
		{"http://evil.example/local", false},
		{"", false},
	} {
		if got := matchesDomain(domains, tc.raw); got != tc.want {
			t.Fatalf("matchesDomain(%v, %q)=%v want %v", domains, tc.raw, got, tc.want)
		}
	}
	if !matchesDomain([]string{"*"}, "http://anything.test/x") || !matchesDomain([]string{"*"}, "") {
		t.Fatal("wildcard domain must match everything")
	}
}

func TestContainsRequiresSortedInput(t *testing.T) {
	sorted := []string{"a", "b", "c"}
	if !contains(sorted, "b") || contains(sorted, "d") || contains(sorted, "B") {
		t.Fatalf("contains failed on sorted input: %v", sorted)
	}
	// Direct call on unsorted input demonstrates why Issue sorts in place.
	if contains([]string{"c", "a", "b"}, "a") {
		t.Fatal("unsorted input unexpectedly matched (binary search assumption)")
	}
}

func TestTokenStringFormat(t *testing.T) {
	tok := Issue(testSecret, "scout", []string{"navigate", "cart_add"}, []string{"local", ".example.com"}, time.Hour)
	want := "scout[cart_add,navigate]@.example.com,local" // Issue sorts domains
	if got := tok.String(); got != want {
		t.Fatalf("String()=%q want %q", got, want)
	}
}

// ---------------------------------------------------------------------------
// Set
// ---------------------------------------------------------------------------

func TestSetIssueAndGet(t *testing.T) {
	s := NewSet(testSecret)
	tok := s.Issue("buyer", []string{"cart_add", "search"}, []string{"local"}, time.Hour)
	got, err := s.Get("buyer")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Sig != tok.Sig || got.Scope.Agent != "buyer" {
		t.Fatalf("Get returned a different token: %+v vs %+v", got, tok)
	}
	if err := got.Allows("cart_add", "http://local/x"); err != nil {
		t.Fatalf("retrieved token unusable: %v", err)
	}
}

func TestSetGetUnknownAgent(t *testing.T) {
	s := NewSet(testSecret)
	s.Issue("buyer", []string{"cart_add"}, []string{"local"}, time.Hour)
	_, err := s.Get("scout")
	if err == nil || !strings.Contains(err.Error(), "no capability issued to scout") {
		t.Fatalf("unknown agent must fail: %v", err)
	}
}

func TestSetGetWrongKeyDoesNotReturnOtherAgentsToken(t *testing.T) {
	s := NewSet(testSecret)
	s.Issue("scout", []string{"navigate"}, []string{"local"}, time.Hour)
	if _, err := s.Get("buyer"); err == nil {
		t.Fatal("cross-agent lookup succeeded")
	}
}

func TestSetGetExpiredToken(t *testing.T) {
	s := NewSet(testSecret)
	s.Issue("buyer", []string{"cart_add"}, []string{"local"}, -time.Second)
	_, err := s.Get("buyer")
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired token must fail Get: %v", err)
	}
}

func TestSetReissueOverwritesAndOldTokenStillVerifies(t *testing.T) {
	// Documenting a defect: reissuing a narrower token does not revoke the
	// previously issued one, which remains valid under the shared secret.
	s := NewSet(testSecret)
	old := s.Issue("buyer", []string{"cart_add", "navigate"}, []string{"local"}, time.Hour)
	current := s.Issue("buyer", []string{"search"}, []string{"local"}, time.Hour)
	if current.Sig == old.Sig {
		t.Fatal("reissue produced identical token")
	}
	fromSet, err := s.Get("buyer")
	if err != nil || fromSet.Sig != current.Sig {
		t.Fatalf("Get did not return the newest token: %+v %v", fromSet, err)
	}
	if err := Verify(testSecret, old); err != nil {
		t.Fatalf("old (wider) token still verifies after reissue: %v", err)
	}
	if err := old.Allows("cart_add", "http://local/"); err != nil {
		t.Fatalf("revoked capability still usable: %v", err)
	}
}

func TestSetTokenKeyedByAgentDoesNotBindScopeToKey(t *testing.T) {
	// Documenting a defect: Get only verifies the signature; it never checks
	// Scope.Agent against the map key, so a token can be used under another
	// agent's name if it is ever placed in the map under that key.
	s := NewSet(testSecret)
	scout := s.Issue("scout", []string{"navigate"}, []string{"local"}, time.Hour)
	s.tokens["buyer"] = scout
	got, err := s.Get("buyer")
	if err != nil {
		t.Fatalf("Get accepted mismatched key/scope: %v", err)
	}
	if got.Scope.Agent != "scout" {
		t.Fatalf("unexpected agent: %q", got.Scope.Agent)
	}
}

func TestSetIsolatesSecretsBetweenSets(t *testing.T) {
	a := NewSet([]byte("secret-a"))
	b := NewSet([]byte("secret-b"))
	tok := a.Issue("buyer", []string{"cart_add"}, []string{"local"}, time.Hour)
	if _, err := b.Get("buyer"); err == nil {
		t.Fatal("second set should not see first set's token")
	}
	b.tokens["buyer"] = tok
	if _, err := b.Get("buyer"); err == nil {
		t.Fatal("token signed with another set's secret was accepted")
	}
}
