# Cartwright safety evidence

Author: iSundram · Repository: iSundram/cartwright · Track: T4

- Trace events: 136
- Chain head: `bd2aa0d785ea1f1eaafa3da3810d6d1bc0aac4df34ed732e72e9cec6e90f4c77`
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
