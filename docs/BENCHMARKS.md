# Benchmarks

Measured on the build host (linux/arm64, Go 1.25.4). Reproduce with:

```bash
go test ./tests -run '^$' -bench . -benchtime 1s
```

| Function | Time/op | Allocs/op | Notes |
|---|---:|---:|---|
| `taint.Scrub` on a hostile product description | ~65–210 µs (run-to-run) | 27 | ~10 regex scans over ~170 bytes; runs per product per snapshot |
| `policy.Evaluate` on a `cart_add` | ~2.7–8 µs (run-to-run) | 10 | Integer-cent projections, no allocations from maps |

A full unattended browser run completes in roughly 5 ms in the simulator, ~80 ms through the HTTP sandbox and ~1.3 s through real Chromium (the CDP run includes 16 page loads and form submissions).

Cross-world agreement test (`go test -tags cdp ./tests -run TestAllWorldsAgree`): simulator, HTTP sandbox and real Chromium select the same three products (`fm-oat`, `fm-eggs`, `fm-bread`) for the same basket total (`USD10.26`).

## Why the numbers matter

The safety checks are not the expensive part of the system. A hostile description costs about 0.2 ms to scrub and a policy decision costs about 8 µs. There is no plausible performance excuse to skip them.
