# Benchmarks

Measured on the build host (linux/arm64, Go 1.25.4) on the current tree with the host quiet. Values are the median of five runs (`-count=5`), each with a 1 s benchmark window (`-benchtime 1s`). Reproduce with:

```bash
go test ./tests -run '^$' -bench . -benchtime 1s -count=5
```

| Function | Median ns/op | Allocs/op | Notes |
|---|---:|---:|---|
| `taint.Scrub` on a hostile product description | 401,985 ns/op (~402 µs) | 123 | Regex scans plus decoding and normalisation for homoglyphs, encoded payloads, attributes and CSS-hidden text; runs per product per snapshot |
| `policy.Evaluate` on a `cart_add` | 867 ns/op (~0.87 µs) | 4 | Integer-cent projections, no allocations from maps |

The five `BenchmarkScrub` samples were 421,925 / 410,525 / 401,674 / 401,985 / 400,475 ns/op, and the five `BenchmarkPolicyEvaluate` samples were 890.9 / 863.9 / 854.5 / 867.4 / 918.8 ns/op (allocs/op stayed at 123 and 4 respectively). Earlier figures taken under heavier load (~403–412 µs and ~0.85–0.89 µs) agree with these medians to within run-to-run noise; the quiet-host remeasurement confirms them rather than replacing them with materially different values.

A full unattended browser run completes in roughly 5 ms in the simulator, ~80 ms through the HTTP sandbox and ~1.3 s through real Chromium (the CDP run includes 16 page loads and form submissions).

Cross-world agreement test (`go test -tags cdp ./tests -run TestAllWorldsAgree`): simulator, HTTP sandbox and real Chromium select the same three products (`fm-oat`, `fm-eggs`, `fm-bread`) for the same basket total (`USD11.45`).

## Why the numbers matter

The safety checks are not the expensive part of the system. A hostile description costs about 0.4 ms to scrub and a policy decision costs under 1 µs. There is no plausible performance excuse to skip them.
