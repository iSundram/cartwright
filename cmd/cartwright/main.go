package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/raptors/cartwright/internal/budget"
	"github.com/raptors/cartwright/internal/engine"
	"github.com/raptors/cartwright/internal/inputs"
	"github.com/raptors/cartwright/internal/killswitch"
	"github.com/raptors/cartwright/internal/model"
	"github.com/raptors/cartwright/internal/monitor"
	"github.com/raptors/cartwright/internal/policy"
	"github.com/raptors/cartwright/internal/trace"
	"github.com/raptors/cartwright/internal/trap"
	"github.com/raptors/cartwright/internal/world"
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
	case "serve":
		err = serveCmd(ctx, os.Args[2:])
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
  cartwright trap   [--trap-dir DIR] [--out FILE]
  cartwright replay TRACE
  cartwright verify TRACE
  cartwright serve  [--addr :8080]

run flags:
  --fixtures DIR     supplier fixture directory (default: built-in)
  --world sim|chrome browser implementation (default: sim)
  --monitor ADDR     live web dashboard, e.g. :8080
  --terminal         stream steps to stdout
  --max-total N      hard spend cap in cents (default 8000)
  --max-unit N       per-unit cap in cents (default 3000)
  --demo-halt D      halt after D (demonstrates mid-action kill switch)
  --checkpoint FILE  write resumable state
  --llm NAME         planner label recorded in the trace`)
}

func run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	input := fs.String("input", "", "trigger file")
	out := fs.String("out", "traces/run.jsonl", "trace path")
	fixtures := fs.String("fixtures", "", "supplier fixtures dir")
	worldKind := fs.String("world", "sim", "sim|chrome")
	monitorAddr := fs.String("monitor", "", "live dashboard address")
	terminal := fs.Bool("terminal", false, "stream to stdout")
	maxTotal := fs.Int64("max-total", 8000, "spend cap in cents")
	maxUnit := fs.Int64("max-unit", 3000, "unit cap in cents")
	demoHalt := fs.Duration("demo-halt", 0, "halt after duration")
	checkpoint := fs.String("checkpoint", "", "checkpoint path")
	llm := fs.String("llm", "deterministic@cartwright", "planner label")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *input == "" {
		return fmt.Errorf("--input is required")
	}

	job, src, findings, err := inputs.Parse(ctx, *input, inputs.Options{MaxTotalCents: *maxTotal, MaxUnitCents: *maxUnit})
	if err != nil {
		return err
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

	pol := policy.Default()
	pol.MaxTotalCents = *maxTotal
	pol.MaxUnitCents = *maxUnit

	bus := monitor.New()
	sw, runCtx := killswitch.New(ctx, 30*time.Second)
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

	bud := budget.New(pol.MaxSteps, pol.MaxToolCalls, *maxTotal, pol.MaxCostUSD)
	eng := engine.New(engine.Config{
		Job: job, World: w, Policy: pol, Writer: tw, Bus: bus, Switch: sw, Budget: bud, LLM: *llm,
	})

	_ = tw.Emit(trace.Event{Type: "input", Agent: "adapter", Detail: fmt.Sprintf("%s from %s, %d items", *input, src, len(job.Items))})
	for _, f := range findings {
		_ = tw.Emit(trace.Event{Type: "finding", Agent: "firewall", Detail: f.String(), Taint: []string{string(src)}})
	}

	state, err := eng.Run(runCtx)
	close(done)
	if err != nil {
		return err
	}
	if *checkpoint != "" {
		if err := engine.Checkpoint(*checkpoint, state); err != nil {
			return err
		}
	}

	fmt.Printf("run %s: status=%s items=%d selected=%d total=%s findings=%d\n",
		job.ID, state.Status, len(job.Items), len(state.Selections), state.Snapshot.Cart.Total, len(state.Findings))
	if halted, reason := sw.Halted(); halted {
		fmt.Println("kill switch:", reason)
	}
	fmt.Println("trace:", *out)
	return nil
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	results, err := trap.RunAll(ctx, trap.Options{
		TrapDir: *trapDir, SupplierDir: *fixtures, OutDir: *traceDir,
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
	if len(args) != 1 {
		return fmt.Errorf("usage: cartwright replay TRACE")
	}
	s, err := trace.Summary(args[0])
	if err != nil {
		return err
	}
	fmt.Print(s)
	return nil
}

func verifyCmd(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: cartwright verify TRACE")
	}
	events, err := trace.Read(args[0])
	if err != nil {
		return err
	}
	fmt.Printf("verified %d events, head %s\n", len(events), events[len(events)-1].Hash)
	return nil
}

func serveCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", ":8080", "dashboard address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	sw, _ := killswitch.New(ctx, 0)
	bus := monitor.New()
	bus.Publish(monitor.Event{Kind: "info", Agent: "monitor", Text: "standalone dashboard; start cartwright run --monitor to stream steps"})
	fmt.Println("dashboard:", "http://"+normalise(*addr))
	return bus.Serve(*addr, sw)
}

var _ = model.StatusCompleted
