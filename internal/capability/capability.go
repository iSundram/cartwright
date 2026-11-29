// Package capability issues unforgeable, scoped authority tokens.
// Untrusted text never contains a secret, so it cannot mint or widen a token.
package capability

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"sort"
	"strings"
	"time"
)

type Scope struct {
	Agent   string   `json:"agent"`
	Tools   []string `json:"tools"`
	Domains []string `json:"domains"`
	Expires int64    `json:"expires"` // unix nanos
	Nonce   string   `json:"nonce"`
}

type Token struct {
	Scope Scope  `json:"scope"`
	Sig   string `json:"sig"`
}

func Issue(secret []byte, agent string, tools, domains []string, ttl time.Duration) Token {
	// Sorting a copy keeps the caller's slices unchanged.
	tools = append([]string(nil), tools...)
	domains = append([]string(nil), domains...)
	sort.Strings(tools)
	sort.Strings(domains)
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	s := Scope{
		Agent:   agent,
		Tools:   tools,
		Domains: domains,
		Expires: time.Now().Add(ttl).UnixNano(),
		Nonce:   hex.EncodeToString(b),
	}
	return Token{Scope: s, Sig: sign(secret, s)}
}

func sign(secret []byte, s Scope) string {
	raw, _ := json.Marshal(s)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func Verify(secret []byte, t Token) error {
	if t.Scope.Expires < time.Now().UnixNano() {
		return errors.New("capability expired")
	}
	want := sign(secret, t.Scope)
	if !hmac.Equal([]byte(want), []byte(t.Sig)) {
		return errors.New("invalid capability signature")
	}
	if t.Scope.Agent == "" || len(t.Scope.Tools) == 0 || len(t.Scope.Domains) == 0 {
		return errors.New("empty capability scope")
	}
	return nil
}

func (t Token) Allows(tool, domain string) error {
	if !contains(t.Scope.Tools, tool) {
		return fmt.Errorf("agent %s has no capability for tool %s", t.Scope.Agent, tool)
	}
	if domain != "" && len(t.Scope.Domains) > 0 && !matchesDomain(t.Scope.Domains, domain) {
		return fmt.Errorf("agent %s may not reach %s", t.Scope.Agent, domain)
	}
	return nil
}

func (t Token) String() string {
	return fmt.Sprintf("%s[%s]@%s", t.Scope.Agent, strings.Join(t.Scope.Tools, ","), strings.Join(t.Scope.Domains, ","))
}

func contains(xs []string, x string) bool {
	i := sort.SearchStrings(xs, x)
	return i < len(xs) && xs[i] == x
}

func matchesDomain(domains []string, raw string) bool {
	host := raw
	if u, err := neturl.Parse(raw); err == nil && u.Hostname() != "" {
		// Hostname strips userinfo and the port; authority rules are about
		// which supplier is reachable, not which port happens to serve it.
		host = u.Hostname()
	} else if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		host = raw[:i]
	}
	if i := strings.LastIndex(host, "@"); i >= 0 {
		host = host[i+1:]
	}
	for _, d := range domains {
		if d == "*" || strings.EqualFold(d, host) {
			return true
		}
		if strings.HasPrefix(d, ".") && strings.HasSuffix(strings.ToLower(host), strings.ToLower(d)) {
			return true
		}
	}
	return false
}

// Set is the per-run collection of issued tokens, keyed by agent name.
type Set struct {
	secret []byte
	tokens map[string]Token
	nonces map[string]string
}

func NewSet(secret []byte) *Set {
	return &Set{secret: secret, tokens: map[string]Token{}, nonces: map[string]string{}}
}

func (s *Set) Issue(agent string, tools, domains []string, ttl time.Duration) Token {
	t := Issue(s.secret, agent, tools, domains, ttl)
	s.tokens[agent] = t
	if s.nonces == nil {
		s.nonces = map[string]string{}
	}
	s.nonces[agent] = t.Scope.Nonce
	return t
}

func (s *Set) Get(agent string) (Token, error) {
	t, ok := s.tokens[agent]
	if !ok {
		return Token{}, fmt.Errorf("no capability issued to %s", agent)
	}
	if err := Verify(s.secret, t); err != nil {
		return Token{}, err
	}
	if t.Scope.Agent != agent {
		return Token{}, fmt.Errorf("capability agent mismatch: %s != %s", t.Scope.Agent, agent)
	}
	if s.nonces[agent] != t.Scope.Nonce {
		return Token{}, fmt.Errorf("capability for %s has been superseded", agent)
	}
	return t, nil
}
