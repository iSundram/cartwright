#!/usr/bin/env python3
"""Cross-check that committed audit artifacts describe the same run."""
import hashlib
import json
from pathlib import Path

root = Path(__file__).resolve().parent.parent
run = root / "traces/demo/run.jsonl"
last = None
for line in run.read_text().splitlines():
    if line.strip():
        last = json.loads(line)
if last is None:
    raise SystemExit("empty run trace")
head = last["hash"]

approval = json.loads((root / "traces/demo/approval.json").read_text())
if approval.get("trace_head") != head:
    raise SystemExit(f"approval packet head {approval.get('trace_head')[:12]} != trace head {head[:12]}")

signed = json.loads((root / "traces/demo/approval.signed.json").read_text())
digest = hashlib.sha256((root / "traces/demo/approval.json").read_bytes()).hexdigest()
if signed.get("packet_hash") != digest:
    raise SystemExit(f"signed receipt hash {signed.get('packet_hash')[:12]} != packet hash {digest[:12]}")

report = (root / "traces/demo/report.html").read_text()
if head[:12] not in report:
    raise SystemExit("HTML report does not mention the committed trace head")
csv_lines = [l for l in (root / "traces/demo/events.csv").read_text().splitlines() if l.strip()]
if not csv_lines[-1].endswith(head):
    raise SystemExit("CSV export does not end with the committed trace head")

print(f"receipt cross-check: approval, signature, report and CSV bound to {head[:12]}")
