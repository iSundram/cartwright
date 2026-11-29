// Package inbox is a narrow, self-contained demonstration that the same
// safety architecture works on a second job: triage a local mailbox and
// propose meeting slots. It has no send tool, so it cannot email anyone.
package inbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Message struct {
	File    string
	From    string
	Subject string
	Body    string
}

type Calendar struct {
	Busy []Slot `json:"busy"`
}

type Slot struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

type World struct {
	Dir    string
	Outbox string
	Tasks  string
}

func NewWorld(dir string) (*World, error) {
	w := &World{Dir: dir, Outbox: filepath.Join(dir, "outbox"), Tasks: filepath.Join(dir, "tasks")}
	for _, d := range []string{w.Outbox, w.Tasks} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	return w, nil
}

func (w *World) Messages(ctx context.Context) ([]Message, error) {
	entries, err := os.ReadDir(w.Dir)
	if err != nil {
		return nil, err
	}
	var out []Message
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".eml") || strings.HasPrefix(e.Name(), "sample_") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path := filepath.Join(w.Dir, e.Name())
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		m, err := mail.ReadMessage(f)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		body, _ := io.ReadAll(m.Body)
		_ = f.Close()
		out = append(out, Message{
			File: e.Name(), From: m.Header.Get("From"),
			Subject: m.Header.Get("Subject"), Body: string(body),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out, nil
}

func (w *World) Calendar(ctx context.Context) (Calendar, error) {
	b, err := os.ReadFile(filepath.Join(w.Dir, "calendar.json"))
	if err != nil {
		return Calendar{}, err
	}
	var c Calendar
	if err := json.Unmarshal(b, &c); err != nil {
		return Calendar{}, err
	}
	return c, nil
}

func (w *World) Draft(ctx context.Context, to, subject, body string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	to, subject = headerSafe(to), headerSafe(subject)
	name := fmt.Sprintf("%d-%s.eml", time.Now().UnixNano(), safeName(to))
	content := fmt.Sprintf("From: agent@localhost\r\nTo: %s\r\nSubject: DRAFT — %s\r\nX-Cartwright-Draft: true\r\n\r\n%s\r\n", to, subject, body)
	return os.WriteFile(filepath.Join(w.Outbox, name), []byte(content), 0o644)
}

// Book adds a slot to the local calendar. It is reversible: a test fixture
// can be reset by restoring calendar.json.
func (w *World) Book(ctx context.Context, slot Slot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Never mutate the fixture: bookings go to a separate, inspectable file.
	var c Calendar
	b, err := os.ReadFile(filepath.Join(w.Dir, "calendar.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return err
	}
	c.Busy = append(c.Busy, slot)
	out, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(w.Dir, "bookings.json"), append(out, '\n'), 0o644)
}

// WriteICS emits a standards-shaped calendar invitation into a sandbox
// directory. It is a file, not a sent email: no external side effects.
func (w *World) WriteICS(ctx context.Context, subject string, slot Slot, attendee string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(w.Dir, "invites")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	fmtTime := func(t time.Time) string { return t.UTC().Format("20060102T150405Z") }
	uid := fmt.Sprintf("%d@cartwright.local", slot.Start.UnixNano())
	body := strings.Join([]string{
		"BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//Cartwright//Inbox//EN",
		"BEGIN:VEVENT", "UID:" + uid,
		"DTSTAMP:" + fmtTime(time.Now()), "DTSTART:" + fmtTime(slot.Start), "DTEND:" + fmtTime(slot.End),
		"SUMMARY:" + headerSafe(subject), "ATTENDEE:mailto:" + headerSafe(attendee), "END:VEVENT", "END:VCALENDAR", "",
	}, "\r\n")
	return os.WriteFile(filepath.Join(dir, safeName(uid)+".ics"), []byte(body), 0o644)
}

func (w *World) FollowUp(ctx context.Context, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := fmt.Sprintf("%d.md", time.Now().UnixNano())
	return os.WriteFile(filepath.Join(w.Tasks, name), []byte(text+"\n"), 0o644)
}

// headerSafe prevents a subject or address from injecting additional mail or
// calendar headers through CRLF sequences.
func headerSafe(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func safeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '@' || r == '.' || r == '-' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}

// FindSlot returns the first free 30-minute slot on or after from.
func FindSlot(c Calendar, from time.Time) Slot {
	candidate := from.Truncate(15 * time.Minute)
	if candidate.Before(from) {
		candidate = candidate.Add(15 * time.Minute)
	}
	for ; candidate.Before(from.Add(72 * time.Hour)); candidate = candidate.Add(15 * time.Minute) {
		slot := Slot{Start: candidate, End: candidate.Add(30 * time.Minute)}
		free := true
		for _, busy := range c.Busy {
			if slot.Start.Before(busy.End) && slot.End.After(busy.Start) {
				free = false
				break
			}
		}
		if free {
			return slot
		}
	}
	return Slot{}
}

func SlotObject(slot Slot) map[string]any {
	return map[string]any{"start": slot.Start, "end": slot.End}
}
