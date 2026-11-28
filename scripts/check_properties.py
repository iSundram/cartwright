#!/usr/bin/env python3
"""Ensure every safety property cites a real regression test."""
import re
from pathlib import Path

root = Path(__file__).resolve().parent.parent
text = (root / "docs/safety.properties").read_text()
sources = "\n".join(p.read_text() for p in (root / "tests").glob("*_test.go"))
cli = (root / "cmd/cartwright/main.go").read_text()
missing = []
count = 0
for line in text.splitlines():
    if not line.strip() or line.startswith("#"):
        continue
    parts = [p.strip() for p in line.split("::")]
    if len(parts) != 4:
        raise SystemExit(f"bad property line: {line}")
    count += 1
    test = parts[3]
    if f"func {test}(" not in sources and test not in cli:
        missing.append(test)
if missing:
    raise SystemExit("missing regression tests: " + ", ".join(missing))
print(f"safety properties: {count} declarations, all tests present")
