#!/usr/bin/env python3
"""Validate committed trace events with no third-party Python packages.

The authoritative schema is docs/trace_schema.json; this checker enforces the
same structural rules so CI does not need jsonschema installed.
"""
import json
import re
from pathlib import Path

root = Path(__file__).resolve().parent.parent
schema = json.loads((root / "docs/trace_schema.json").read_text())
required = schema["required"]
types = set(schema["properties"]["type"]["enum"])
hex_re = re.compile(r"^(|[0-9a-f]{64})$")
decision_types = {"allowed", "requires_approval", "rule", "reasons"}

count = 0
for path in sorted(root.rglob("*.jsonl")):
    if "traces" not in path.parts:
        continue
    for n, line in enumerate(path.read_text().splitlines(), 1):
        if not line.strip():
            continue
        e = json.loads(line)
        for key in required:
            if key not in e:
                raise SystemExit(f"{path}:{n}: missing {key}")
        if not isinstance(e["seq"], int) or e["seq"] < 1:
            raise SystemExit(f"{path}:{n}: bad seq")
        if e["type"] not in types:
            raise SystemExit(f"{path}:{n}: unknown event type {e['type']}")
        for key in ("prev", "hash"):
            if not hex_re.match(e[key]):
                raise SystemExit(f"{path}:{n}: bad {key}")
        if "hash" in e and not re.match(r"^[0-9a-f]{64}$", e["hash"]):
            raise SystemExit(f"{path}:{n}: bad hash")
        if e.get("decision") is not None:
            extra = set(e["decision"]) - decision_types
            if extra or "allowed" not in e["decision"] or "rule" not in e["decision"]:
                raise SystemExit(f"{path}:{n}: bad decision object")
        count += 1
print(f"trace schema: {count} events valid (stdlib checker)")
