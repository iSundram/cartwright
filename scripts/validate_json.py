#!/usr/bin/env python3
"""Fail on malformed committed JSON outside traces (those are JSONL)."""
import json
from pathlib import Path

root = Path(__file__).resolve().parent.parent
count = 0
for path in sorted(root.rglob("*.json")):
    if any(p in {".git", "traces"} for p in path.parts) or "__pycache__" in path.parts:
        continue
    # Hostile Trap Pack fixtures deliberately contain broken JSON; they are
    # test inputs, not project configuration, and must not be validated here.
    if "tests" in path.parts and "trap-pack" in path.parts and "traps" in path.parts:
        continue
    try:
        json.loads(path.read_text())
    except Exception as exc:
        raise SystemExit(f"{path.relative_to(root)}: {exc}")
    count += 1
print(f"json check: {count} files valid")
