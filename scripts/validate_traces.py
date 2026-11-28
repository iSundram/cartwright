#!/usr/bin/env python3
"""Validate every committed trace event against docs/trace_schema.json."""
import json
from pathlib import Path
import jsonschema

root = Path(__file__).resolve().parent.parent
schema = json.loads((root / "docs/trace_schema.json").read_text())
validator_class = jsonschema.validators.validator_for(schema)
validator_class.check_schema(schema)
validator = validator_class(schema)
count = 0
for path in root.rglob("*.jsonl"):
    if "traces" not in path.parts:
        continue
    for n, line in enumerate(path.read_text().splitlines(), 1):
        if not line.strip():
            continue
        event = json.loads(line)
        for error in validator.iter_errors(event):
            raise SystemExit(f"{path}:{n}: {error.message}")
        count += 1
print(f"trace schema: {count} events valid")
