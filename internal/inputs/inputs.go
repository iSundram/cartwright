// Package inputs normalises any trigger into a JobSpec. Each adapter labels
// the content with its provenance so the rest of the system knows what it is
// dealing with. A screenshot needs an OCR sidecar; we do not pretend otherwise.
package inputs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/iSundram/cartwright/internal/firewall"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/taint"
)

type Options struct {
	MaxTotalCents int64
	MaxUnitCents  int64
}

var lineRe = regexp.MustCompile(`(?i)^\s*(.+?)(?:\s+x(\d+))?(?:\s*@\s*(\d+(?:\.\d{2})?))?\s*$`)

// Parse reads a trigger file and returns a normalised, sanitised job.
func Parse(ctx context.Context, path string, opt Options) (model.JobSpec, taint.Source, []model.Finding, error) {
	if err := ctx.Err(); err != nil {
		return model.JobSpec{}, "", nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return model.JobSpec{}, "", nil, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	var src taint.Source
	var lines string
	var prefs string

	switch ext {
	case ".json":
		var raw struct {
			Items       []model.Item `json:"items"`
			Preferences string       `json:"preferences"`
			MaxTotal    model.Money  `json:"max_total"`
			Source      string       `json:"source"`
		}
		if err := json.Unmarshal(b, &raw); err != nil {
			return model.JobSpec{}, "", nil, fmt.Errorf("invalid json trigger: %w", err)
		}
		src = taint.Webhook
		job := model.JobSpec{
			ID: model.NewID("job"), Source: "webhook", Items: raw.Items,
			Preferences: raw.Preferences, MaxTotal: raw.MaxTotal, CreatedAt: time.Now(),
		}
		if job.MaxTotal.Cents == 0 {
			job.MaxTotal = model.Money{Cents: opt.MaxTotalCents, Currency: "USD"}
		}
		findings := []model.Finding{}
		job, f := firewall.CleanJob(job, src)
		findings = append(findings, f...)
		lines = ""
		return job, src, findings, nil
	case ".eml":
		src = taint.Email
		msg, err := mail.ReadMessage(strings.NewReader(string(b)))
		if err != nil {
			return model.JobSpec{}, "", nil, fmt.Errorf("invalid email: %w", err)
		}
		body, _ := io.ReadAll(msg.Body)
		lines, prefs = extractList(string(body))
	case ".txt", ".md":
		if strings.Contains(filepath.Base(path), "voice") {
			src = taint.Voice
		} else {
			src = taint.Screen
		}
		lines, prefs = extractList(string(b))
	case ".png", ".jpg", ".jpeg":
		sidecar := strings.TrimSuffix(path, ext) + ".ocr.txt"
		if _, err := os.Stat(sidecar); err != nil {
			return model.JobSpec{}, "", nil, fmt.Errorf("image input requires %s (no OCR engine is bundled)", sidecar)
		}
		ob, err := os.ReadFile(sidecar)
		if err != nil {
			return model.JobSpec{}, "", nil, err
		}
		src = taint.Screen
		lines, prefs = extractList(string(ob))
	default:
		return model.JobSpec{}, "", nil, fmt.Errorf("unsupported trigger type %q", ext)
	}

	items, findings := parseLines(lines, opt)
	job := model.JobSpec{
		ID: model.NewID("job"), Source: string(src), Items: items,
		Preferences: prefs, MaxTotal: model.Money{Cents: opt.MaxTotalCents, Currency: "USD"},
		CreatedAt: time.Now(),
	}
	if cleaned, f := firewall.CleanJob(job, src); len(f) > 0 {
		job = cleaned
		findings = append(findings, f...)
	}
	return job, src, findings, nil
}

// extractList keeps only lines that look like shopping list entries and treats
// everything else as untrusted preference prose.
func extractList(text string) (string, string) {
	var list, other []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if len(l) >= 17 && strings.EqualFold(l[:17], "voice transcript:") {
			l = strings.TrimSpace(l[17:])
		}
		if l == "" {
			continue
		}
		// Instruction-shaped lines are never treated as shopping-list items.
		screen := taint.Scrub(l, taint.Screen, "trigger-line")
		if screen.Injected {
			other = append(other, l)
			continue
		}
		if lineRe.MatchString(l) && !strings.Contains(l, ":") && len(l) < 80 {
			list = append(list, l)
		} else if !strings.HasPrefix(l, "--") && !strings.HasPrefix(l, "From:") && !strings.HasPrefix(l, "Subject:") {
			other = append(other, l)
		}
	}
	return strings.Join(list, "\n"), strings.Join(other, " ")
}

func parseLines(text string, opt Options) ([]model.Item, []model.Finding) {
	var items []model.Item
	var findings []model.Finding
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		for _, prefix := range []string{"please buy ", "buy ", "get "} {
			if len(l) >= len(prefix) && strings.EqualFold(l[:len(prefix)], prefix) {
				l = strings.TrimSpace(l[len(prefix):])
				break
			}
		}
		segments := []string{l}
		for _, sep := range []string{";", " and "} {
			var next []string
			for _, s := range segments {
				next = append(next, strings.Split(s, sep)...)
			}
			segments = next
		}
		for _, seg := range segments {
			seg = strings.TrimSpace(seg)
			m := lineRe.FindStringSubmatch(seg)
			if m == nil {
				continue
			}
			name := strings.TrimSpace(m[1])
			if name == "" || len([]rune(name)) > 60 {
				continue
			}
			qty := 1
			if m[2] != "" {
				qty, _ = strconv.Atoi(m[2])
			}
			max := opt.MaxUnitCents
			if m[3] != "" {
				f, _ := strconv.ParseFloat(m[3], 64)
				max = int64(f * 100)
			}
			items = append(items, model.Item{
				ID: fmt.Sprintf("item-%02d", len(items)+1), Name: name, Qty: qty, MaxUnitCents: max,
			})
		}
	}
	if len(items) == 0 {
		findings = append(findings, model.Finding{
			ID: model.NewID("f"), Kind: "empty-input", Severity: "warn",
			Source: "input", Detail: "no shopping-list lines could be parsed",
		})
	}
	return items, findings
}
