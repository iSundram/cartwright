package tests

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/iSundram/cartwright/internal/trace"
)

// hardRunTrace produces a genuine, default-configuration trace through the
// CLI. replay --execute reconstructs such a trace from its recorded input
// path, so these traces are the fixture for the checks below.
func hardRunTrace(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "run.jsonl")
	out, err := cli("run", "--input", "examples/weekly_shop.txt", "--out", path,
		"--approval", filepath.Join(dir, "approval.json"))
	if err != nil {
		t.Fatalf("run failed: %v\n%s", err, out)
	}
	return path
}

// replayCmdHard runs replay through the CLI and returns its combined output
// and error separately so refusal messages can be asserted precisely.
func replayCmdHard(t *testing.T, path string) (string, error) {
	t.Helper()
	return cli("replay", "--execute", path)
}

// TestReplayExecuteRefusesUnverifiedTrace pins the certification boundary:
// replay --execute must not lend a forged or incomplete trace the authority
// of a successful re-execution when strict verification already rejects it.
func TestReplayExecuteRefusesUnverifiedTrace(t *testing.T) {
	dir := t.TempDir()

	bad := filepath.Join(dir, "unverified.jsonl")
	w, err := trace.NewWriter(bad)
	if err != nil {
		t.Fatal(err)
	}
	// Chain-valid, but missing halt/audit/contract and carrying a failed
	// contract verdict: verify.Invariants must reject it.
	if err := w.Emit(trace.Event{Type: "contract", Agent: "auditor", Detail: "FAIL: basket exceeds the spend cap"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	out, err := replayCmdHard(t, bad)
	if err == nil {
		t.Fatalf("replay --execute certified a trace that fails strict verification:\n%s", out)
	}
	if !strings.Contains(out, "strict verification") {
		t.Fatalf("refusal did not identify the verification failure:\n%s", out)
	}
	if strings.Contains(out, "replay verified") {
		t.Fatalf("refusal still printed a certification:\n%s", out)
	}

	// Positive control: a real run is still certified.
	valid := hardRunTrace(t, dir)
	out, err = replayCmdHard(t, valid)
	if err != nil {
		t.Fatalf("replay --execute rejected a valid trace: %v\n%s", err, out)
	}
	if !strings.Contains(out, "replay verified") {
		t.Fatalf("valid replay was not certified:\n%s", out)
	}
}

// TestReplayDigestCoversAudit pins the digest's completeness. Rewriting an
// audit verdict must change the replay digest even though the strict
// invariants (which only require "status=halted") still pass.
func TestReplayDigestCoversAudit(t *testing.T) {
	dir := t.TempDir()
	original := hardRunTrace(t, dir)

	rewrite := func(dst string, mutate func(*trace.Event)) {
		t.Helper()
		events, err := trace.Read(original)
		if err != nil {
			t.Fatal(err)
		}
		w, err := trace.NewWriter(dst)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range events {
			mutate(&e)
			if err := w.Emit(e); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// Re-emitting the identical events yields an identical digest. This
	// controls for timestamp/chain differences introduced by the rewrite.
	control := filepath.Join(dir, "control.jsonl")
	rewrite(control, func(*trace.Event) {})
	out, err := replayCmdHard(t, control)
	if err != nil {
		t.Fatalf("unchanged rewrite failed replay: %v\n%s", err, out)
	}
	if !strings.Contains(out, "replay verified") {
		t.Fatalf("unchanged rewrite was not certified:\n%s", out)
	}

	tampered := filepath.Join(dir, "forged-audit.jsonl")
	rewrite(tampered, func(e *trace.Event) {
		if e.Type == "audit" {
			e.Detail += " tampered=1"
		}
	})
	if out, err := cli("verify", "--strict", tampered); err != nil {
		t.Fatalf("audit edit unexpectedly broke strict verification: %v\n%s", err, out)
	}
	out, err = replayCmdHard(t, tampered)
	if err == nil {
		t.Fatalf("replay certified a trace with a forged audit verdict:\n%s", out)
	}
	if !strings.Contains(out, "replay mismatch") {
		t.Fatalf("replay did not report a digest mismatch:\n%s", out)
	}
}

func hardFreeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// TestLabInvalidTriggersStopWatchdogs exercises the production lab runner
// over its real /api/run endpoint. An invalid trigger fails validation before
// the engine can halt the per-run switch; the watchdog must still be stopped
// on that early error path instead of accumulating one goroutine per request.
func TestLabInvalidTriggersStopWatchdogs(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "cartwright")
	build := exec.Command("go", "build", "-o", bin, "./cmd/cartwright")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}

	addr := hardFreeAddr(t)
	base := "http://" + addr
	var stderr bytes.Buffer
	cmd := exec.Command(bin, "lab", "--addr", addr)
	cmd.Stdout = io.Discard
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Timeout: time.Second}
	ready := false
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		resp, err := client.Get(base + "/metrics")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			ready = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatal("lab dashboard did not start")
	}

	const badRuns = 5
	for i := 0; i < badRuns; i++ {
		resp, err := client.Post(base+"/api/run", "application/json",
			strings.NewReader(`{"trigger":"/definitely/not/a/trigger.txt","world":"sim"}`))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusConflict {
			t.Fatalf("invalid run %d rejected with %d", i, resp.StatusCode)
		}
	}
	// /api/run answers before its async runner finishes; let the failed
	// validations unwind and their deferred halts run.
	time.Sleep(300 * time.Millisecond)

	if err := cmd.Process.Signal(syscall.SIGQUIT); err != nil {
		t.Fatalf("could not request goroutine dump: %v", err)
	}
	_ = cmd.Wait() // SIGQUIT exits non-zero; the dump is what matters.

	dump := stderr.String()
	if frames := strings.Count(dump, "killswitch.(*Switch).watchDog"); frames != 0 {
		t.Fatalf("%d watchdog goroutines leaked after %d invalid /api/run triggers:\n%s",
			frames, badRuns, dump)
	}
}
