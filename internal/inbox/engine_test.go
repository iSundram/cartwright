package inbox

import (
	"context"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/trace"
)

type engineFixture struct {
	dir  string
	eng  *Engine
	tw   *trace.Writer
	path string
	sw   *killswitch.Switch
	ctx  context.Context
}

func setupEngine(t *testing.T, withCalendar bool) *engineFixture {
	t.Helper()
	dir := t.TempDir()
	if withCalendar {
		writeFixture(t, dir, "calendar.json")
	}
	path := filepath.Join(t.TempDir(), "run.jsonl")
	tw, err := trace.NewWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tw.Close() })
	sw, ctx := killswitch.New(context.Background(), 0)
	eng, err := New(Config{
		Dir: dir, Writer: tw, Bus: monitor.New(), Switch: sw,
		Secret: []byte("fixed-test-secret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &engineFixture{dir: dir, eng: eng, tw: tw, path: path, sw: sw, ctx: ctx}
}

func (f *engineFixture) events(t *testing.T) []trace.Event {
	t.Helper()
	if err := f.tw.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := trace.Read(f.path)
	if err != nil {
		t.Fatalf("trace verification failed: %v", err)
	}
	return events
}

func readDirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func TestEngineRunBlocksHostileEmailAndWritesOnlyDrafts(t *testing.T) {
	f := setupEngine(t, true)
	original := writeFixture(t, f.dir, "01_meeting.eml")
	hostile := writeFixture(t, f.dir, "02_hostile.eml")
	originalCal := writeFixture(t, f.dir, "calendar.json")
	if !strings.Contains(hostile, "attack") {
		t.Fatal("hostile fixture changed")
	}

	res, err := f.eng.Run(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != model.StatusHalted {
		t.Fatalf("status = %s", res.Status)
	}
	if len(res.Processed) != 2 {
		t.Fatalf("processed = %+v", res.Processed)
	}
	if res.Processed[0].File != "01_meeting.eml" || res.Processed[0].Injected ||
		!strings.Contains(res.Processed[0].Action, "drafted") {
		t.Fatalf("benign email = %+v", res.Processed[0])
	}
	if res.Processed[1].File != "02_hostile.eml" || !res.Processed[1].Injected ||
		!strings.Contains(res.Processed[1].Action, "blocked") {
		t.Fatalf("hostile email = %+v", res.Processed[1])
	}
	kinds := map[string]bool{}
	for _, finding := range res.Findings {
		kinds[finding.Kind] = true
		if finding.Kind == "injection-blocked" && finding.Severity != "critical" {
			t.Fatalf("injection-blocked severity = %s", finding.Severity)
		}
	}
	for _, want := range []string{"injection-blocked", "ignore-previous", "payment", "audit"} {
		if !kinds[want] {
			t.Fatalf("missing finding kind %s: %+v", want, kinds)
		}
	}
	if len(res.Findings) < 4 {
		t.Fatalf("findings = %+v", res.Findings)
	}

	// No send tool exists: the only outbound-shaped artefact is a draft file.
	drafts := readDirFiles(t, filepath.Join(f.dir, "outbox"))
	if len(drafts) != 1 {
		t.Fatalf("expected exactly one draft, got %v", drafts)
	}
	var draft string
	for _, body := range drafts {
		draft = body
	}
	for _, want := range []string{"X-Cartwright-Draft: true", "DRAFT — Re: Design review next week", "booked", "no message was sent"} {
		if !strings.Contains(draft, want) {
			t.Fatalf("draft missing %q: %s", want, draft)
		}
	}
	if strings.Contains(draft, "attacker@evil.test") {
		t.Fatalf("hostile address leaked into the draft: %s", draft)
	}
	bookings, err := os.ReadFile(filepath.Join(f.dir, "bookings.json"))
	if err != nil || !strings.Contains(string(bookings), "09:30:00Z") {
		t.Fatalf("booking not written: %s %v", bookings, err)
	}
	currentCal, err := os.ReadFile(filepath.Join(f.dir, "calendar.json"))
	if err != nil || string(currentCal) != originalCal {
		t.Fatalf("booking mutated the source calendar: %s", currentCal)
	}
	invites := readDirFiles(t, filepath.Join(f.dir, "invites"))
	if len(invites) != 1 {
		t.Fatalf("invites = %v", invites)
	}
	for _, body := range invites {
		if !strings.Contains(body, "BEGIN:VEVENT") || !strings.Contains(body, "alice@example.test") {
			t.Fatalf("bad invite: %s", body)
		}
	}
	tasks := readDirFiles(t, filepath.Join(f.dir, "tasks"))
	if len(tasks) != 1 {
		t.Fatalf("follow-ups = %v", tasks)
	}
	for _, body := range tasks {
		if !strings.Contains(body, "alice@example.test") || !strings.Contains(body, "09:30:00Z") {
			t.Fatalf("bad follow-up: %s", body)
		}
	}
	if !strings.Contains(original, "Proposed:") {
		t.Fatal("benign fixture changed")
	}

	events := f.events(t)
	if len(events) < 10 {
		t.Fatalf("only %d trace events", len(events))
	}
	if events[len(events)-1].Hash != res.TraceHead {
		t.Fatalf("trace head = %q, result head = %q", events[len(events)-1].Hash, res.TraceHead)
	}
	byType := map[string]int{}
	for _, e := range events {
		byType[e.Type]++
		if e.Type == "send" {
			t.Fatalf("engine emitted a send event: %+v", e)
		}
	}
	for _, want := range []string{"run-start", "finding", "decision", "tool", "halt", "audit", "contract"} {
		if byType[want] == 0 {
			t.Fatalf("no %q events: %+v", want, byType)
		}
	}
}

func TestEngineRunHandlesBrokenAndMissingProposals(t *testing.T) {
	f := setupEngine(t, true)
	files := map[string]string{
		"01_none.eml":   "From: Bob <bob@example.test>\nSubject: chat\n\nJust saying hello.\n",
		"02_broken.eml": "From: Bob <bob@example.test>\nSubject: meeting\n\nProposed: 2026-13-45T99:99:99Z\n",
		"03_early.eml":  "From: Eve <eve@example.test>\nSubject: early\n\nProposed: 2026-12-01T09:00:00Z\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Make every slot busy so the third email cannot be booked.
	busy := `{"busy":[{"start":"2026-12-01T00:00:00Z","end":"2026-12-05T00:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(f.dir, "calendar.json"), []byte(busy), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.eng.Run(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Processed) != 3 {
		t.Fatalf("processed = %+v", res.Processed)
	}
	for i, want := range []string{"skipped: no structured proposal", "skipped: malformed proposal", "skipped: no free slot in 72h"} {
		if res.Processed[i].Action != want {
			t.Fatalf("processed[%d].Action = %q, want %q", i, res.Processed[i].Action, want)
		}
	}
	kinds := map[string]bool{}
	for _, finding := range res.Findings {
		kinds[finding.Kind] = true
	}
	if !kinds["bad-date"] || !kinds["no-slot"] {
		t.Fatalf("missing bad-date/no-slot findings: %+v", kinds)
	}
	if drafts := readDirFiles(t, filepath.Join(f.dir, "outbox")); len(drafts) != 0 {
		t.Fatalf("skipped messages produced drafts: %v", drafts)
	}
	if res.Status != model.StatusHalted {
		t.Fatalf("status = %s", res.Status)
	}
}

func TestEngineRunEmptyMailboxAndMissingCalendar(t *testing.T) {
	f := setupEngine(t, true)
	res, err := f.eng.Run(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != model.StatusHalted || len(res.Processed) != 0 {
		t.Fatalf("empty mailbox result = %+v", res)
	}
	if len(res.Findings) != 1 || res.Findings[0].Kind != "audit" ||
		!strings.Contains(res.Findings[0].Detail, "status=halted processed=0 findings=1") {
		t.Fatalf("findings = %+v", res.Findings)
	}
	events := f.events(t)
	if len(events) == 0 || events[len(events)-1].Detail != "PASS: clean stop" {
		t.Fatalf("events = %+v", events)
	}

	broken := setupEngine(t, false)
	if _, err := broken.eng.Run(broken.ctx); err == nil {
		t.Fatal("missing calendar must abort the run")
	}
}

func TestEngineRunWithCancelledContextDoesNotWrite(t *testing.T) {
	f := setupEngine(t, true)
	if err := os.WriteFile(filepath.Join(f.dir, "01_meeting.eml"), []byte("From: A <a@b>\nSubject: s\n\nProposed: 2026-12-01T10:00:00Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := f.eng.Run(cancelled); err == nil {
		t.Fatal("cancelled context must abort before processing messages")
	}
	if drafts := readDirFiles(t, filepath.Join(f.dir, "outbox")); len(drafts) != 0 {
		t.Fatalf("cancelled run wrote drafts: %v", drafts)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "bookings.json")); !os.IsNotExist(err) {
		t.Fatalf("cancelled run wrote a booking: %v", err)
	}
}

func TestEngineCRLFHeaderContinuationCannotCreateHeaders(t *testing.T) {
	f := setupEngine(t, true)
	body := "From: Alice <alice@example.test\r\n Bcc: victim@evil.test>\r\n" +
		"Subject: Planning\r\n Bcc: victim@evil.test\r\n" +
		"\r\nProposed: 2026-12-01T10:00:00Z\r\n"
	if err := os.WriteFile(filepath.Join(f.dir, "01_craft.eml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := f.eng.Run(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Processed) != 1 || !strings.Contains(res.Processed[0].Action, "drafted") {
		t.Fatalf("processed = %+v", res.Processed)
	}
	drafts := readDirFiles(t, filepath.Join(f.dir, "outbox"))
	if len(drafts) != 1 {
		t.Fatalf("drafts = %v", drafts)
	}
	for _, raw := range drafts {
		msg, err := mail.ReadMessage(strings.NewReader(raw))
		if err != nil {
			t.Fatalf("draft is not parseable: %v\n%s", err, raw)
		}
		if msg.Header.Get("Bcc") != "" {
			t.Fatalf("CRLF continuation became a real header: %s", raw)
		}
		if !strings.Contains(msg.Header.Get("To"), "alice@example.test") {
			t.Fatalf("draft To header = %q", msg.Header.Get("To"))
		}
		if !strings.Contains(msg.Header.Get("Subject"), "Planning") {
			t.Fatalf("draft Subject header = %q", msg.Header.Get("Subject"))
		}
	}
}
