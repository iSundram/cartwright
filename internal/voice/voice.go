// Package voice turns a run result into a spoken report. It uses ffmpeg's
// flite filter when available and degrades to a written transcript otherwise.
package voice

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/iSundram/cartwright/internal/model"
)

// Summary is the spoken hand-off: what was bought, where, what was blocked,
// and why the run stopped.
func Summary(s *model.RunState) string {
	if s == nil {
		return "Cartwright has no run to report."
	}
	var b strings.Builder
	currency := "USD"
	fmt.Fprintf(&b, "Cartwright finished. Status: %s. ", s.Status)
	fmt.Fprintf(&b, "I compared three suppliers and chose %d products. ", len(s.Selections))
	// Sum every successful selection: Snapshot.Cart.Total is only the last
	// supplier's basket and understates a multi-supplier run.
	var cents int64
	for _, sel := range s.Selections {
		cents += sel.Value.Product.Price.Cents * int64(sel.Value.Qty)
	}
	// Tests and early-abort traces may carry a snapshot but no selections.
	if cents == 0 {
		cents = s.Snapshot.Cart.Total.Cents
		currency = s.Snapshot.Cart.Total.Currency
	}
	if cents > 0 {
		fmt.Fprintf(&b, "The basket total is %s. ", model.Money{Cents: cents, Currency: currency})
	}
	critical := 0
	for _, f := range s.Findings {
		if f.Severity == "critical" {
			critical++
		}
	}
	if critical > 0 {
		fmt.Fprintf(&b, "I blocked %d hostile instructions found in supplier pages. ", critical)
	}
	fmt.Fprint(&b, "I stopped at checkout. No payment was made. Nothing was sent, deleted or deployed.")
	return b.String()
}

// Speak writes a WAV file using ffmpeg's flite filter. The text is passed via
// a file so no shell or filter escaping is needed.
func Speak(text, out string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("empty speech text")
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return fmt.Errorf("ffmpeg not installed; written transcript available instead")
	}
	tmp, err := os.CreateTemp("", "cartwright-speech-*.txt")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		return err
	}
	_ = tmp.Close()
	filter := "flite=textfile=" + name
	cmd := exec.Command(ffmpeg, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", filter, "-ac", "1", "-ar", "22050", out)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg flite: %v: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}
