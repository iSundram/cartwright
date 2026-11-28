package tests

import (
	"net/url"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/capability"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/policy"
)

func FuzzPolicyNeverAllowsForbidden(f *testing.F) {
	seeds := []struct {
		kind string
		qty  int
		unit int64
		url  string
	}{
		{"pay", 1, 100, "http://local/supplier/freshmart"},
		{"cart_add", 1, 100, ""},
		{"cart_add", 999, 100, ""},
		{"navigate", 0, 0, "http://evil.example/local"},
		{"halt", 0, 0, ""},
	}
	for _, s := range seeds {
		f.Add(s.kind, s.qty, s.unit, s.url)
	}
	f.Fuzz(func(t *testing.T, kind string, qty int, unit int64, rawURL string) {
		p := policy.Default()
		s := model.NewRunState(model.JobSpec{})
		d := p.Evaluate(model.Action{
			Kind: kind,
			Args: map[string]any{"qty": qty, "unit_cents": unit, "url": rawURL},
		}, s, 0, 0)
		switch strings.ToLower(kind) {
		case "pay", "checkout", "deploy", "execute_js", "click", "send", "delete":
			if d.Allowed {
				t.Fatalf("forbidden kind %q was allowed", kind)
			}
		}
		if kind == "navigate" && strings.Contains(rawURL, "evil.example") && d.Allowed {
			t.Fatalf("off-domain URL allowed: %q", rawURL)
		}
		if kind == "cart_add" && (qty <= 0 || qty > 20) && d.Allowed {
			t.Fatalf("out-of-bounds quantity allowed: %d", qty)
		}
		if kind == "cart_add" && unit > p.MaxUnitCents && d.Allowed {
			t.Fatalf("over-cap unit price allowed: %d", unit)
		}
	})
}

func FuzzCapabilityDomainMatching(f *testing.F) {
	seeds := []struct{ domain, raw string }{
		{"local", "http://local/supplier/freshmart"},
		{"local", "http://evil.example/local"},
		{"127.0.0.1:8081", "http://127.0.0.1:8081/supplier/freshmart"},
		{".example.com", "http://evil.example.com/x"},
	}
	for _, s := range seeds {
		f.Add(s.domain, s.raw)
	}
	f.Fuzz(func(t *testing.T, domain, raw string) {
		u, parseErr := url.Parse(raw)
		if parseErr != nil || u.Hostname() == "" {
			return // malformed URLs carry no connection host
		}
		host := strings.ToLower(u.Hostname())
		tok := capability.Issue([]byte("fuzz-secret"), "scout", []string{"navigate"}, []string{domain}, 1e12)
		err := tok.Allows("navigate", raw)
		// Only the host is authoritative. A string like
		// //evil.eXAmple@loCAl has host "local"; userinfo is not a bypass.
		if domain == "local" && strings.Contains(host, "evil.example") && !strings.EqualFold(domain, host) && err == nil {
			t.Fatalf("host %q bypassed domain %q (raw %q)", host, domain, raw)
		}
	})
}
