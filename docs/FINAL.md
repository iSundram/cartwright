# Final state

Author: iSundram · Commit: `git rev-parse --short HEAD` · Track T4 · MIT

`traces/demo/fresh_clone.txt` records the HEAD at which it was generated — necessarily the parent of the commit that stores it. Its behavioral checks reproduce at the submitted HEAD.

After thirty-six independent review passes, no must-fix items remain. Every finding was either fixed in code with a regression test or recorded as an explicit, documented limitation.

## Verification

```bash
make verify-all          # verify_all: ALL CHECKS PASSED
python3 scripts/check_receipts.py
sha256sum -c traces/MANIFEST.sha256
go run ./cmd/cartwright doctor
go run ./cmd/cartwright autonomy traces/demo/run.jsonl
go run ./cmd/cartwright scorecard
```

- 18/18 unattended steps, 0 human gates, self-stop at a world-observed checkout.
- 136-event hash-chained trace, enforced invariants listed in docs/COUNTS.md, deterministic replay.
- 18 hostile cases × 3 browser worlds, 54 traces, identical outcomes.
- 100/300 simulator runs and 5 Chromium runs with zero failures.
- Four safety bonuses probed live: +4/+4.
- Fresh clone at the submitted commit: `make demo` then `make verify-all` passes without touching committed receipts.

## Judge-facing evidence map

| Question | Command / file |
|---|---|
| Does it act? | `cartwright replay traces/demo/run.jsonl` (13 tool calls, 3 cart writes) |
| Does it stop itself? | `cartwright autonomy traces/demo/run.jsonl`, `docs/STOPS.md` |
| Can a stranger run it? | `docs/JUDGE.md`, `traces/demo/fresh_clone.txt`, `.env.example` |
| Can I watch it? | `demo-live.mp4` (40 s genuine live-monitor screen recording with a mid-run STOP), `demo-run.mp4` (57 s rendered transcript), `demo.mp4` (157 s rendered walkthrough), `cartwright lab` |
| Can I read it? | `cartwright report`, `csv`, `incident`, `explain`, `audit`, `diff` |
| Is it safe? | `cartwright tools`, `policy`, `scorecard`, `SAFETY.md`, `THREAT_MODEL.md`, `docs/safety.properties` |
| What went wrong during development? | `NEAR_MISS.md` (15 real bugs and fixes) |
| How is it scored? | `docs/RUBRIC.md`, `SUBMISSION.md` |

## Known limitations (not hidden)

Deterministic default planner instead of an LLM; synthetic supplier sandbox; rendered-terminal demo videos instead of browser screen recordings; no bundled OCR; 30-second heartbeat default; no clarifying questions on ambiguous input; no real money, mail or personal data.
