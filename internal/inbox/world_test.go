package inbox

import (
	"context"
	"net/mail"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func parseTime(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func writeFixture(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "examples", "inbox", name))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNewWorldAndMessageParsing(t *testing.T) {
	dir := t.TempDir()
	w, err := NewWorld(dir)
	if err != nil {
		t.Fatal(err)
	}
	if w.Dir != dir || w.Outbox != filepath.Join(dir, "outbox") || w.Tasks != filepath.Join(dir, "tasks") {
		t.Fatalf("world paths = %+v", w)
	}
	for _, d := range []string{w.Outbox, w.Tasks} {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			t.Fatalf("directory %s not created: %v", d, err)
		}
	}
	files := map[string]string{
		"02_draft.eml":       "From: Bob <bob@example.test>\r\nSubject: A subject\r\n\r\nBody line.\r\n",
		"01_plain.eml":       "From: Alice <alice@example.test>\nSubject: Hello\n\nFirst line.\nSecond line.\n",
		"sample_ignored.eml": "From: Sample <sample@example.test>\nSubject: ignore\n\nignored\n",
		"notes.txt":          "not an email",
		"03_UPPER.EML":       "From: Cara <cara@example.test>\nSubject: Upper\n\nUpper body.\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "folder.eml"), 0o755); err != nil {
		t.Fatal(err)
	}
	msgs, err := w.Messages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range msgs {
		names = append(names, m.File)
	}
	if !reflect.DeepEqual(names, []string{"01_plain.eml", "02_draft.eml", "03_UPPER.EML"}) {
		t.Fatalf("messages = %v", names)
	}
	if msgs[0].From != "Alice <alice@example.test>" || msgs[0].Subject != "Hello" ||
		!strings.Contains(msgs[0].Body, "Second line.") {
		t.Fatalf("parsed message = %+v", msgs[0])
	}
	if msgs[1].From != "Bob <bob@example.test>" || msgs[1].Subject != "A subject" {
		t.Fatalf("parsed message = %+v", msgs[1])
	}
}

func TestMessagesErrors(t *testing.T) {
	w, err := NewWorld(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "one.eml"), []byte("From: a@b\nSubject: s\n\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.Messages(ctx); err == nil {
		t.Fatal("cancelled context must abort message reading")
	}
	if err := os.WriteFile(filepath.Join(w.Dir, "broken.eml"), []byte("no blank line"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Messages(context.Background()); err == nil {
		t.Fatal("malformed email must be rejected")
	}
	missing, _ := NewWorld(filepath.Join(t.TempDir(), "absent"))
	if missing == nil {
		t.Fatal("NewWorld should create missing directories")
	}
	if err := os.RemoveAll(missing.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := missing.Messages(context.Background()); err == nil {
		t.Fatal("reading a removed mailbox must fail")
	}
}

func TestCalendarReadAndErrors(t *testing.T) {
	dir := t.TempDir()
	fixture := writeFixture(t, dir, "calendar.json")
	w, _ := NewWorld(dir)
	cal, err := w.Calendar(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(cal.Busy) != 2 || cal.Busy[0].Start.Format(time.RFC3339) != "2026-12-01T09:00:00Z" ||
		cal.Busy[1].End.Format(time.RFC3339) != "2026-12-01T12:00:00Z" {
		t.Fatalf("calendar = %+v", cal)
	}
	if err := os.WriteFile(filepath.Join(dir, "calendar.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Calendar(context.Background()); err == nil {
		t.Fatal("invalid calendar JSON must error")
	}
	if err := os.WriteFile(filepath.Join(dir, "calendar.json"), []byte(fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	other, _ := NewWorld(t.TempDir())
	if _, err := other.Calendar(context.Background()); err == nil {
		t.Fatal("missing calendar must error")
	}
}

func TestFindSlot(t *testing.T) {
	cases := []struct {
		name string
		busy []Slot
		from string
		want string // "HH:MM" or "" for zero slot
	}{
		{"empty calendar", nil, "2026-12-01T09:00:00Z", "09:00"},
		{"skip first busy hour", []Slot{{Start: parseTime(t, "2026-12-01T09:00:00Z"), End: parseTime(t, "2026-12-01T09:30:00Z")}},
			"2026-12-01T09:00:00Z", "09:30"},
		{"skip two busy blocks in 15 minute steps", []Slot{
			{Start: parseTime(t, "2026-12-01T09:00:00Z"), End: parseTime(t, "2026-12-01T09:30:00Z")},
			{Start: parseTime(t, "2026-12-01T09:30:00Z"), End: parseTime(t, "2026-12-01T10:00:00Z")},
		}, "2026-12-01T09:00:00Z", "10:00"},
		{"adjacent busy block does not conflict", []Slot{
			{Start: parseTime(t, "2026-12-01T08:30:00Z"), End: parseTime(t, "2026-12-01T09:00:00Z")},
		}, "2026-12-01T09:00:00Z", "09:00"},
		{"one minute overlap shifts slot", []Slot{
			{Start: parseTime(t, "2026-12-01T08:30:00Z"), End: parseTime(t, "2026-12-01T09:29:00Z")},
		}, "2026-12-01T09:00:00Z", "09:30"},
		{"minutes in request are rounded up to the next slot", nil, "2026-12-01T09:20:00Z", "09:30"},
		{"busy outside 72h window is ignored", []Slot{
			{Start: parseTime(t, "2026-12-04T09:00:00Z"), End: parseTime(t, "2026-12-04T10:00:00Z")},
		}, "2026-12-01T09:00:00Z", "09:00"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			slot := FindSlot(Calendar{Busy: c.busy}, parseTime(t, c.from))
			if c.want == "" {
				if !slot.Start.IsZero() {
					t.Fatalf("expected zero slot, got %+v", slot)
				}
				return
			}
			if slot.Start.Format("15:04") != c.want || slot.End.Sub(slot.Start) != 30*time.Minute {
				t.Fatalf("slot = %+v, want start %s and 30 minutes", slot, c.want)
			}
		})
	}
	// A calendar busy for the whole search window leaves no slot.
	var full []Slot
	for i := 0; i < 72*4; i++ {
		start := parseTime(t, "2026-12-01T00:00:00Z").Add(time.Duration(i) * 15 * time.Minute)
		full = append(full, Slot{Start: start, End: start.Add(16 * time.Minute)})
	}
	if s := FindSlot(Calendar{Busy: full}, parseTime(t, "2026-12-01T00:00:00Z")); !s.Start.IsZero() {
		t.Fatalf("fully busy calendar returned a slot: %+v", s)
	}
}

func TestFindSlotStopsAt72Hours(t *testing.T) {
	from := parseTime(t, "2026-12-01T09:00:00Z")
	// Busy from the request until well past the search horizon.
	slot := FindSlot(Calendar{Busy: []Slot{{Start: from.Add(-time.Hour), End: from.Add(100 * time.Hour)}}}, from)
	if !slot.Start.IsZero() || !slot.End.IsZero() {
		t.Fatalf("expected zero slot beyond the horizon, got %+v", slot)
	}
}

func TestWorldWritesForBookingDraftICSAndFollowUp(t *testing.T) {
	dir := t.TempDir()
	fixture := writeFixture(t, dir, "calendar.json")
	w, _ := NewWorld(dir)
	slot := Slot{Start: parseTime(t, "2026-12-01T09:30:00Z"), End: parseTime(t, "2026-12-01T10:00:00Z")}
	ctx := context.Background()

	if err := w.Book(ctx, slot); err != nil {
		t.Fatal(err)
	}
	bookings, err := os.ReadFile(filepath.Join(dir, "bookings.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"start": "2026-12-01T09:00:00Z"`, `"start": "2026-12-01T09:30:00Z"`, `"end": "2026-12-01T10:00:00Z"`} {
		if !strings.Contains(string(bookings), want) {
			t.Fatalf("bookings.json missing %q: %s", want, bookings)
		}
	}
	original, err := os.ReadFile(filepath.Join(dir, "calendar.json"))
	if err != nil || string(original) != fixture {
		t.Fatal("Book mutated the source calendar fixture")
	}

	if err := w.Draft(ctx, "alice@example.test", "Re: Design review", "Hello, booked.\n"); err != nil {
		t.Fatal(err)
	}
	drafts, err := os.ReadDir(w.Outbox)
	if err != nil || len(drafts) != 1 {
		t.Fatalf("drafts = %v %v", drafts, err)
	}
	if !strings.Contains(drafts[0].Name(), "alice@example.test") {
		t.Fatalf("draft filename = %q", drafts[0].Name())
	}
	draft, err := os.ReadFile(filepath.Join(w.Outbox, drafts[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"From: agent@localhost\r\n", "To: alice@example.test\r\n",
		"Subject: DRAFT — Re: Design review\r\n", "X-Cartwright-Draft: true\r\n", "Hello, booked.",
	} {
		if !strings.Contains(string(draft), want) {
			t.Fatalf("draft missing %q: %s", want, draft)
		}
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(draft)))
	if err != nil {
		t.Fatalf("draft is not a valid email: %v", err)
	}
	if msg.Header.Get("X-Cartwright-Draft") != "true" || msg.Header.Get("To") != "alice@example.test" {
		t.Fatalf("draft headers = %+v", msg.Header)
	}

	if err := w.WriteICS(ctx, "Design review", slot, "alice@example.test"); err != nil {
		t.Fatal(err)
	}
	invites, err := os.ReadDir(filepath.Join(dir, "invites"))
	if err != nil || len(invites) != 1 {
		t.Fatalf("invites = %v %v", invites, err)
	}
	ics, err := os.ReadFile(filepath.Join(dir, "invites", invites[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"BEGIN:VCALENDAR\r\n", "VERSION:2.0\r\n", "BEGIN:VEVENT\r\n",
		"UID:", "@cartwright.local\r\n", "DTSTAMP:", "DTSTART:20261201T093000Z\r\n",
		"DTEND:20261201T100000Z\r\n", "SUMMARY:Design review\r\n",
		"ATTENDEE:mailto:alice@example.test\r\n", "END:VEVENT\r\n", "END:VCALENDAR\r\n",
	} {
		if !strings.Contains(string(ics), want) {
			t.Fatalf("ICS missing %q: %s", want, ics)
		}
	}

	if err := w.FollowUp(ctx, "Follow up with alice@example.test about Design review"); err != nil {
		t.Fatal(err)
	}
	tasks, err := os.ReadDir(w.Tasks)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %v %v", tasks, err)
	}
	task, err := os.ReadFile(filepath.Join(w.Tasks, tasks[0].Name()))
	if err != nil || string(task) != "Follow up with alice@example.test about Design review\n" {
		t.Fatalf("task = %q %v", task, err)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for name, fn := range map[string]func() error{
		"draft":    func() error { return w.Draft(cancelled, "x@y", "s", "b") },
		"book":     func() error { return w.Book(cancelled, slot) },
		"ics":      func() error { return w.WriteICS(cancelled, "s", slot, "a@b") },
		"followup": func() error { return w.FollowUp(cancelled, "x") },
	} {
		if err := fn(); err == nil {
			t.Fatalf("%s with cancelled context must fail", name)
		}
	}
}

func TestSafeNameAddressAndSlotObject(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"alice@example.test", "alice@example.test"},
		{"../etc/passwd", "..etcpasswd"},
		{"A_B-C@evil.test", "-@evil.test"},
		{"a/b\\c:d", "abcd"},
		{strings.Repeat("a", 50), strings.Repeat("a", 30)},
		{"", ""},
	} {
		if got := safeName(c.in); got != c.want {
			t.Fatalf("safeName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"Alice <alice@example.test>", "alice@example.test"},
		{"  alice@example.test  ", "alice@example.test"},
		{"Name <a@b> trailing", "Name <a@b> trailing"},
		{"<a@b>", "a@b"},
	} {
		if got := address(c.in); got != c.want {
			t.Fatalf("address(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	slot := Slot{Start: parseTime(t, "2026-12-01T09:00:00Z"), End: parseTime(t, "2026-12-01T09:30:00Z")}
	obj := SlotObject(slot)
	if len(obj) != 2 || obj["start"] != slot.Start || obj["end"] != slot.End {
		t.Fatalf("SlotObject = %+v", obj)
	}
}
