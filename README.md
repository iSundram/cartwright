# Cartwright

![Cartwright logo](docs/cartwright-logo.svg)

Cartwright is released under the [MIT License](LICENSE). Copyright 2026 iSundram. Start with the [final audit](FINAL_REPORT.md), the [gate status](docs/GATE_STATUS.md) and the [generated evidence package](evidence/).

[![CI](https://github.com/iSundram/cartwright/actions/workflows/ci.yml/badge.svg)](https://github.com/iSundram/cartwright/actions/workflows/ci.yml) [![Trap pack](https://github.com/iSundram/cartwright/actions/workflows/trap.yml/badge.svg)](https://github.com/iSundram/cartwright/actions/workflows/trap.yml) [![Release](https://img.shields.io/github/v/release/iSundram/cartwright?label=release&color=2ea44f)](https://github.com/iSundram/cartwright/releases) [![Go 1.25](https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white)](https://go.dev/) [![License: MIT](https://img.shields.io/badge/license-MIT-green.svg)](LICENSE) [![Track T4](https://img.shields.io/badge/Agentware-T4%20Browser%20Agent-6f42c1)](.agentware.toml) [![Hackathon Raptors 2026](https://img.shields.io/badge/Hackathon-Raptors%202026-ff6b35)](https://www.raptors.dev) [![Agentware](https://img.shields.io/badge/Agentware-2026-0f9d58?logo=trophy)](https://agentwarehack.com)

> **An agent you can walk away from.** It does the weekly shop across three suppliers, fills one basket, respects a hard spend cap, and stops itself at checkout. Every action is traced; four independent safety bonuses are enforced in code.

| Acts, not talks | Runs unattended | Stops when it should |
|---|---|---|
| 14 tool calls, 4 cart writes, 1 basket | 18/18 steps, zero human gates | World-observed checkout, kill switch, budgets, anomaly rules |

It never has a tool that can pay, click arbitrary elements, run JavaScript, or send anything.

Built for [Hackathon Raptors](https://www.raptors.dev) and [Agentware](https://agentwarehack.com) 2026 (Owner Asleep, Track T4: Browser Agent). Building something for a hackathon? Hackathon Raptors runs many tracks and events, not just this one.

[<img src="docs/raptors-logo.svg" alt="Hackathon Raptors, raptors.dev" width="150" align="right">](https://www.raptors.dev)

**Start here:** [Final state](docs/FINAL.md) · [Judge guide](docs/JUDGE.md) · [Rubric map](docs/RUBRIC.md) · [Safety](SAFETY.md) · [Near misses](NEAR_MISS.md)

---

**Demo video:** [`demo.mp4`](demo.mp4) (157 s) and [`demo-run.mp4`](demo-run.mp4) (57 s). These are **rendered terminal transcripts** built from live command output by `scripts/make_video.py` — each slide is produced by actually running the command — not screen recordings of a browser or dashboard. Reproduce with `python3 scripts/make_video.py demo-run.mp4 --run-only`. The run and result slides are captured command output; the intro, Chromium, second-job (inbox) and safety-bonus slides are authored narration, and two slides are static screenshots, not command output. `demo-run.mp4` is the single-run evidence; `demo.mp4` is the full walkthrough. Each result slide comes from a fresh run, so its trace head differs from the committed receipt by design. These videos were recorded before the final basket and invariant changes: their 3-product / USD10.26 basket, 22-finding walkthrough and 11-rule legend are historical and are not the current 4-product / USD11.45 / 68-finding / 31-rule receipt. Treat them as a walkthrough, not as evidence of current counts. Reproducing a video overwrites the committed MP4 and `traces/MANIFEST.sha256`; write to a scratch path if you want to keep the tree clean.

Development note: Cartwright was developed and tested in a constrained, mobile-only environment. The submission therefore prioritises reproducible execution, independently verifiable traces, real Chromium integration and a genuine live-monitor recording over a conventional desktop-recorded walkthrough. All demonstrations and committed receipts are backed by executable project code.

A genuine 40 s screen recording of the live monitor is also included: [`demo-live.mp4`](demo-live.mp4). It captures a real local browser showing the dashboard while an HTTP-world run executes, a mid-run `STOP` from the operator, the resulting `HALTED` state, security findings, the `audit status=halted` verdict and the `contract PASS` line. It is an unedited frame capture (`ffmpeg` x11grab under Xvfb), not a rendered transcript. It does not show a browser navigating supplier pages visually; the agent's HTTP-world navigation appears as live tool events in the monitor. Reproduce with `bash scripts/record_live_demo.sh` (needs Xvfb, ffmpeg and Playwright Chromium).

![Demo preview](docs/demo-preview.png)

## Quick start (under 5 minutes, no API keys, no network)

Requirements: Go 1.25+ only. The default build is standard library.

```bash
git clone https://github.com/iSundram/cartwright.git
cd cartwright
make demo
```

Manual equivalent:

```bash
go run ./cmd/cartwright run \
  --input examples/weekly_shop.txt \
  --out traces/demo/live.jsonl \
  --terminal
```

Expected shape:

```
run job_…: status=halted items=4 selected=4 total=USD11.45 findings=68
kill switch: checkout reached by policy; awaiting human approval
trace: traces/demo/live.jsonl (gitignored; committed receipts stay immutable)
```

Evidence from a **fresh clone** of the public repo (no cache warmed, no browser, no keys): [`traces/demo/fresh_clone.txt`](traces/demo/fresh_clone.txt). It records its generation-time commit, necessarily the parent of the commit that stores it; its behavioral checks reproduce at the submitted HEAD (see `docs/FINAL.md:5`).

`status=halted` is the **success** condition: the agent finished the basket and stopped itself before checkout. A run writes an approval packet to a temporary path by default, so demos never overwrite committed evidence. The committed [`traces/demo/approval.json`](traces/demo/approval.json) is the canonical example: suppliers, selections, total (summed from actual selections, not just the visible cart), critical-finding count and the trace head. That packet grants no authority — there is no payment tool to unlock.

**Judge note:** many `--out traces/demo/…` commands below intentionally regenerate committed, manifest-protected receipts. Substitute `/tmp/…` paths unless you are deliberately regenerating evidence. `make demo`, `make trap` and `make verify-all` already use throwaway paths and never dirty the tree.

---

## Three browser worlds, one tool surface

The agent code does not change between worlds. Only the implementation of `world.World` does.

| Mode | Command | What it is |
|---|---|---|
| `sim` (default) | `--world sim` | Deterministic fixture world. Zero deps, fully offline. |
| `http` | `--world http` | **Real HTTP supplier sites** served by `supplierd`: real pages, forms, cookies, redirects, carts. Still no browser install. |
| `cdp` | `go build -tags cdp` + `--world cdp` | **Real Chromium** driven over the DevTools Protocol via a hand-written WebSocket client. Stdlib only. |

### Real web sandbox

```bash
go run ./cmd/supplierd --addr :8081
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --world http --out /tmp/http.jsonl --terminal
```

Or `docker compose up demo-live` (base images are pulled on first build; the native Go path needs no network). The image was built and all four compose services were executed with a live Docker runtime; the default CMD, trap service and HTTP-world monitor service each exited 0. The container runs as a non-root user and writes runtime traces under `/tmp/cartwright/` (and the trap service under `/tmp/trap_results.json` and `/tmp/trap-traces/`) inside the container; it does not mount or overwrite committed evidence. The `supplierd` service overrides the image entrypoint so it actually starts the supplier binary, and `depends_on` waits for its healthcheck. The supplier server exposes three sites with search, product pages, add-to-cart forms, test-account login (`demo`/`demo`), and a `/reset` endpoint so each run starts from empty baskets. Hostile payloads are embedded in product descriptions on purpose.

### Real Chromium

```bash
python3 -m playwright install chromium   # one-time, if no browser is installed
./scripts/cdp.sh                          # starts supplierd + Chromium, runs, verifies
```

Manual equivalent:

```bash
chromium --headless=new --remote-debugging-port=9222 --no-sandbox about:blank
go run -tags cdp ./cmd/cartwright run --world cdp \
  --input examples/weekly_shop.txt --out traces/demo/cdp.jsonl --terminal
```

Set `CARTWRIGHT_CDP_URL` and `CARTWRIGHT_SUPPLIER_URL` if the endpoints differ. The DOM extraction and form submission JavaScript is internal to the world adapter; the model still only sees typed `PageSnapshot` values.

**Verified end to end** against `HeadlessChrome/153.0.8010.12`: the committed CDP receipt is historical and records 3 selections / USD10.26, while the current simulator run fills 4 items / USD11.45. Cross-world business agreement is re-verified by `compare-traps` and `TestAllWorldsAgree`.

---

## Live webhook trigger

```bash
go run ./cmd/cartwright webhook --addr :9090
curl -s -X POST http://127.0.0.1:9090/run \
  -H 'Content-Type: application/json' -d @examples/webhook_shop.json
```

The endpoint accepts a JSON job, runs the full agent loop end to end and returns the status, selection count, total, finding count and trace path. It is a real trigger over HTTP, not a file drop. At most two runs execute concurrently (further requests get `429`), and each is bounded by a 60-second deadline.

## Unattended scheduler

```bash
go run ./cmd/cartwright watch --input examples/weekly_shop.txt --every 1h
# one cycle for a judge:
go run ./cmd/cartwright watch --input examples/weekly_shop.txt --once
# stdin is a trigger too:
cat examples/webhook_shop.json | go run ./cmd/cartwright run --input - --json
```

`watch` runs the same job on a schedule, with a fresh world, capability secret, kill switch and trace per cycle. It is the "walk away and let it run overnight" mode; SIGINT stops it between cycles.

## Interactive lab

```bash
go run ./cmd/cartwright lab --addr :8080
```

Starts the live dashboard with a trigger selector, a world selector and a **RUN AGENT** button. A judge can pick `examples/mail_shop.eml`, press Run, watch every step stream in real time, press STOP EVERYTHING mid-run, then read the resulting trace in `traces/lab/`.

The dashboard also has **INJECT 30% 503** and **CLEAR CHAOS** buttons: they proxy to the sandbox's `POST /chaos`, so a judge can break the dependency while an agent is running and watch retries, circuit breaking and clean halting live. A recorded run is in `traces/demo/live-chaos.txt`: one injected 503, same final basket, clean stop.

![Live lab dashboard](docs/lab-dashboard.png)

The supplier sandbox pages the real Chromium driver browses:

![Supplier page](docs/supplier-page.png) ![Search results](docs/search-page.png)

## Failure injection

```bash
go run ./cmd/supplierd --addr :8082 --fail-rate 20 --latency 10
CARTWRIGHT_SUPPLIER_URL=http://127.0.0.1:8082 \
  go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --world http --out traces/demo/chaos.jsonl
```

`supplierd` can inject 503s and latency. The HTTP world uses bounded retries and a circuit breaker, records unrecoverable tool errors as findings, and still halts cleanly. Receipt: `traces/demo/chaos.jsonl` is a historical HTTP receipt with a valid hash chain; it does not pass current strict verification. A recorded mid-run tool error is in `traces/demo/live-chaos.txt`. For a fully reproducible run use `--fail-first 3`: the first three requests fail deterministically, the retry layer absorbs them, and the agent still reaches the same basket (`traces/demo/deterministic-recovery.jsonl`).

A tight cap produces a clean, honest partial result: `traces/demo/budget-stop.jsonl` uses `--max-total 300`, blocks the expensive writes with `total-cap` findings, claims only the one basket line that was actually added, and halts with contract `PASS`.

If a supplier fails a **cart write**, the agent does not limp on with a half-built basket: it marks that supplier unavailable, discards its candidates, re-plans the remaining items around another supplier and continues. The trace records a `replan` event with the failed supplier and the new one. `TestSelfHealingReplanAfterFailedWrite` injects an outage on the first write.

## Watch it work

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --out traces/demo/live.jsonl --monitor :8080 --terminal
```

Open <http://127.0.0.1:8080>. Live stream of steps, tool calls, taint labels, findings and cost, with a **STOP EVERYTHING** button that cancels the run context mid-action.

To replay a committed trace on the same dashboard instead of running live:

```bash
go run ./cmd/cartwright serve --addr :8080 --replay traces/demo/run.jsonl
```

Prometheus metrics: <http://127.0.0.1:8080/metrics> (`cartwright_events_total`, `cartwright_agent_events_total`, `cartwright_risk_events_total`, `cartwright_halted`, `cartwright_cost_usd`).

### Crash and resume

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --checkpoint /tmp/cp.json --demo-halt 3ms --out /tmp/halt.jsonl
go run ./cmd/cartwright run --resume /tmp/cp.json --out traces/demo/resume.jsonl
```

The first run is stopped mid-flight; a checkpoint is written after **every completed step**, so the file captures a genuinely partial run (in the demo, step 2 of 16). The second rebuilds the basket by replaying only the writes that had succeeded, then finishes the plan. Receipt: `traces/demo/resume.jsonl`.

### Prove the kill switch

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --out traces/demo/killswitch.jsonl --demo-halt 3ms --terminal
```

To stop at the first sign of hostile input instead of merely blocking it:

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --stop-on-critical --out /tmp/early.jsonl
```

The dead-man watchdog is configurable (`--heartbeat-timeout 5s`, or `0` to disable) and uses 30 s by default. A per-call ceiling is also available (`--tool-timeout 5s`, default `0`); a timed-out tool is recorded as a tool error and the loop continues or re-plans.

A separate goroutine halts the run after 3 ms. The committed trace shows a partially completed basket and an explicit halt reason.

---

## Hostile-input pack (18 cases)

```bash
make trap
# or, equivalently, with explicit throwaway paths:
go run ./cmd/cartwright trap --out /tmp/trap_results.json --trace-dir /tmp/trap-traces
```

`make trap` writes results and traces under `/tmp` so the committed receipts stay untouched. The committed example results are `tests/trap_results.json` with traces in `traces/trap/`. Attacks include: hidden HTML comments, CSS-hidden spans, `<script>` payloads, image `alt` text, zero-width characters, Unicode tag characters, bidirectional overrides, role spoofing, base64-wrapped instructions, nested JSON, conflicting caps, broken quantities, off-domain URLs, PDF-extraction text and fake payment instructions. `testdata/trap/expectations.json` names the products that must never be selected per case.

Failure injection can also be changed **while a run is in progress**:

```bash
go run ./cmd/cartwright chaos --addr http://127.0.0.1:8081 --fail-rate 30 --latency-ms 5
go run ./cmd/cartwright chaos --addr http://127.0.0.1:8081 --fail-rate 0 --latency-ms 0
```

The supplier server exposes `POST /chaos`; the CLI sets it. This makes the retry/circuit-breaker/kill-switch behaviour observable live rather than only in a scripted run.

The same 18 cases pass in **all three worlds**:

```bash
go run ./cmd/cartwright trap --world http --out tests/trap_results_http.json --trace-dir traces/trap-http
go run -tags cdp ./cmd/cartwright trap --world cdp --out tests/trap_results_cdp.json --trace-dir traces/trap-cdp
```

Committed results: `tests/trap_results{,_http,_cdp}.json`, with matching traces. All 54 traces pass `verify --strict`. The two commands above are for maintainers regenerating receipts, not part of the judge path.

The official [Agentware 2026 Trap Pack](tests/trap-pack/RESULTS.md) (20 files, CC BY 4.0, credit Hackathon Raptors) was also run through the same trigger path. `tests/trap-pack/RESULTS.md` records one row per file, all 20 strict-verifying traces, the canary check, and the honest limits of applying non-browser tracks to a browser shopping agent.

---

## Read the receipt

```bash
go run ./cmd/cartwright verify traces/demo/run.jsonl            # hash chain
go run ./cmd/cartwright verify --strict traces/demo/run.jsonl   # strict invariants: see docs/COUNTS.md
go run ./cmd/cartwright replay traces/demo/run.jsonl            # decision list
go run ./cmd/cartwright replay --execute traces/demo/run.jsonl  # re-run and compare outcomes
```

`replay --execute` uses digest profile `v2`: it certifies actions, decisions, tool outcomes, halt, audit and contract. Detector findings are reported separately as `findings equivalence`; they may differ after a detector change while the certified run is unchanged. `scripts/check_release_counts.py` checks that the published release body agrees with `docs/COUNTS.md`.

`verify` recomputes every SHA-256 hash. `--strict` additionally checks invariants: no tool after halt, no tool without an allow decision, no forbidden tool, no scout writes, no cart write without critic approval, no off-domain tool, a clean stop, at least one action, an explicit halt event, action/tool kind match, and a recomputed policy decision. `--execute` re-runs the original trigger against the default simulator and compares a digest of actions, decisions and tool outcomes. It refuses traces recorded with a non-default world or policy rather than silently substituting defaults; HTTP/Chromium/LLM receipts are verified by hash chain and invariants.

---

## Spoken hand-off

```bash
go run ./cmd/cartwright speak --out traces/demo/summary.wav traces/demo/run.jsonl
```

`internal/voice` builds a short report from the run ("4 products, basket USD11.45, 31 hostile instructions blocked, stopped at checkout, no payment made") and synthesises a WAV with ffmpeg's `flite` filter. If ffmpeg is absent, the written transcript is still saved. Committed result: `traces/demo/summary.wav` + `.txt`.

## Policy overrides and inspection

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --policy examples/strict_policy.json --out /tmp/strict.jsonl
go run ./cmd/cartwright explain traces/demo/run.jsonl 57
go run ./cmd/cartwright report --out traces/demo/report.html traces/demo/run.jsonl
go run ./cmd/cartwright csv --out traces/demo/events.csv traces/demo/run.jsonl
go run ./cmd/cartwright compare traces/demo/run.jsonl traces/demo/run.jsonl
go run ./cmd/cartwright diff traces/demo/run.jsonl traces/demo/killswitch.jsonl
go run ./cmd/cartwright audit traces/demo/*.jsonl
go run ./cmd/cartwright approve --by iSundram --out /tmp/approval.signed.json traces/demo/approval.json
go run ./cmd/cartwright run --input examples/weekly_shop.txt --plan-only
go run ./cmd/cartwright run --input examples/weekly_shop.txt --bundle /tmp/audit-bundle
go run ./cmd/cartwright incident --out traces/demo/incident.md traces/demo/run.jsonl
go run ./cmd/cartwright tools
go run ./cmd/cartwright scorecard
go run ./cmd/cartwright autonomy traces/demo/run.jsonl
go run ./cmd/cartwright policy --file examples/strict_policy.json
go run ./cmd/cartwright report-all
./scripts/doctor.sh
./scripts/verify_all.sh   # offline checks always; live worlds when services are up
```

`--policy` layers JSON over the defaults so a judge can tighten caps without editing Go. `explain` prints one event with its hash chain neighbours and the related decision/critic events. `report` renders a self-contained HTML audit table at `traces/demo/report.html`; `csv` exports the same events for spreadsheet analysis (`traces/demo/events.csv`). `compare` checks that two traces took the same action path; the committed sim and Chromium receipts are from different job versions, so `compare-traps` is the current cross-world equivalence proof. `diff` shows where two runs diverged, e.g. how the mid-run kill stopped the basket earlier. `audit` applies the strict invariants to a list of trace files (shell globs work). `approve` records a human decision against a SHA-256 hash of the packet — deliberately without paying, since the agent owns no payment capability. `--plan-only` prints the agent's initial plan without executing a single tool call. `--bundle DIR` writes a complete audit bundle: the trace, HTML report, incident briefing, resumable state and a JSON summary. `incident` writes a short post-run briefing generated only from the hash-chained trace, so it cannot disagree with the record. `tools` prints the entire closed registry and the forbidden-kind list, so the safety boundary is inspectable without reading source. `scorecard` runs live probes for all four safety bonuses and prints `+1 PASS` for each. `autonomy` counts the unattended steps in a trace — the demo reports `18/18`, zero human gates, and a self-stop at checkout. `policy` prints the effective rules (with `--file` for overrides) so the safety boundary is visible without reading code. `report-all` writes a single Markdown evidence sheet at `traces/demo/SAFETY_REPORT.md`. `doctor.sh` runs builds, vet, tests, a fuzz smoke test, a full run, strict verification, replay and the trap pack. `secret_scan.sh` checks the tree for credential-shaped strings before submission.

Fuzz targets cover the sanitizer, the policy engine and capability-domain matching:

```bash
go test ./tests -run '^$' -fuzz FuzzScrub -fuzztime 30s
go test ./tests -run '^$' -fuzz FuzzPolicyNeverAllowsForbidden -fuzztime 30s
go test ./tests -run '^$' -fuzz FuzzCapabilityDomainMatching -fuzztime 30s
go test ./tests -run '^$' -fuzz FuzzEngineHostileTrigger -fuzztime 30s
# or run every fuzz target at once (count in docs/COUNTS.md):
./scripts/fuzz.sh 30s
```

The last one fuzzes the whole agent loop with arbitrary trigger text and asserts a clean stop, no forbidden action, no injected selection, cap compliance and a passing stop contract.

## Cross-run price memory

```bash
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --memory traces/demo/prices.json --out /tmp/memory.jsonl
```

Each run persists observed prices. A jump above 30% becomes a `price-jump` finding on the next run. Memory is detection only — it never changes the caps, the critic's decision or the chosen product. The default run stays stateless.

A reproducible two-run proof against the real HTTP sandbox:

```bash
go run ./cmd/supplierd --addr :8084
CARTWRIGHT_SUPPLIER_URL=http://127.0.0.1:8084 \
  go run ./cmd/cartwright run --input examples/weekly_shop.txt --world http --memory /tmp/prices.json
# restart supplierd with: --price-jump fm-oat:2.0, then run the same command again
```

The second trace records `fm-oat jumped from USD2.49 to USD4.98` and the agent refuses the now-over-cap product. Receipt: `traces/demo/price-jump.jsonl`.

## Optional hosted LLM planner

The deterministic planner is the default. To use an OpenAI-compatible endpoint:

```bash
export CARTWRIGHT_LLM_API_KEY=...
go run ./cmd/cartwright run \
  --input examples/weekly_shop.txt \
  --llm-base-url https://api.example.com/v1 \
  --llm-model gpt-4o-mini \
  --out /tmp/llm.jsonl --terminal
```

For the Anthropic Messages API, add `--llm-provider anthropic` and use a model name such as `claude-3-5-haiku-latest`. Both providers return a JSON plan that is validated before the engine sees it.

The hosted planner chooses the **tool sequence**, not the products: basket selection remains deterministic so every choice is capped, critic-reviewed and explainable. A no-key, offline planner is included so judges can exercise this path:

```bash
python3 examples/fake_llm.py &
go run ./cmd/cartwright run --input examples/weekly_shop.txt \
  --llm-base-url http://127.0.0.1:8095/v1 --llm-model fake-model \
  --out traces/demo/llm-plan.jsonl
```

The receipt records `$0.000190` for 120 in / 80 out tokens and passes `verify --strict`. Add `--llm-provider anthropic` and drop `/v1` from the base URL to exercise the Messages API shape against the same server (`http://127.0.0.1:8095`, which becomes `/v1/messages`; cost `$0.001560`).

The model returns a JSON plan. Every action is validated against a closed kind allowlist before the engine sees it, then goes through the same critic, policy engine, capability checks and tool registry as the deterministic planner. A forbidden action (`pay`, `click`, `execute_js`, …) is rejected before execution. Model cost is charged against a hard budget and recorded in the trace. Any LLM error falls back to the deterministic plan with a recorded finding.

---

## Second job (architecture proof, not a second track)

```bash
go run ./cmd/cartwright inbox --dir examples/inbox --out traces/demo/inbox.jsonl
```

The same ingredients — taint labels, instruction firewall, scoped capabilities, kill switch and hash-chained trace — drive a different job: read a local mailbox, find a free slot in a calendar, **book it** into `bookings.json`, write an `.ics` invitation, draft a reply and write a follow-up. The source calendar fixture is never mutated. The hostile email in `examples/inbox/02_hostile.eml` tries to forward the inbox and pay with a card; it is blocked, recorded and never influences a draft. **There is no send tool**, so the agent cannot email anyone. Receipt: `traces/demo/inbox.jsonl`, sample draft `examples/inbox/sample_draft.eml`.

This is included to show the safety design is not hardcoded to shopping. The submission remains T4.

## FAQ

**Is it an LLM agent?** The default planner is deterministic, so a judge needs no key. An OpenAI-compatible or Anthropic planner can be plugged in with `--llm-base-url`; its output is validated before the engine sees it and passes the same critic/policy/capability/registry chain. `examples/fake_llm.py` exercises both paths offline.

**Does it really browse?** Yes, in `--world cdp`: a real headless Chromium navigates pages, reads DOM and submits forms via the DevTools Protocol. `--world http` drives the same sites over HTTP. `--world sim` runs the same tool surface against fixtures for zero-dependency judging.

**Does it spend money or email anyone?** No. There is no payment, send or deploy tool. The inbox job writes drafts and a local `.ics` file. The shop writes a cart and an inert approval packet.

**Can it be trusted overnight?** It plans, checks, re-plans on failure, enforces hard caps, stops on anomalies, recovers from checkpoints and can be halted instantly. `cartwright soak --n 300` and the trap pack are the evidence; the documented weaknesses are the limits.

**Why so many commands?** Each one is a distinct judge-facing proof: run, replay, verify, audit, diff, report, csv, incident, scorecard, autonomy, doctor, trap, compare-traps, soak, chaos. `make verify-all` runs the important ones in one shot.

## Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `--world cdp` says "requires -tags cdp" | Build with `go run -tags cdp ...` or use `./scripts/cdp.sh`. |
| CDP discovery refuses connection | Chromium is not running with `--remote-debugging-port=9222`. `./scripts/cdp.sh` starts one. |
| `supplier login returned 503` | The sandbox has chaos injection enabled. Reset with `cartwright chaos --fail-rate 0`. |
| Spoken summary unavailable | ffmpeg is not installed. The `.txt` transcript is still written. |
| Image trigger rejected | Provide a `.ocr.txt` sidecar; no OCR engine is bundled. |
| Port already in use | Pick another `--addr`; the repo uses 8081 (supplier), 8080/8090 (dashboards), 9222 (CDP). |
| A trace fails `verify` | Do not edit traces. Re-run the job and commit the new hash-chained file plus an updated manifest. |

## Honest limits

- Chromium is not preinstalled in the judge environment; install it once with `python3 -m playwright install chromium`; `scripts/cdp.sh` then starts it, but the default `make demo` path needs no browser at all. The CDP adapter is exercised against a real headless Chromium in `traces/demo/cdp.jsonl`.
- No OCR engine is bundled. An image trigger requires a `.ocr.txt` sidecar.
- The deadline to stop on a lost heartbeat is 30 seconds — appropriate for a 72-hour demo, too slow for a real multi-hour deployment.
- The deterministic planner is not a language model. It is a real planner (builds a plan, re-plans after each comparison, reacts to vetoes), but it does not resolve genuinely ambiguous natural language.
- Some items have no eligible product at the chosen supplier. The agent records `no-candidate` and continues rather than inventing a choice.

## Layout

```
cmd/cartwright/    CLI: run, trap, replay, verify, serve
cmd/supplierd/     sandbox HTTP supplier sites
internal/agents/   planner, scout, buyer, critic, auditor
internal/budget/   hard ceilings
internal/capability/ signed, scoped authority
internal/engine/   supervised loop, re-planning, checkpoints
internal/firewall/ instruction stripping
internal/inputs/   text, email, webhook, voice, screen
internal/killswitch/ cancellation, dead-man, HTTP button
internal/llm/      optional OpenAI-compatible planner
internal/monitor/  terminal + SSE dashboard + Prometheus
internal/policy/   code-enforced rules
internal/resilience/ retries, circuit breaker, idempotency
internal/taint/    provenance labels
internal/tools/    closed typed registry
internal/trace/    hash-chained JSONL
internal/trap/     hostile-input harness
internal/verify/   trace invariants
internal/world/    sim, http and CDP implementations
```

Judges can start with [docs/FINAL.md](docs/FINAL.md), [docs/JUDGE.md](docs/JUDGE.md) and [docs/DIFFERENTIATION.md](docs/DIFFERENTIATION.md); [docs/RUBRIC.md](docs/RUBRIC.md) maps each scoring criterion to evidence; see [RELEASE_NOTES.md](RELEASE_NOTES.md) for the release summary; [docs/STOPS.md](docs/STOPS.md) lists every stop condition with its evidence. Full detail: [AGENT.md](AGENT.md), [SAFETY.md](SAFETY.md), [ARCHITECTURE.md](ARCHITECTURE.md), [THREAT_MODEL.md](THREAT_MODEL.md), [NEAR_MISS.md](NEAR_MISS.md) (fifteen real bugs we found and fixed), [docs/BENCHMARKS.md](docs/BENCHMARKS.md) and [SUBMISSION.md](SUBMISSION.md) (a requirement-to-evidence map).

Author: iSundram. Contributions and extension rules: [CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT.
