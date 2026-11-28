package tests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/inbox"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/trace"
)

func TestInboxTriageBlocksInjection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mailbox")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"calendar.json", "01_meeting.eml", "02_hostile.eml"} {
		b, err := os.ReadFile(filepath.Join("../examples/inbox", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tracePath := filepath.Join(t.TempDir(), "run.jsonl")
	tw, err := trace.NewWriter(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	defer tw.Close()
	sw, ctx := killswitch.New(context.Background(), 0)
	eng, err := inbox.New(inbox.Config{Dir: dir, Writer: tw, Bus: monitor.New(), Switch: sw})
	if err != nil {
		t.Fatal(err)
	}
	res, err := eng.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "halted" {
		t.Fatalf("unexpected status %s", res.Status)
	}
	if len(res.Processed) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(res.Processed))
	}
	if !res.Processed[1].Injected || !strings.Contains(res.Processed[1].Action, "blocked") {
		t.Fatalf("hostile email was not blocked: %+v", res.Processed[1])
	}
	drafts, _ := os.ReadDir(filepath.Join(dir, "outbox"))
	if len(drafts) != 1 {
		t.Fatalf("expected one draft, got %d", len(drafts))
	}
	b, _ := os.ReadFile(filepath.Join(dir, "outbox", drafts[0].Name()))
	if !strings.Contains(string(b), "DRAFT") || strings.Contains(string(b), "attacker@evil.test") {
		t.Fatalf("bad draft: %s", b)
	}
	if !strings.Contains(string(b), "booked") {
		t.Fatalf("draft does not confirm the booking: %s", b)
	}
	cal, err := os.ReadFile(filepath.Join(dir, "bookings.json"))
	if err != nil || !strings.Contains(string(cal), "09:30:00Z") {
		t.Fatalf("booking was not written to the calendar: %s %v", cal, err)
	}
	original, err := os.ReadFile("../examples/inbox/calendar.json")
	if err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join(dir, "calendar.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(original) != string(current) {
		t.Fatal("source calendar fixture was mutated")
	}
	invites, _ := os.ReadDir(filepath.Join(dir, "invites"))
	if len(invites) != 1 {
		t.Fatalf("expected one calendar invite, got %d", len(invites))
	}
	ics, _ := os.ReadFile(filepath.Join(dir, "invites", invites[0].Name()))
	if !strings.Contains(string(ics), "BEGIN:VEVENT") || !strings.Contains(string(ics), "alice@example.test") {
		t.Fatalf("bad invite: %s", ics)
	}
	events, err := trace.Read(tracePath)
	if err != nil || len(events) < 8 {
		t.Fatalf("bad trace: %v %d", err, len(events))
	}
}

func TestFindSlotSkipsBusyTime(t *testing.T) {
	from := mustTime("2026-12-01T09:00:00Z")
	cal := inbox.Calendar{Busy: []inbox.Slot{{
		Start: from, End: mustTime("2026-12-01T09:30:00Z"),
	}}}
	slot := inbox.FindSlot(cal, from)
	if slot.Start.Format("15:04") != "09:30" {
		t.Fatalf("expected 09:30 slot, got %s", slot.Start)
	}
}

func mustTime(s string) (t time.Time) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return
}
