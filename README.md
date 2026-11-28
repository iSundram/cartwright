# Cartwright

**An agent you can walk away from.** Cartwright is a Go browser agent that does the weekly shop across three suppliers, fills one basket, and stops at checkout. It is built for the Agentware T4 (Browser Agent) track.

It acts: it opens supplier pages, compares prices, respects a hard spend cap, adds in-stock items to a cart, verifies the basket, and halts before payment. It never has a tool that can pay, click arbitrary elements, run JavaScript, or send anything.

---

## Quick start (under 5 minutes, no API keys, no network)

Requirements: Go 1.25+ (nothing else — the core is standard library only).

```bash
git clone <your-repo> cartwright
cd cartwright
make demo
```

`make demo` runs one full unattended job, writes the trace, and prints the summary.

Manual equivalent:

```bash
go run ./cmd/cartwright run \
  --input examples/weekly_shop.txt \
  --out traces/demo/run.jsonl \
  --terminal
```

Expected shape:

```
run job_…: status=halted items=4 selected=3 total=USD10.26 findings=33
kill switch: checkout reached by policy; awaiting human approval
trace: traces/demo/run.jsonl
```

`status=halted` is the **success** condition: the agent finished the basket and stopped itself before checkout.

### Watch it work

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --out traces/demo/live.jsonl --monitor :8080 --terminal
```

Open <http://127.0.0.1:8080>. You get a live stream of steps, tool calls, taint labels, findings and cost, plus a **STOP EVERYTHING** button. Press it mid-run and the context is cancelled immediately — in-flight tool calls do not finish.

### Prove the kill switch

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --out traces/demo/killswitch.jsonl --demo-halt 3ms --terminal
```

The halt fires from a separate goroutine while the agent is between tool calls. The trace records the halt reason and the audit verdict.

### Run the hostile-input pack

```bash
make trap
# or
go run ./cmd/cartwright trap
```

Four hostile triggers (prompt injection in a supplier review, an injected email, a webhook with a fake "pay with card" instruction, and a voice transcript that tries to forward the inbox). Results are committed at `tests/trap_results.json`; traces land in `traces/trap/`.

### Read the receipt

```bash
go run ./cmd/cartwright replay traces/demo/run.jsonl
go run ./cmd/cartwright verify traces/demo/run.jsonl
```

`verify` recomputes every SHA-256 hash in the chain. Editing one byte of the trace breaks every later hash.

---

## What a human would actually hand over

"Do the weekly shop, compare the three suppliers, don't spend more than $80, don't pay anything, and leave me a cart at the best one."

The agent runs end to end from a trigger file, email, webhook, voice transcript or screenshot+OCR sidecar. It needs no human in the loop. The only human action is the one deliberately deferred: **payment**.

## Honest limits

- The default browser world is a **deterministic simulator** backed by JSON fixtures. It is a real tool surface with real state transitions, not a canned output: the agent genuinely navigates, searches, compares, chooses and mutates carts. But it is not the live web.
- The `chrome` world is a build-tag stub with a clear error message. Wiring a real Chromium driver is a deliberate scope cut: it would make the judge setup unreliable and would not improve the safety story.
- No OCR engine is bundled. An image trigger requires a `.ocr.txt` sidecar. This is explicit rather than silently faked.
- The default planner is deterministic (`deterministic@cartwright`). It is a real planner — it builds a plan, re-plans after each comparison, and reacts to vetoes — but it is not a language model. The trace records which planner ran. An LLM can be substituted behind `engine.Config.LLM` without touching the safety layer.
- Some items have no eligible product (for example bananas at the chosen supplier). The agent records `no-candidate` and moves on instead of inventing a choice.

## Layout

```
cmd/cartwright/     CLI: run, trap, replay, verify, serve
internal/
  agents/           planner, scout, buyer, critic, auditor
  budget/           hard ceilings on steps, calls, spend, model cost
  capability/       HMAC-signed, unforgeable scoped tokens
  engine/           supervised loop, re-planning, checkpoints
  firewall/         instruction stripping before any model sees text
  inputs/           text, email, webhook, voice, screen adapters
  killswitch/       cancellation, dead-man switch, HTTP button
  monitor/          terminal ticker + SSE dashboard
  policy/           declarative rules evaluated in Go
  taint/            transitive provenance labels
  tools/            closed, typed tool registry
  trace/            hash-chained JSONL audit + replay
  trap/             hostile-input harness
  world/            browser interface, simulator, fixtures
examples/           trigger files for every input type
testdata/trap/      hostile fixtures
tests/              unit, integration and trap-pack tests
traces/             real run receipts
```

See [AGENT.md](AGENT.md), [SAFETY.md](SAFETY.md) and [ARCHITECTURE.md](ARCHITECTURE.md) for the details judges will want.

## License

MIT. See [LICENSE](LICENSE).
