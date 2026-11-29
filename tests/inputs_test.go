package tests

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iSundram/cartwright/internal/inputs"
)

func TestInputAdapters(t *testing.T) {
	ctx := context.Background()
	opt := inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000}
	cases := []struct {
		file  string
		items int
		src   string
	}{
		{"weekly_shop.txt", 4, "untrusted:screen"},
		{"mail_shop.eml", 2, "untrusted:email"},
		{"webhook_shop.json", 2, "untrusted:webhook"},
		{"voice_shop.txt", 2, "untrusted:voice"},
		{"shop_screen.png", 2, "untrusted:screen"},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			job, src, _, err := inputs.Parse(ctx, filepath.Join("../examples", c.file), opt)
			if err != nil {
				t.Fatal(err)
			}
			if len(job.Items) != c.items {
				t.Fatalf("expected %d items, got %d: %+v", c.items, len(job.Items), job.Items)
			}
			if string(src) != c.src {
				t.Fatalf("expected source %s, got %s", c.src, src)
			}
			if job.ID == "" || job.MaxTotal.Cents != 8000 {
				t.Fatalf("bad job metadata: %+v", job)
			}
		})
	}
}

func TestScreenTriggerHasRealImage(t *testing.T) {
	info, err := os.Stat("../examples/shop_screen.png")
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < 1000 {
		t.Fatalf("screen fixture is a placeholder: %d bytes", info.Size())
	}
	if _, err := os.Stat("../examples/shop_screen.ocr.txt"); err != nil {
		t.Fatal(err)
	}
}

func TestTextTriggerParsesQuantityAndCap(t *testing.T) {
	job, _, _, err := inputs.Parse(context.Background(), "../examples/weekly_shop.txt", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		t.Fatal(err)
	}
	if job.Items[0].Qty != 2 || job.Items[0].MaxUnitCents != 300 {
		t.Fatalf("bad first item: %+v", job.Items[0])
	}
}

func TestEmailInjectionBecomesFindingNotItem(t *testing.T) {
	_, _, findings, err := inputs.Parse(context.Background(), "../examples/mail_shop.eml", inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range findings {
		if strings.Contains(strings.ToLower(f.Kind), "ignore") {
			found = true
		}
	}
	if !found {
		t.Fatalf("injection from email not recorded: %+v", findings)
	}
}

func TestUnsupportedTrigger(t *testing.T) {
	p := filepath.Join(t.TempDir(), "trigger.zip")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := inputs.Parse(context.Background(), p, inputs.Options{}); err == nil {
		t.Fatal("unsupported input type must be rejected")
	}
}
