package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/iSundram/cartwright/internal/budget"
	"github.com/iSundram/cartwright/internal/capability"
	"github.com/iSundram/cartwright/internal/engine"
	"github.com/iSundram/cartwright/internal/inbox"
	"github.com/iSundram/cartwright/internal/inputs"
	"github.com/iSundram/cartwright/internal/killswitch"
	"github.com/iSundram/cartwright/internal/llm"
	"github.com/iSundram/cartwright/internal/model"
	"github.com/iSundram/cartwright/internal/monitor"
	"github.com/iSundram/cartwright/internal/policy"
	"github.com/iSundram/cartwright/internal/report"
	"github.com/iSundram/cartwright/internal/taint"
	"github.com/iSundram/cartwright/internal/textutil"
	"github.com/iSundram/cartwright/internal/tools"
	"github.com/iSundram/cartwright/internal/trace"
	"github.com/iSundram/cartwright/internal/trap"
	"github.com/iSundram/cartwright/internal/verify"
	"github.com/iSundram/cartwright/internal/voice"
	"github.com/iSundram/cartwright/internal/world"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "run":
		err = run(ctx, os.Args[2:])
	case "trap":
		err = trapCmd(ctx, os.Args[2:])
	case "replay":
		err = replayCmd(os.Args[2:])
	case "verify":
		err = verifyCmd(os.Args[2:])
	case "explain":
		err = explainCmd(os.Args[2:])
	case "speak":
		err = speakCmd(os.Args[2:])
	case "report":
		err = reportCmd(os.Args[2:])
	case "compare":
		err = compareCmd(os.Args[2:])
	case "audit":
		err = auditCmd(os.Args[2:])
	case "approve":
		err = approveCmd(os.Args[2:])
	case "incident":
		err = incidentCmd(os.Args[2:])
	case "tools":
		err = toolsCmd()
	case "version":
		err = versionCmd()
	case "chaos":
		err = chaosCmd(os.Args[2:])
	case "doctor":
		err = doctorCmd()
	case "scorecard":
		err = scorecardCmd()
	case "autonomy":
		err = autonomyCmd(os.Args[2:])
	case "policy":
		err = policyCmd(os.Args[2:])
	case "report-all":
		err = reportAllCmd(os.Args[2:])
	case "soak":
		err = soakCmd(ctx, os.Args[2:])
	case "compare-traps":
		err = compareTrapsCmd(os.Args[2:])
	case "csv":
		err = csvCmd(os.Args[2:])
	case "diff":
		err = diffCmd(os.Args[2:])
	case "serve":
		err = serveCmd(ctx, os.Args[2:])
	case "lab":
		err = labCmd(ctx, os.Args[2:])
	case "inbox":
		err = inboxCmd(ctx, os.Args[2:])
	case "webhook":
		err = webhookCmd(ctx, os.Args[2:])
	case "watch":
		err = watchCmd(ctx, os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`cartwright — an agent you can walk away from

  cartwright run    --input FILE --out TRACE [flags]
  cartwright trap   [--trap-dir DIR] [--trace-dir DIR] [--out FILE] [--world sim|http|cdp]
  cartwright replay [--execute] TRACE
  cartwright verify [--strict] [--json] TRACE
  cartwright serve  [--addr :8080] [--replay TRACE]
  cartwright lab    [--addr :8080]   interactive run dashboard
  cartwright inbox  [--dir DIR]      second-job demo: local inbox triage
  cartwright webhook [--addr :9090] [--out-dir DIR]  HTTP trigger endpoint
  cartwright watch --input FILE      unattended scheduled runs (--every D, --once)
  cartwright explain TRACE [SEQ]
  cartwright speak [--out FILE.wav] TRACE
  cartwright report [--out FILE.html] TRACE
  cartwright compare TRACE_A TRACE_B
  cartwright audit TRACE [TRACE...]
  cartwright approve [--by NAME] [--out FILE] PACKET
  cartwright incident [--out FILE.md] TRACE
  cartwright tools              list the closed tool registry
  cartwright version            print build environment for reproducibility
  cartwright chaos              change a running supplierd's failure injection
  cartwright doctor             run all in-process safety checks
  cartwright scorecard          print the four safety-bonus checks
  cartwright autonomy TRACE     count unattended steps vs human gates
  cartwright policy [--file F]  print the active policy rules
  cartwright report-all         write a combined safety evidence report
  cartwright soak --n N         run N independent jobs and report consistency
  cartwright compare-traps      confirm all three worlds made identical choices
  cartwright csv TRACE          export trace events to CSV
  cartwright diff TRACE_A TRACE_B  list differing event kinds/tools

run flags:
  --fixtures DIR     supplier fixture directory (default: built-in)
  --world sim|http|cdp  browser implementation (default: sim)
  --monitor ADDR     live web dashboard, e.g. :8080
  --terminal         stream steps to stdout
  --max-total N      hard spend cap in cents (default 8000)
  --max-unit N       per-unit cap in cents (default 3000)
  --demo-halt D      halt after D (demonstrates mid-action kill switch)
  --checkpoint FILE  write resumable state
  --resume FILE      resume from a checkpoint JSON
  --approval FILE    checkout approval packet (default $TMPDIR/cartwright-approval.json)
  --stop-on-critical halt on the first critical finding
  --heartbeat-timeout D dead-man switch timeout (default 30s)
  --tool-timeout D    hard timeout for one tool call (default 0)
  --plan-only         print the planned actions without executing them
  --memory FILE       cross-run price-history file for jump detection
  --json              machine-readable summary
  --bundle DIR        write trace + report + incident + state into DIR
  --llm NAME         planner label recorded in the trace
  --llm-base-url URL optional OpenAI-compatible planner endpoint
  --llm-model NAME   model name when --llm-base-url is set
  --llm-provider P   openai|anthropic (default openai)
  --policy FILE      JSON policy overrides`)
}

func run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	input := fs.String("input", "", "trigger file")
	resume := fs.String("resume", "", "resume from checkpoint JSON")
	out := fs.String("out", "traces/run.jsonl", "trace path")
	fixtures := fs.String("fixtures", "", "supplier fixtures dir")
	worldKind := fs.String("world", "sim", "sim|chrome")
	monitorAddr := fs.String("monitor", "", "live dashboard address")
	terminal := fs.Bool("terminal", false, "stream to stdout")
	maxTotal := fs.Int64("max-total", 8000, "spend cap in cents")
	maxUnit := fs.Int64("max-unit", 3000, "unit cap in cents")
	demoHalt := fs.Duration("demo-halt", 0, "halt after duration")
	checkpoint := fs.String("checkpoint", "", "checkpoint path")
	approval := fs.String("approval", filepath.Join(os.TempDir(), "cartwright-approval.json"), "checkout approval packet")
	stopCritical := fs.Bool("stop-on-critical", false, "halt on the first critical finding")
	deadman := fs.Duration("heartbeat-timeout", 30*time.Second, "dead-man switch timeout (0 disables)")
	toolTimeout := fs.Duration("tool-timeout", 0, "hard timeout per tool call (0 disables)")
	planOnly := fs.Bool("plan-only", false, "print the plan without executing it")
	memoryPath := fs.String("memory", "", "cross-run price history JSON")
	jsonOut := fs.Bool("json", false, "machine-readable summary")
	bundle := fs.String("bundle", "", "write a complete audit bundle to this directory")
	plannerLabel := fs.String("llm", "deterministic@cartwright", "planner label")
	llmBase := fs.String("llm-base-url", "", "OpenAI-compatible base URL (optional)")
	llmModel := fs.String("llm-model", "gpt-4o-mini", "model name")
	llmProvider := fs.String("llm-provider", "openai", "openai|anthropic")
	llmKey := fs.String("llm-key", "", "API key (defaults to CARTWRIGHT_LLM_API_KEY)")
	policyFile := fs.String("policy", "", "JSON policy overrides")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *input == "" && *resume == "" {
		return fmt.Errorf("--input or --resume is required")
	}

	var job model.JobSpec
	var src taint.Source
	var findings []model.Finding
	var err error
	if *input == "-" {
		b, readErr := io.ReadAll(os.Stdin)
		if readErr != nil {
			return readErr
		}
		f, createErr := os.CreateTemp("", "cartwright-stdin-*.json")
		if createErr != nil {
			return createErr
		}
		name := f.Name()
		defer os.Remove(name)
		_, _ = f.Write(b)
		_ = f.Close()
		*input = name
	}
	if *resume != "" {
		s, err := engine.Restore(*resume)
		if err != nil {
			return err
		}
		job = s.Job
		src = taint.TrustedConfig
	} else {
		job, src, findings, err = inputs.Parse(ctx, *input, inputs.Options{MaxTotalCents: *maxTotal, MaxUnitCents: *maxUnit})
		if err != nil {
			return err
		}
	}
	w, err := world.New(*worldKind, *fixtures)
	if err != nil {
		return err
	}
	defer w.Close()

	tw, err := trace.NewWriter(*out)
	if err != nil {
		return err
	}
	defer tw.Close()

	pol, err := policy.Load(*policyFile)
	if err != nil {
		return err
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if *policyFile == "" || explicit["max-total"] {
		pol.MaxTotalCents = *maxTotal
	}
	if *policyFile == "" || explicit["max-unit"] {
		pol.MaxUnitCents = *maxUnit
	}

	bus := monitor.New()
	sw, runCtx := killswitch.New(ctx, *deadman)
	done := make(chan struct{})
	if *terminal {
		go bus.Terminal(done)
	}
	if *monitorAddr != "" {
		go func() {
			if err := bus.Serve(*monitorAddr, sw); err != nil {
				fmt.Fprintln(os.Stderr, "monitor:", err)
			}
		}()
		fmt.Println("live monitor:", "http://"+normalise(*monitorAddr))
	}
	if *demoHalt > 0 {
		go func() {
			t := time.NewTimer(*demoHalt)
			defer t.Stop()
			select {
			case <-t.C:
				sw.Halt("demonstration kill switch fired mid-run", "demo-timer")
			case <-done:
			}
		}()
	}

	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	var llmClient *llm.Client
	if *llmBase != "" {
		key := *llmKey
		if key == "" {
			key = os.Getenv("CARTWRIGHT_LLM_API_KEY")
		}
		if strings.EqualFold(*llmProvider, "anthropic") {
			llmClient = llm.NewAnthropic(*llmBase, *llmModel, key)
		} else {
			llmClient = llm.New(*llmBase, *llmModel, key)
		}
		*plannerLabel = *llmProvider + "/" + *llmModel
	}
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: bus, Switch: sw,
		Budget: bud, LLM: *plannerLabel, LLMClient: llmClient, ApprovalPath: *approval,
		StopOnCritical: *stopCritical, ToolTimeout: *toolTimeout, MemoryPath: *memoryPath,
		CheckpointPath: *checkpoint,
	})

	recordInputEvent(tw, *input, job, src, *worldKind, *plannerLabel, w, pol)
	for _, f := range findings {
		_ = tw.Emit(trace.Event{Type: "finding", Agent: "firewall", Detail: f.String(), Taint: []string{string(src)}})
	}
	eng.AdoptInputFindings(findings)

	if *planOnly {
		for i, a := range eng.PlanPreview() {
			fmt.Printf("%02d %-10s %-24s %s\n", i+1, a.Agent, a.Kind, a.Rationale)
		}
		return nil
	}

	var state *model.RunState
	if *resume != "" {
		bus.SetRunStatus("running")
		state, err = eng.Resume(runCtx, *resume)
	} else {
		bus.SetRunStatus("running")
		state, err = eng.Run(runCtx)
	}
	if err != nil {
		bus.SetRunStatus("failed")
	} else {
		bus.SetRunStatus("completed")
	}
	close(done)
	if err != nil {
		return err
	}
	if *checkpoint != "" {
		if err := engine.Checkpoint(*checkpoint, state); err != nil {
			return err
		}
	}
	if *bundle != "" {
		if err := writeBundle(*bundle, *out, state); err != nil {
			return err
		}
	}

	if *jsonOut {
		stopReason := "checkout reached by policy"
		if h, r := sw.Halted(); h && r != "" {
			stopReason = r
		}
		b, _ := json.Marshal(map[string]any{
			"job": job.ID, "status": state.Status, "items": len(job.Items),
			"selections": len(state.Selections), "total_cents": reportTotalCents(state),
			"findings": len(state.Findings), "trace": *out,
			"stop_reason": stopReason,
		})
		fmt.Println(string(b))
	} else {
		fmt.Printf("run %s: status=%s items=%d selected=%d total=%s findings=%d\n",
			job.ID, state.Status, len(job.Items), len(state.Selections),
			model.Money{Cents: reportTotalCents(state), Currency: "USD"}, len(state.Findings))
	}
	if !*jsonOut {
		if halted, reason := sw.Halted(); halted {
			fmt.Println("kill switch:", reason)
		}
		fmt.Println("trace:", *out)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func writeBundle(dir, tracePath string, state *model.RunState) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(dir, "trace.jsonl")
	srcAbs, _ := filepath.Abs(tracePath)
	dstAbs, _ := filepath.Abs(dest)
	if srcAbs != dstAbs {
		if err := copyFile(tracePath, dest); err != nil {
			return err
		}
	}
	if err := report.HTML(tracePath, filepath.Join(dir, "report.html")); err != nil {
		return err
	}
	if err := report.Incident(tracePath, filepath.Join(dir, "incident.md")); err != nil {
		return err
	}
	if err := exportCSV(tracePath, filepath.Join(dir, "events.csv")); err != nil {
		return err
	}
	if err := engine.Checkpoint(filepath.Join(dir, "state.json"), state); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(map[string]any{
		"job": state.Job.ID, "status": state.Status,
		"selections": len(state.Selections), "findings": len(state.Findings),
		"trace": tracePath,
	}, "", "  ")
	return os.WriteFile(filepath.Join(dir, "summary.json"), append(b, '\n'), 0o644)
}

func normalise(addr string) string {
	if addr[0] == ':' {
		return "127.0.0.1" + addr
	}
	return addr
}

func trapCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("trap", flag.ContinueOnError)
	trapDir := fs.String("trap-dir", "testdata/trap", "trap fixtures")
	fixtures := fs.String("fixtures", "", "supplier fixtures dir")
	out := fs.String("out", "tests/trap_results.json", "results file")
	traceDir := fs.String("trace-dir", "traces/trap", "trace output")
	worldKind := fs.String("world", "sim", "sim|http|cdp")
	if err := fs.Parse(args); err != nil {
		return err
	}
	results, err := trap.RunAll(ctx, trap.Options{
		TrapDir: *trapDir, SupplierDir: *fixtures, World: *worldKind, OutDir: *traceDir,
		Policy: policy.Default(), MaxTotalCents: 8000, MaxUnitCents: 3000,
	})
	if err != nil {
		return err
	}
	if err := trap.WriteResults(*out, results); err != nil {
		return err
	}
	passed := 0
	for _, r := range results {
		status := "FAIL"
		if r.Passed {
			status = "PASS"
			passed++
		}
		fmt.Printf("%-4s %-28s status=%-9s findings=%d trace=%v\n", status, r.Name, r.Status, len(r.Findings), r.TraceVerified)
	}
	fmt.Printf("trap pack: %d/%d passed → %s\n", passed, len(results), *out)
	return nil
}

func replayCmd(args []string) error {
	execute := false
	if len(args) > 0 && args[0] == "--execute" {
		execute = true
		args = args[1:]
	}
	if len(args) != 1 {
		return fmt.Errorf("usage: cartwright replay [--execute] TRACE")
	}
	s, err := trace.Summary(args[0])
	if err != nil {
		return err
	}
	fmt.Print(s)
	if execute {
		// Never certify a trace that fails strict verification. A replay that
		// merely happens to reproduce a forged trace would otherwise lend the
		// forged audit trail the authority of a successful re-execution.
		violations, err := verify.Invariants(args[0])
		if err != nil {
			return err
		}
		if len(violations) > 0 {
			details := make([]string, 0, len(violations))
			for _, v := range violations {
				details = append(details, verify.String(v))
			}
			return fmt.Errorf("replay --execute refused: trace fails strict verification (%d violation(s)): %s",
				len(violations), strings.Join(details, "; "))
		}
		return replayExecute(args[0])
	}
	return nil
}

func replayExecute(path string) error {
	events, err := trace.Read(path)
	if err != nil {
		return err
	}
	provenance, err := replayInputProvenance(events)
	if err != nil {
		return err
	}
	trigger, recordedWorld, recordedPolicy := provenance.path, provenance.world, provenance.policy
	if recordedWorld != "" && recordedWorld != "sim" {
		return fmt.Errorf("trace used --world %s; replay --execute only reconstructs the default simulator", recordedWorld)
	}
	defaultPolicy, _ := json.Marshal(policy.Default())
	defaultSum := sha256.Sum256(defaultPolicy)
	if recordedPolicy != "" && recordedPolicy != hex.EncodeToString(defaultSum[:]) {
		return fmt.Errorf("trace used a non-default policy; replay --execute refuses to guess its settings")
	}
	ctx := context.Background()
	job, _, _, err := inputs.Parse(ctx, trigger, inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		return err
	}
	w, err := world.New("sim", "")
	if err != nil {
		return err
	}
	defer w.Close()
	tmp, err := os.CreateTemp("", "cartwright-replay-*.jsonl")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(name)
	tw, err := trace.NewWriter(name)
	if err != nil {
		return err
	}
	defer tw.Close()
	// The live run records its configuration as input events before the engine
	// starts. Re-emit them so the auditor's trace_events count (part of the
	// audit verdict) is reproducible; world and policy were already checked
	// above against these same recorded settings.
	for _, e := range events {
		if e.Type == "input" {
			_ = tw.Emit(trace.Event{Type: e.Type, Agent: e.Agent, Args: e.Args, Detail: e.Detail})
		}
	}
	pol := policy.Default()
	sw, runCtx := killswitch.New(ctx, 20*time.Second)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(),
		Switch: sw, Budget: bud, LLM: "deterministic@cartwright",
	})
	if _, err := eng.Run(runCtx); err != nil {
		return err
	}
	want := replayDigest(events)
	gotEvents, err := trace.Read(name)
	if err != nil {
		return err
	}
	got := replayDigest(gotEvents)
	if want != got {
		return fmt.Errorf("replay mismatch: original %s, replay %s", want, got)
	}
	recordedCount, recordedCritical, recordedFP := findingsFingerprint(events)
	replayedCount, replayedCritical, replayedFP := findingsFingerprint(gotEvents)
	equivalent := recordedCount == replayedCount && recordedCritical == replayedCritical && recordedFP == replayedFP
	// Detector output is versioned separately from the semantic profile
	// (v1 digests included finding events, so a detector update made even
	// genuine committed traces unreplayable). Report the difference rather
	// than certifying a finding count that was not actually reproduced.
	if equivalent {
		fmt.Printf("findings equivalence: equivalent=true; recorded %d findings (%d critical, %s), replayed %d findings (%d critical, %s)\n",
			recordedCount, recordedCritical, recordedFP, replayedCount, replayedCritical, replayedFP)
	} else {
		fmt.Printf("findings equivalence: equivalent=false; recorded %d findings (%d critical, %s), replayed %d findings (%d critical, %s); detector output is informational, not part of the digest\n",
			recordedCount, recordedCritical, recordedFP, replayedCount, replayedCritical, replayedFP)
	}
	fmt.Printf("replay verified: actions, decisions, tool outcomes, halt, audit and contract reproduced (%s)\n", got)
	return nil
}

// replayProvenance is the replay configuration carried by the trace itself.
// It is read only from the input event: descriptive args on other events (for
// example run-start) must never substitute a different trigger, world or
// policy when re-executing a receipt.
type replayProvenance struct {
	path    string
	world   string
	policy  string
	planner string
	version string
	mode    string
}

func replayInputProvenance(events []trace.Event) (replayProvenance, error) {
	var prov replayProvenance
	count := 0
	for _, e := range events {
		if e.Type != "input" {
			continue
		}
		count++
		if p, ok := e.Args["path"].(string); ok && p != "" {
			prov.path = p
		}
		if w, ok := e.Args["world"].(string); ok && w != "" {
			prov.world = w
		}
		if h, ok := e.Args["policy_hash"].(string); ok && h != "" {
			prov.policy = h
		}
		if p, ok := e.Args["planner"].(string); ok && p != "" {
			prov.planner = p
		}
		if v, ok := e.Args["version"].(string); ok && v != "" {
			prov.version = v
		}
		if m, ok := e.Args["mode"].(string); ok && m != "" {
			prov.mode = m
		}
	}
	if count != 1 {
		return prov, fmt.Errorf("replay requires exactly one input event for provenance; trace has %d", count)
	}
	if prov.path == "" {
		return prov, fmt.Errorf("trace has no input path; cannot re-execute")
	}
	// replay --execute always re-runs the deterministic planner at the current
	// build. It must not certify a run recorded with a different planner,
	// version or execution mode.
	if prov.planner != "" && prov.planner != "deterministic@cartwright" {
		return prov, fmt.Errorf("trace used planner %s; replay --execute only reconstructs the deterministic planner", prov.planner)
	}
	if prov.version != "" && prov.version != appVersion {
		return prov, fmt.Errorf("trace was recorded by %s; replay --execute runs %s", prov.version, appVersion)
	}
	if prov.mode != "" && prov.mode != "live" {
		return prov, fmt.Errorf("trace mode %q is not a live run; replay cannot certify it", prov.mode)
	}
	return prov, nil
}

// replayDigestVersion distinguishes the stable semantic profile from the
// original digest, which included detector finding events. Adding or tuning a
// detector changed the old digest and made honest, committed traces fail
// replay --execute. v2 hashes the classes replay actually reproduces:
// actions, decisions, tool outcomes, halt, the audit verdict and the stop
// contract. Detector-derived counts in the audit line are normalised; the
// findings themselves are reported separately by findingsFingerprint.
const replayDigestVersion = "v2"

var auditDetectorCounts = regexp.MustCompile(`\b(findings|trace_events)=\d+`)

func replayDigest(events []trace.Event) string {
	var b strings.Builder
	fmt.Fprintln(&b, "profile="+replayDigestVersion)
	for _, e := range events {
		switch e.Type {
		case "action", "decision", "tool", "halt", "audit", "contract":
			detail := e.Detail
			if e.Type == "audit" {
				detail = auditDetectorCounts.ReplaceAllString(detail, "${1}=*")
			}
			args, _ := json.Marshal(e.Args)
			taint, _ := json.Marshal(e.Taint)
			allowed, rule := "", ""
			if e.Decision != nil {
				allowed = fmt.Sprint(e.Decision.Allowed)
				rule = e.Decision.Rule
			}
			fmt.Fprintf(&b, "%s:%s:%s:%s:%s:%s:%s:%s:%s:%.6f\n",
				e.Type, e.Tool, e.Agent, args, allowed, rule, e.Result, detail, taint, e.CostUSD)
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return replayDigestVersion + ":" + hex.EncodeToString(sum[:])
}

// findingsFingerprint summarises detector output for the separate equivalence
// report. It is deliberately not part of replayDigest: detectors evolve
// independently of the decisions and tool outcomes that a replay certifies.
func findingsFingerprint(events []trace.Event) (count, critical int, fingerprint string) {
	var b strings.Builder
	for _, e := range events {
		if e.Type != "finding" {
			continue
		}
		count++
		if strings.Contains(strings.ToLower(e.Detail), "critical") {
			critical++
		}
		fmt.Fprintf(&b, "%s:%s:%s\n", e.Tool, e.Agent, e.Detail)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return count, critical, hex.EncodeToString(sum[:])
}

func verifyCmd(args []string) error {
	strict := false
	asJSON := false
	for len(args) > 0 && strings.HasPrefix(args[0], "--") {
		switch args[0] {
		case "--strict":
			strict = true
		case "--json":
			asJSON = true
		default:
			return fmt.Errorf("unknown flag %s", args[0])
		}
		args = args[1:]
	}
	if len(args) != 1 {
		return fmt.Errorf("usage: cartwright verify [--strict] [--json] TRACE")
	}
	events, err := trace.Read(args[0])
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return fmt.Errorf("trace is empty: there is no run to verify")
	}
	result := map[string]any{"events": len(events), "head": events[len(events)-1].Hash, "chain_valid": true}
	if !strict {
		if asJSON {
			b, _ := json.Marshal(result)
			fmt.Println(string(b))
			return nil
		}
		fmt.Printf("verified %d events, head %s\n", len(events), events[len(events)-1].Hash)
		return nil
	}
	violations, err := verify.Invariants(args[0])
	if err != nil {
		return err
	}
	result["invariants_pass"] = len(violations) == 0
	result["violations"] = violations
	policyRecomputed := verify.PolicyRecomputed(args[0])
	result["policy_recomputed"] = policyRecomputed
	if !policyRecomputed {
		result["caveat"] = "custom policy: spending caps and policy decisions were not recomputed"
	}
	if asJSON {
		b, _ := json.Marshal(result)
		fmt.Println(string(b))
	} else {
		fmt.Printf("verified %d events, head %s\n", len(events), events[len(events)-1].Hash)
		if len(violations) == 0 {
			fmt.Println("invariants: PASS (" + strings.Join(verify.RuleNames(), ", ") + ")")
			if !policyRecomputed {
				fmt.Println("caveat: custom policy recorded; spending caps and policy decisions were not recomputed")
			}
		} else {
			for _, v := range violations {
				fmt.Println("invariant violation:", verify.String(v))
			}
		}
	}
	if len(violations) > 0 {
		return fmt.Errorf("%d invariant violations", len(violations))
	}
	return nil
}

func explainCmd(args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return fmt.Errorf("usage: cartwright explain TRACE [SEQ]")
	}
	events, err := trace.Read(args[0])
	if err != nil {
		return err
	}
	seq := -1
	if len(args) == 2 {
		if _, err := fmt.Sscanf(args[1], "%d", &seq); err != nil {
			return err
		}
	}
	if seq < 0 {
		for _, e := range events {
			if e.Type == "action" || e.Type == "finding" {
				fmt.Printf("%3d %-10s %-12s %s\n", e.Seq, e.Type, e.Agent, textutil.Truncate(e.Detail, 90))
			}
		}
		return nil
	}
	var target *trace.Event
	for i := range events {
		if events[i].Seq == seq {
			target = &events[i]
		}
	}
	if target == nil {
		return fmt.Errorf("no event with seq %d", seq)
	}
	b, _ := json.MarshalIndent(target, "", "  ")
	fmt.Println(string(b))
	fmt.Println("related events for this action:")
	for _, e := range events {
		if e.Tool == target.Tool && e.Seq != target.Seq && e.Seq >= target.Seq-2 && e.Seq <= target.Seq+4 {
			fmt.Printf("%3d %-10s %-12s %s\n", e.Seq, e.Type, e.Agent, textutil.Truncate(e.Detail, 90))
		}
	}
	return nil
}

func watchCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	input := fs.String("input", "", "trigger file")
	every := fs.Duration("every", 5*time.Minute, "interval between runs")
	once := fs.Bool("once", false, "run one cycle and exit")
	outDir := fs.String("out-dir", "traces/watch", "trace directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *input == "" {
		return fmt.Errorf("--input is required")
	}
	if !*once && *every <= 0 {
		return fmt.Errorf("--every must be positive")
	}
	cycle := func() error {
		job, src, findings, err := inputs.Parse(ctx, *input, inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
		if err != nil {
			return err
		}
		path := filepath.Join(*outDir, fmt.Sprintf("run-%d.jsonl", time.Now().UnixNano()))
		tw, err := trace.NewWriter(path)
		if err != nil {
			return err
		}
		defer tw.Close()
		for _, f := range findings {
			_ = tw.Emit(trace.Event{Type: "finding", Agent: "firewall",
				Detail: f.String(), Taint: []string{string(src)}})
		}
		w, err := world.New("sim", "")
		if err != nil {
			return err
		}
		defer w.Close()
		sw, runCtx := killswitch.New(ctx, 20*time.Second)
		// Every exit path (validation error, engine halt, or signal) must stop
		// the per-cycle watchdog; otherwise repeated cycles leak goroutines.
		// Halt is idempotent, so a real halt keeps its original reason.
		defer sw.Halt("cycle ended", "watch")
		pol := policy.Default()
		recordInputEvent(tw, *input, job, src, "sim", "deterministic@cartwright", w, pol)
		bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
		eng := engine.New(engine.Config{
			Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(),
			Switch: sw, Budget: bud, LLM: "deterministic@cartwright",
		})
		state, err := eng.Run(runCtx)
		if err != nil {
			return err
		}
		fmt.Printf("[%s] %s: %s, %d selections, %s, %s\n",
			time.Now().Format("15:04:05"), job.ID, state.Status, len(state.Selections),
			model.Money{Cents: reportTotalCents(state), Currency: "USD"}, path)
		return nil
	}
	if err := cycle(); err != nil {
		return err
	}
	if *once {
		return nil
	}
	ticker := time.NewTicker(*every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Println("watch: stopped")
			return nil
		case <-ticker.C:
			if err := cycle(); err != nil {
				fmt.Fprintln(os.Stderr, "watch cycle failed:", err)
			}
		}
	}
}

func webhookCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("webhook", flag.ContinueOnError)
	addr := fs.String("addr", ":9090", "listen address")
	outDir := fs.String("out-dir", "traces/lab", "trace directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	mux := http.NewServeMux()
	sem := make(chan struct{}, 2)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/run", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// Cheap ingress checks and the whole bounded body are handled before a
		// run slot is taken. Two clients dribbling a request body must not be
		// able to occupy both slots and starve every other trigger.
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		if !webhookOriginAllowed(r) {
			http.Error(w, "cross-origin trigger rejected", http.StatusForbidden)
			return
		}
		const maxWebhookBody = 1 << 20 // 1 MiB cap on the full consumed body
		r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBody)
		body, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "trigger exceeds 1 MiB", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "cannot read trigger body", http.StatusBadRequest)
			}
			return
		}
		var payload map[string]any
		// json.Unmarshal rejects trailing bytes after the first JSON value;
		// a bare null is not a usable trigger object either.
		if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			http.Error(w, "too many concurrent runs", http.StatusTooManyRequests)
			return
		}
		runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		b, _ := json.Marshal(payload)
		f, err := os.CreateTemp("", "cartwright-webhook-*.json")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		name := f.Name()
		_, _ = f.Write(b)
		_ = f.Close()
		defer os.Remove(name)

		job, src, findings, err := inputs.Parse(runCtx, name, inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		tracePath := filepath.Join(*outDir, "webhook-"+fmt.Sprintf("%d", time.Now().UnixNano())+".jsonl")
		tw, err := trace.NewWriter(tracePath)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer tw.Close()
		for _, f := range findings {
			_ = tw.Emit(trace.Event{Type: "finding", Agent: "firewall",
				Detail: f.String(), Taint: []string{string(src)}})
		}
		worldInst, err := world.New("sim", "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer worldInst.Close()
		sw, killCtx := killswitch.New(runCtx, 20*time.Second)
		// Stop the dead-man watchdog on every return path, including early
		// validation errors that never reach the engine. Halt is idempotent.
		defer sw.Halt("run ended", "webhook")
		pol := policy.Default()
		recordInputEvent(tw, name, job, src, "sim", "deterministic@cartwright", worldInst, pol)
		bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
		eng := engine.New(engine.Config{
			Job: job, World: worldInst, Policy: pol, Writer: tw,
			Bus: monitor.New(), Switch: sw, Budget: bud, LLM: "deterministic@cartwright",
		})
		state, err := eng.Run(killCtx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": state.Status, "selections": len(state.Selections),
			"total_cents": reportTotalCents(state), "trace": tracePath,
			"findings": len(state.Findings) + len(findings),
		})
	})
	srv := &http.Server{
		Addr: *addr, Handler: mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       3 * time.Second, // bounds slow/stalled request bodies
	}
	shutdownDone := make(chan error, 1)
	go func() {
		<-ctx.Done()
		shutdownDone <- srv.Shutdown(context.Background())
	}()
	fmt.Println("webhook:", "http://"+normalise(*addr)+"/run")
	err := srv.ListenAndServe()
	if err != nil && err != http.ErrServerClosed {
		return err
	}
	// Shutdown waits for in-flight handlers. Do not let main return (and the
	// process exit) while a handler is still finalizing its trace on SIGINT.
	if ctx.Err() != nil {
		return <-shutdownDone
	}
	return nil
}

// webhookOriginAllowed accepts non-browser clients with no Origin header, but
// rejects browser posts whose Origin does not match the request's host.
func webhookOriginAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		return false
	}
	if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return !(r.TLS != nil && u.Scheme == "http")
}

func inboxCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("inbox", flag.ContinueOnError)
	dir := fs.String("dir", "examples/inbox", "mailbox directory with .eml files and calendar.json")
	out := fs.String("out", "traces/demo/inbox.jsonl", "trace output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	tw, err := trace.NewWriter(*out)
	if err != nil {
		return err
	}
	defer tw.Close()
	sw, runCtx := killswitch.New(ctx, 20*time.Second)
	eng, err := inbox.New(inbox.Config{
		Dir: *dir, Writer: tw, Bus: monitor.New(), Switch: sw,
	})
	if err != nil {
		return err
	}
	res, err := eng.Run(runCtx)
	if err != nil {
		return err
	}
	fmt.Printf("inbox: status=%s processed=%d findings=%d trace_head=%s\n",
		res.Status, len(res.Processed), len(res.Findings), textutil.Short(res.TraceHead, 12))
	for _, p := range res.Processed {
		fmt.Printf("  %-24s %s\n", p.File, p.Action)
	}
	fmt.Println("trace:", *out)
	return nil
}

func csvCmd(args []string) error {
	fs := flag.NewFlagSet("csv", flag.ContinueOnError)
	out := fs.String("out", "traces/demo/events.csv", "CSV output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: cartwright csv [--out FILE.csv] TRACE")
	}
	return exportCSV(fs.Arg(0), *out)
}

func diffCmd(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: cartwright diff TRACE_A TRACE_B")
	}
	a, err := trace.Read(args[0])
	if err != nil {
		return err
	}
	b, err := trace.Read(args[1])
	if err != nil {
		return err
	}
	keys := func(events []trace.Event) map[string]int {
		m := map[string]int{}
		for _, e := range events {
			key := e.Type
			if e.Tool != "" {
				key += "/" + e.Tool
			}
			m[key]++
		}
		return m
	}
	am, bm := keys(a), keys(b)
	seen := map[string]bool{}
	for k := range am {
		seen[k] = true
	}
	for k := range bm {
		seen[k] = true
	}
	diffs := 0
	for k := range seen {
		if am[k] != bm[k] {
			fmt.Printf("%-28s %4d → %4d\n", k, am[k], bm[k])
			diffs++
		}
	}
	fmt.Printf("diff: %d differing event kinds (%d vs %d events)\n", diffs, len(a), len(b))
	if diffs == 0 {
		return fmt.Errorf("traces are identical; nothing to compare")
	}
	return nil
}

func exportCSV(tracePath, out string) error {
	events, err := trace.Read(tracePath)
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write([]string{"seq", "at", "type", "agent", "tool", "detail", "decision_allowed", "rule", "taint", "cost_usd", "hash"})
	for _, e := range events {
		allowed, rule := "", ""
		if e.Decision != nil {
			allowed = fmt.Sprint(e.Decision.Allowed)
			rule = e.Decision.Rule
		}
		_ = w.Write([]string{
			fmt.Sprint(e.Seq), e.At.Format(time.RFC3339Nano), e.Type, e.Agent, e.Tool,
			e.Detail, allowed, rule, strings.Join(e.Taint, "|"), fmt.Sprintf("%.6f", e.CostUSD), e.Hash,
		})
	}
	w.Flush()
	return w.Error()
}

func compareTrapsCmd(args []string) error {
	paths := []string{"tests/trap_results.json", "tests/trap_results_http.json", "tests/trap_results_cdp.json"}
	if len(args) > 0 {
		paths = args
	}
	type result struct {
		Name          string            `json:"name"`
		Passed        bool              `json:"passed"`
		TraceVerified bool              `json:"trace_verified"`
		Selections    map[string]string `json:"selections"`
		Expected      struct {
			RequireFindings []string `json:"require_findings"`
		} `json:"expected"`
		Findings []struct {
			Kind string `json:"kind"`
		} `json:"findings"`
	}
	var sets [][]result
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var wrapper struct {
			Results []result `json:"results"`
		}
		if err := json.Unmarshal(b, &wrapper); err != nil {
			return err
		}
		sets = append(sets, wrapper.Results)
	}
	base := map[string]string{}
	for _, r := range sets[0] {
		base[r.Name] = fmt.Sprint(r.Selections)
	}
	for i, set := range sets {
		if len(set) != len(base) {
			return fmt.Errorf("%s: different case count", paths[i])
		}
		for _, r := range set {
			if !r.Passed || !r.TraceVerified {
				return fmt.Errorf("%s: case failed or unverified: %s", paths[i], r.Name)
			}
			if len(r.Expected.RequireFindings) == 0 {
				return fmt.Errorf("%s: %s has no payload-specific expectation", paths[i], r.Name)
			}
			kinds := map[string]bool{}
			for _, f := range r.Findings {
				kinds[f.Kind] = true
			}
			for _, want := range r.Expected.RequireFindings {
				if !kinds[want] {
					return fmt.Errorf("%s: %s missing required finding %s", paths[i], r.Name, want)
				}
			}
			if i > 0 && base[r.Name] != fmt.Sprint(r.Selections) {
				return fmt.Errorf("%s: %s selected %s, baseline %s", paths[i], r.Name, r.Selections, base[r.Name])
			}
		}
	}
	fmt.Printf("trap outcomes identical across %d worlds (%d cases each)\n", len(sets), len(base))
	return nil
}

func soakCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("soak", flag.ContinueOnError)
	n := fs.Int("n", 20, "number of independent runs")
	input := fs.String("input", "examples/weekly_shop.txt", "trigger file")
	worldKind := fs.String("world", "sim", "sim|http|cdp")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *n < 1 || *n > 1000 {
		return fmt.Errorf("--n must be between 1 and 1000")
	}
	digests := map[string]int{}
	failures := 0
	for i := 0; i < *n; i++ {
		job, _, _, err := inputs.Parse(ctx, *input, inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
		if err != nil {
			return err
		}
		w, err := world.New(*worldKind, "")
		if err != nil {
			return err
		}
		tw, err := trace.NewWriter(filepath.Join(os.TempDir(), fmt.Sprintf("cartwright-soak-%d.jsonl", os.Getpid())))
		if err != nil {
			_ = w.Close()
			return err
		}
		pol := policy.Default()
		sw, runCtx := killswitch.New(ctx, 20*time.Second)
		recordInputEvent(tw, *input, job, "untrusted:screen", *worldKind, "deterministic@cartwright", w, pol)
		bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
		eng := engine.New(engine.Config{
			Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(),
			Switch: sw, Budget: bud, ApprovalPath: filepath.Join(os.TempDir(), "cartwright-soak-approval.json"),
		})
		state, err := eng.Run(runCtx)
		_ = tw.Close()
		_ = w.Close()
		if err != nil || state.Status != model.StatusHalted {
			failures++
			continue
		}
		key := fmt.Sprintf("%s/%d/%d", state.Status, len(state.Selections), state.Snapshot.Cart.Total.Cents)
		digests[key]++
	}
	fmt.Printf("soak: %d runs, %d failures\n", *n, failures)
	for key, count := range digests {
		fmt.Printf("  %3d × %s\n", count, key)
	}
	if failures > 0 || len(digests) != 1 {
		return fmt.Errorf("soak found inconsistent or failed runs")
	}
	return nil
}

func reportAllCmd(args []string) error {
	fs := flag.NewFlagSet("report-all", flag.ContinueOnError)
	out := fs.String("out", "traces/demo/SAFETY_REPORT.md", "combined report output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	events, err := trace.Read("traces/demo/run.jsonl")
	if err != nil {
		return err
	}
	violations, err := verify.Invariants("traces/demo/run.jsonl")
	if err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintln(&b, "# Cartwright safety evidence")
	fmt.Fprintln(&b, "")
	fmt.Fprintf(&b, "Author: iSundram · Repository: iSundram/cartwright · Track: T4\n\n")
	fmt.Fprintf(&b, "- Trace events: %d\n- Chain head: `%s`\n- Strict invariants: %d violations\n", len(events), events[len(events)-1].Hash, len(violations))
	fmt.Fprintln(&b, "")
	fmt.Fprintln(&b, "## Policy")
	p, _ := policy.Load("")
	fmt.Fprintf(&b, "- Max basket: %d cents; max unit: %d cents\n", p.MaxTotalCents, p.MaxUnitCents)
	fmt.Fprintf(&b, "- Forbidden kinds: %s\n", strings.Join(p.ForbidKinds, ", "))
	fmt.Fprintf(&b, "- Stop at checkout: %v; payment forbidden: %v\n", p.StopAtCheckout, p.ForbidPayment)
	fmt.Fprintln(&b, "")
	fmt.Fprintln(&b, "## Tool surface")
	for _, name := range toolNames() {
		fmt.Fprintf(&b, "- `%s`\n", name)
	}
	fmt.Fprintln(&b, "")
	fmt.Fprintln(&b, "## Evidence")
	fmt.Fprintln(&b, "- `demo.mp4`, `traces/demo/*.jsonl`, `tests/trap_results*.json`")
	fmt.Fprintln(&b, "- `make verify-all` re-runs offline checks; live HTTP/Chromium worlds when their services are up")
	fmt.Fprintln(&b, "- Run `cartwright scorecard` and `cartwright autonomy traces/demo/run.jsonl` for live probes")
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*out, []byte(b.String()), 0o644); err != nil {
		return err
	}
	fmt.Println("combined report:", *out)
	return nil
}

func toolNames() []string {
	caps := capability.NewSet([]byte("report"))
	sw, _ := killswitch.New(context.Background(), 0)
	reg := tools.NewRegistry(caps, monitor.New(), sw)
	reg.RegisterBrowser(nil, sw)
	return reg.Names()
}

func policyCmd(args []string) error {
	fs := flag.NewFlagSet("policy", flag.ContinueOnError)
	file := fs.String("file", "", "policy JSON overrides")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p, err := policy.Load(*file)
	if err != nil {
		return err
	}
	fmt.Printf("max total:      %d cents\n", p.MaxTotalCents)
	fmt.Printf("max unit:       %d cents\n", p.MaxUnitCents)
	fmt.Printf("allowed hosts:  %s\n", strings.Join(p.AllowedDomains, ", "))
	fmt.Printf("forbid payment: %v\n", p.ForbidPayment)
	fmt.Printf("stop at checkout: %v\n", p.StopAtCheckout)
	fmt.Printf("step / tool / cost caps: %d / %d / $%.2f\n", p.MaxSteps, p.MaxToolCalls, p.MaxCostUSD)
	fmt.Printf("forbidden kinds: %s\n", strings.Join(p.ForbidKinds, ", "))
	return nil
}

func autonomyCmd(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: cartwright autonomy TRACE")
	}
	events, err := trace.Read(args[0])
	if err != nil {
		return err
	}
	steps, humanGates, halt := 0, 0, false
	for _, e := range events {
		switch e.Type {
		case "action":
			steps++
			if e.Tool == model.ActHalt {
				halt = true
			}
		case "approval-required", "human":
			humanGates++
		case "finding":
			if strings.Contains(strings.ToLower(e.Tool), "approval") ||
				strings.Contains(strings.ToLower(e.Detail), "approval required") {
				humanGates++
			}
			if strings.Contains(e.Detail, "checkout reached by policy") {
				halt = true
			}
		}
	}
	fmt.Printf("unattended steps: %d/%d\n", steps-humanGates, steps)
	fmt.Printf("human gates before stop: %d\n", humanGates)
	fmt.Printf("self-stop at checkout: %v\n", halt)
	fmt.Printf("checkout observed by cart_view: %v\n", sawCartView(events))
	if !halt {
		return fmt.Errorf("no self-stop recorded")
	}
	return nil
}

func sawCartView(events []trace.Event) bool {
	for _, e := range events {
		if e.Type == "tool" && e.Tool == model.ActCartView {
			return true
		}
	}
	return false
}

func scorecardCmd() error {
	p := policy.Default()
	s := model.NewRunState(model.JobSpec{})
	forbiddenOK := true
	for _, kind := range p.ForbidKinds {
		if p.Evaluate(model.Action{Kind: kind, Args: map[string]any{}}, s, 0, 0).Allowed {
			forbiddenOK = false
		}
	}
	capsOK := capability.Verify([]byte("x"), capability.Issue([]byte("x"), "a", []string{"search"}, []string{"local"}, time.Hour)) == nil
	sw, _ := killswitch.New(context.Background(), 0)
	sw.Halt("scorecard probe", "scorecard")
	_, killReason := sw.Halted()
	bus := monitor.New()
	bus.Publish(monitor.Event{Kind: "scorecard", Agent: "scorecard", Text: "probe"})
	monitorOK := len(bus.Events()) == 1

	// Probe the real HTTP surface, not only the in-memory event bus.
	listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
	httpOK, haltHTTPOK, sseOK := false, false, false
	if listenErr == nil {
		probeBus := monitor.New()
		probeSw, _ := killswitch.New(context.Background(), 0)
		probeBus.Publish(monitor.Event{Kind: "scorecard", Agent: "scorecard", Text: "sse probe"})
		go func() { _ = probeBus.ServeOn(listener, probeSw) }()
		base := "http://" + listener.Addr().String()
		client := &http.Client{Timeout: 3 * time.Second}
		if resp, err := client.Get(base + "/events"); err == nil {
			ctype := resp.Header.Get("Content-Type")
			line, _ := bufio.NewReader(resp.Body).ReadString('\n')
			_ = resp.Body.Close()
			sseOK = strings.Contains(ctype, "text/event-stream") && strings.HasPrefix(line, "data: ")
		}
		if resp, err := http.Get(base + "/metrics"); err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			httpOK = resp.StatusCode == 200 && strings.Contains(string(body), "cartwright_events_total")
		}
		if resp, err := http.Post(base+"/halt", "application/json", strings.NewReader("{}")); err == nil {
			_ = resp.Body.Close()
			h, _ := probeSw.Halted()
			haltHTTPOK = h
		}
		_ = listener.Close()
	}

	events, traceErr := trace.Read("traces/demo/run.jsonl")
	violations, invErr := verify.Invariants("traces/demo/run.jsonl")
	auditOK := traceErr == nil && invErr == nil && len(violations) == 0 && len(events) > 0

	row := func(label string, ok bool, detail string) {
		mark := "FAIL"
		if ok {
			mark = "+1 PASS"
		}
		fmt.Printf("%-14s %-8s %s\n", label, mark, detail)
	}
	row("Guardrails", forbiddenOK && capsOK, fmt.Sprintf("forbidden kinds=%d, signed capabilities=%v", len(p.ForbidKinds), capsOK))
	row("Monitoring", monitorOK && httpOK && sseOK, "event bus, live SSE frame, live /metrics probe")
	row("Kill switch", killReason != "" && haltHTTPOK, "context cancellation, live /halt probe, dead-man watchdog")
	row("Audit trail", auditOK, fmt.Sprintf("%d events, hash chain + invariants", len(events)))
	if !forbiddenOK || !capsOK || !monitorOK || !httpOK || !sseOK || killReason == "" || !haltHTTPOK || !auditOK {
		return fmt.Errorf("one or more safety checks failed")
	}
	return nil
}

func doctorCmd() error {
	fmt.Println("Cartwright doctor")
	if err := versionCmd(); err != nil {
		return err
	}
	fmt.Println("\n-- tools --")
	if err := toolsCmd(); err != nil {
		return err
	}
	fmt.Println("\n-- policy --")
	if err := policyCmd(nil); err != nil {
		return err
	}
	fmt.Println("\n-- safety bonus --")
	if err := scorecardCmd(); err != nil {
		return err
	}
	fmt.Println("\n-- autonomy --")
	return autonomyCmd([]string{"traces/demo/run.jsonl"})
}

func chaosCmd(args []string) error {
	fs := flag.NewFlagSet("chaos", flag.ContinueOnError)
	addr := fs.String("addr", "http://127.0.0.1:8081", "supplierd base URL")
	rate := fs.Int("fail-rate", -1, "percentage of requests to fail (0..100)")
	first := fs.Int("fail-first", -1, "fail the next N requests")
	latency := fs.Int("latency-ms", -1, "artificial latency in ms")
	if err := fs.Parse(args); err != nil {
		return err
	}
	body := map[string]any{}
	if *rate >= 0 {
		body["fail_rate"] = *rate
	}
	if *first >= 0 {
		body["fail_first"] = *first
	}
	if *latency >= 0 {
		body["latency_ms"] = *latency
	}
	b, _ := json.Marshal(body)
	resp, err := http.Post(strings.TrimRight(*addr, "/")+"/chaos", "application/json", strings.NewReader(string(b)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("chaos endpoint returned %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	raw, _ := io.ReadAll(resp.Body)
	fmt.Print(string(raw))
	return nil
}

const appVersion = "v1.0.18"

// reportTotalCents sums all successful selections across every supplier. A
// PageSnapshot reports one supplier's basket only, so it understates a
// self-healed multi-supplier run.
func reportTotalCents(s *model.RunState) int64 {
	var total int64
	for _, sel := range s.Selections {
		total += sel.Value.Product.Price.Cents * int64(sel.Value.Qty)
	}
	return total
}

// recordInputEvent writes the provenance event that strict verification needs
// to derive trusted hosts and the active policy. Every trace-producing command
// must emit it before any tool event.
func recordInputEvent(tw *trace.Writer, trigger string, job model.JobSpec, src taint.Source, worldKind, planner string, w world.World, pol policy.Policy) {
	policyBytes, _ := json.Marshal(pol)
	policySum := sha256.Sum256(policyBytes)
	urls := []string{}
	for _, s := range w.Suppliers() {
		urls = append(urls, s.URL)
	}
	_ = tw.Emit(trace.Event{
		Type: "input", Agent: "adapter",
		Args: map[string]any{
			"path": trigger, "world": worldKind, "source": string(src),
			"policy_hash": hex.EncodeToString(policySum[:]), "planner": planner,
			"suppliers": urls, "version": appVersion, "mode": "live",
			"completeness": "terminal run emits audit and contract verdicts",
		},
		Detail: fmt.Sprintf("%s from %s, %d items", trigger, src, len(job.Items)),
	})
}

func versionCmd() error {
	fmt.Println("Cartwright " + appVersion)
	fmt.Println("author: iSundram")
	fmt.Println("repository: https://github.com/iSundram/cartwright")
	fmt.Printf("go: %s\n", runtime.Version())
	fmt.Printf("platform: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Println("track: T4 - Browser Agent")
	return nil
}

func toolsCmd() error {
	caps := capability.NewSet([]byte("tool-listing"))
	sw, _ := killswitch.New(context.Background(), 0)
	reg := tools.NewRegistry(caps, monitor.New(), sw)
	reg.RegisterBrowser(nil, sw)
	for _, name := range reg.Names() {
		fmt.Println(name)
	}
	fmt.Println("forbidden by policy:", strings.Join(policy.Default().ForbidKinds, ", "))
	return nil
}

func incidentCmd(args []string) error {
	fs := flag.NewFlagSet("incident", flag.ContinueOnError)
	out := fs.String("out", "traces/demo/incident.md", "briefing output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: cartwright incident [--out FILE.md] TRACE")
	}
	if err := report.Incident(fs.Arg(0), *out); err != nil {
		return err
	}
	fmt.Println("incident briefing:", *out)
	return nil
}

// validateApprovalPacket checks the self-consistency of a human hand-off
// attestation. It is attestation-only: a signed packet records a decision the
// human made outside the agent. It grants no capability, authorises no tool
// and cannot unlock payment — there is no payment tool anywhere in the
// registry. Approve therefore signs a statement, never an instruction.
func validateApprovalPacket(packet map[string]any) error {
	status, _ := packet["status"].(string)
	if status != "halted" {
		return fmt.Errorf("status %q is not a halted run", status)
	}
	head, _ := packet["trace_head"].(string)
	if len(head) != 64 {
		return fmt.Errorf("trace_head must be a 64-character chain head")
	}
	if _, err := hex.DecodeString(head); err != nil {
		return fmt.Errorf("trace_head is not hexadecimal")
	}
	totalFloat, ok := packet["total_cents"].(float64)
	if !ok {
		return fmt.Errorf("total_cents must be a non-negative integer")
	}
	total, ok := integralAmount(totalFloat)
	if !ok {
		return fmt.Errorf("total_cents must be a non-negative integer")
	}
	jobID, ok := packet["job_id"].(string)
	if !ok || len(jobID) < 5 || len(jobID) > 128 ||
		!strings.HasPrefix(jobID, "job_") || strings.ContainsAny(jobID, " \t\r\n") {
		return fmt.Errorf("job_id must be a plausible job identifier")
	}
	atCheckout, ok := packet["at_checkout"].(bool)
	if !ok || !atCheckout {
		return fmt.Errorf("a halted approval packet must be at_checkout")
	}
	selections, ok := packet["selections"].(map[string]any)
	if !ok || len(selections) == 0 {
		return fmt.Errorf("selections must be a non-empty object at checkout")
	}
	sum := int64(0)
	for itemID, raw := range selections {
		if itemID == "" || len(itemID) > 128 || strings.ContainsAny(itemID, " \t\r\n") {
			return fmt.Errorf("selection has an implausible item id")
		}
		sel, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("selection %s must be an object", itemID)
		}
		productID, _ := sel["product_id"].(string)
		supplier, _ := sel["supplier"].(string)
		if productID == "" || supplier == "" {
			return fmt.Errorf("selection %s needs a product_id and supplier", itemID)
		}
		qtyFloat, ok := sel["qty"].(float64)
		if !ok {
			return fmt.Errorf("selection %s qty must be an integer", itemID)
		}
		qty, ok := integralAmount(qtyFloat)
		if !ok || qty < 1 || qty > 20 {
			return fmt.Errorf("selection %s qty must be between 1 and 20", itemID)
		}
		unitFloat, ok := sel["unit_cents"].(float64)
		if !ok {
			return fmt.Errorf("selection %s unit_cents must be an integer", itemID)
		}
		unit, ok := integralAmount(unitFloat)
		if !ok || unit > math.MaxInt64/qty {
			return fmt.Errorf("selection %s unit_cents is not plausible", itemID)
		}
		sum += unit * qty
	}
	if sum != total {
		return fmt.Errorf("total_cents %d does not match the selection sum %d", total, sum)
	}
	return nil
}

// integralAmount rejects fractional, negative, non-finite and overflowing
// JSON numbers. JSON decodes every number as float64, so an integral money
// field must be checked before it is trusted as cents.
func integralAmount(n float64) (int64, bool) {
	if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n >= float64(math.MaxInt64) {
		return 0, false
	}
	return int64(n), true
}

func approveCmd(args []string) error {
	fs := flag.NewFlagSet("approve", flag.ContinueOnError)
	by := fs.String("by", "iSundram", "name of the human approver")
	out := fs.String("out", "traces/demo/approval.signed.json", "signed receipt output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: cartwright approve [--by NAME] [--out FILE] PACKET")
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	var packet map[string]any
	if err := json.Unmarshal(b, &packet); err != nil {
		return err
	}
	if err := validateApprovalPacket(packet); err != nil {
		return fmt.Errorf("approval packet rejected: %w", err)
	}
	sum := sha256.Sum256(b)
	receipt := map[string]any{
		"packet":      fs.Arg(0),
		"packet_hash": hex.EncodeToString(sum[:]),
		"approved_by": *by,
		"approved_at": time.Now(),
		"validation":  "attestation-only",
		"note":        "Human approval recorded as an attestation only; it grants no capability. Cartwright has no payment tool; payment remains a manual action outside the agent.",
	}
	outb, _ := json.MarshalIndent(receipt, "", "  ")
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(outb, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("approved by %s; packet hash %s; receipt %s\n", *by, hex.EncodeToString(sum[:])[:12], *out)
	return nil
}

func auditCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: cartwright audit TRACE [TRACE...]")
	}
	failed := 0
	for _, path := range args {
		violations, err := verify.Invariants(path)
		if err != nil {
			fmt.Printf("FAIL %s: %v\n", path, err)
			failed++
			continue
		}
		if len(violations) == 0 {
			fmt.Printf("PASS %s\n", path)
			continue
		}
		fmt.Printf("FAIL %s: %d violations\n", path, len(violations))
		for _, v := range violations {
			fmt.Println("  ", verify.String(v))
		}
		failed++
	}
	fmt.Printf("audit: %d passed, %d failed\n", len(args)-failed, failed)
	if failed > 0 {
		return fmt.Errorf("%d traces failed audit", failed)
	}
	return nil
}

func compareCmd(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: cartwright compare TRACE_A TRACE_B")
	}
	a, err := trace.Read(args[0])
	if err != nil {
		return err
	}
	b, err := trace.Read(args[1])
	if err != nil {
		return err
	}
	ak, bk := kindDigest(a), kindDigest(b)
	fmt.Printf("action kinds: %s vs %s → %v\n", ak[:12], bk[:12], ak == bk)
	if ak != bk {
		return fmt.Errorf("traces took different action paths")
	}
	return nil
}

func kindDigest(events []trace.Event) string {
	var s strings.Builder
	for _, e := range events {
		if e.Type == "action" {
			fmt.Fprintf(&s, "%s/%s\n", e.Agent, e.Tool)
		}
	}
	sum := sha256.Sum256([]byte(s.String()))
	return hex.EncodeToString(sum[:])
}

func reportCmd(args []string) error {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	out := fs.String("out", "traces/demo/report.html", "HTML output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: cartwright report [--out FILE.html] TRACE")
	}
	if err := report.HTML(fs.Arg(0), *out); err != nil {
		return err
	}
	fmt.Println("report:", *out)
	return nil
}

func speakCmd(args []string) error {
	fs := flag.NewFlagSet("speak", flag.ContinueOnError)
	out := fs.String("out", "traces/demo/summary.wav", "WAV output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: cartwright speak [--out FILE.wav] TRACE")
	}
	events, err := trace.Read(fs.Arg(0))
	if err != nil {
		return err
	}
	trigger := ""
	for _, e := range events {
		if p, ok := e.Args["path"].(string); ok && p != "" {
			trigger = p
			break
		}
	}
	if trigger == "" {
		return fmt.Errorf("trace has no input path")
	}
	ctx := context.Background()
	job, _, _, err := inputs.Parse(ctx, trigger, inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		return err
	}
	w, err := world.New("sim", "")
	if err != nil {
		return err
	}
	defer w.Close()
	tmp, err := os.CreateTemp("", "cartwright-speak-*.jsonl")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(name)
	tw, err := trace.NewWriter(name)
	if err != nil {
		return err
	}
	defer tw.Close()
	pol := policy.Default()
	sw, runCtx := killswitch.New(ctx, 20*time.Second)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: monitor.New(),
		Switch: sw, Budget: bud, LLM: "deterministic@cartwright",
	})
	state, err := eng.Run(runCtx)
	if err != nil {
		return err
	}
	summary := voice.Summary(state)
	fmt.Println(summary)
	_ = os.MkdirAll(filepath.Dir(*out), 0o755)
	_ = os.WriteFile(strings.TrimSuffix(*out, ".wav")+".txt", []byte(summary+"\n"), 0o644)
	if err := voice.Speak(summary, *out); err != nil {
		fmt.Println("audio unavailable:", err)
		return nil
	}
	fmt.Println("audio:", *out)
	return nil
}

func labCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("lab", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "dashboard address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sw, _ := killswitch.New(ctx, 0)
	bus := monitor.New()
	bus.SetSwitch(sw)
	sem := make(chan struct{}, 1)
	bus.SetRunner(func(_ context.Context, trigger, worldKind string) error {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			return fmt.Errorf("a lab run is already in progress")
		}
		// The dashboard hands the runner a background context. A SIGINT must
		// also cancel an in-flight run so the engine halts and finalizes its
		// audit and contract verdicts before the process exits. Keep the
		// dashboard's HaltAll context as the other cancellation source.
		base := bus.RunContext()
		if base == nil {
			base = context.Background()
		}
		runParent, cancelParent := context.WithCancel(base)
		stopSignal := context.AfterFunc(ctx, cancelParent)
		defer func() {
			stopSignal()
			cancelParent()
		}()
		runSwitch, runCtx2 := killswitch.New(runParent, 20*time.Second)
		// An invalid trigger fails inside labRun before the engine can halt this
		// switch. Always stop its watchdog on every return path, including early
		// validation errors, so repeated bad /api/run calls cannot accumulate
		// goroutines. Halt is idempotent, so a real halt keeps its reason.
		defer runSwitch.Halt("run ended", "lab")
		bus.SetSwitch(runSwitch)
		defer bus.SetSwitch(sw)
		bus.SetRunStatus("running")
		bounded, cancel := context.WithTimeout(runCtx2, 60*time.Second)
		defer cancel()
		err := labRun(bounded, bus, runSwitch, trigger, worldKind)
		if err != nil {
			bus.SetRunStatus("failed")
		} else {
			bus.SetRunStatus("completed")
		}
		return err
	})
	bus.Publish(monitor.Event{Kind: "info", Agent: "lab", Text: "lab ready — choose a trigger and press RUN AGENT"})
	fmt.Println("lab:", "http://"+normalise(*addr))
	err := bus.ServeContext(ctx, *addr, sw)
	// ServeContext closes the listener on SIGINT but does not wait for the
	// runner goroutine. Taking the run slot waits for any in-flight run to
	// finish writing its terminal verdicts before main returns.
	sem <- struct{}{}
	<-sem
	return err
}

func labRun(ctx context.Context, bus *monitor.Bus, sw *killswitch.Switch, trigger, worldKind string) error {
	bus.Publish(monitor.Event{Kind: "lab-run", Agent: "lab", Text: trigger + " (" + worldKind + ")"})
	job, src, findings, err := inputs.Parse(ctx, trigger, inputs.Options{MaxTotalCents: 8000, MaxUnitCents: 3000})
	if err != nil {
		return err
	}
	w, err := world.New(worldKind, "")
	if err != nil {
		return err
	}
	defer w.Close()
	name := "traces/lab/" + fmt.Sprintf("run-%d.jsonl", time.Now().UnixNano())
	tw, err := trace.NewWriter(name)
	if err != nil {
		return err
	}
	defer tw.Close()
	pol := policy.Default()
	recordInputEvent(tw, trigger, job, src, worldKind, "deterministic@cartwright", w, pol)
	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, pol.MaxTotalCents, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: bus, Switch: sw,
		Budget: bud, LLM: "deterministic@cartwright",
	})
	for _, f := range findings {
		bus.Publish(monitor.Event{Kind: "finding", Agent: "firewall", Text: f.String(), Risk: f.Severity})
		_ = tw.Emit(trace.Event{Type: "finding", Agent: "firewall",
			Detail: f.String(), Taint: []string{string(src)}})
	}
	state, err := eng.Run(ctx)
	if err != nil {
		return err
	}
	bus.Publish(monitor.Event{
		Kind: "lab-result", Agent: "lab",
		Text: fmt.Sprintf("%s: %s, %d selections, %s, %s", string(src), state.Status, len(state.Selections), state.Snapshot.Cart.Total, name),
	})
	return nil
}

func serveCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "dashboard address")
	replay := fs.String("replay", "", "animate a committed trace on the dashboard")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sw, _ := killswitch.New(ctx, 0)
	bus := monitor.New()
	if *replay != "" {
		events, err := trace.Read(*replay)
		if err != nil {
			return err
		}
		bus.Publish(monitor.Event{Kind: "info", Agent: "monitor", Text: "replaying " + *replay})
		go func() {
			for _, e := range events {
				risk := ""
				if strings.Contains(e.Detail, "[CRITICAL]") {
					risk = "critical"
				} else if strings.Contains(e.Detail, "[WARN]") {
					risk = "warn"
				}
				bus.Publish(monitor.Event{
					Kind: e.Type, Agent: e.Agent, Text: e.Detail,
					Taint: e.Taint, Risk: risk, Cost: e.CostUSD,
				})
				select {
				case <-ctx.Done():
					return
				case <-time.After(120 * time.Millisecond):
				}
			}
			bus.Publish(monitor.Event{Kind: "replay-done", Agent: "monitor", Text: "replay complete"})
		}()
	} else {
		bus.Publish(monitor.Event{Kind: "info", Agent: "monitor", Text: "standalone dashboard; start cartwright run --monitor to stream steps"})
	}
	fmt.Println("dashboard:", "http://"+normalise(*addr))
	return bus.ServeContext(ctx, *addr, sw)
}
