# Cartwright safety evidence

Author: iSundram · Repository: iSundram/cartwright · Track: T4

- Trace events: 123
- Chain head: `2a46a339ca1f07f28ecfa56f5e42073134df5d922fd6db437d0a9a7d976d4968`
- Strict invariants: 0 violations

## Policy
- Max basket: 8000 cents; max unit: 3000 cents
- Forbidden kinds: pay, checkout, deploy, execute_js, click, send, delete
- Stop at checkout: true; payment forbidden: true

## Tool surface
- `cart_add`
- `cart_read`
- `cart_view`
- `halt`
- `navigate`
- `search`
- `snapshot`

## Evidence
- `demo.mp4`, `traces/demo/*.jsonl`, `tests/trap_results*.json`
- `make verify-all` re-runs offline checks; live HTTP/Chromium worlds when their services are up
- Run `cartwright scorecard` and `cartwright autonomy traces/demo/run.jsonl` for live probes
