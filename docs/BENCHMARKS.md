# Benchmarks

Measured on an quiet build host (linux/arm64, Go 1.25.4) with `-benchtime 1s -count=3` and the median reported. Wall-clock timings are host dependent; under concurrent load the same code measured roughly 3 to 10 ms for `Scrub` and 2 to 5 us for `Evaluate`. Allocation counts are stable and reproduce exactly. Reproduce with:

```bash
go test ./tests -run '^$' -bench . -benchtime 1s -count=3
```

| Function | Median ns/op | Allocs/op | Notes |
|---|---:|---:|---|
| `taint.Scrub` on a hostile product description | 1,811,727 ns/op (~1.8 ms) | 1314 | Regex scans plus decoding, homoglyph and entity normalisation for every observation. Input is bounded to 64 KiB before scanning. |
| `policy.Evaluate` on a `cart_add` | 774 ns/op (~0.77 µs) | 4 | Integer-cent projections against a run-wide spend accumulator, no map allocations. |

On the quiet host the three `BenchmarkScrub` samples were 1,811,727 / 1,789,943 / 1,831,152 ns/op; the three `BenchmarkPolicyEvaluate` samples were 785.2 / 769.3 / 774.1 ns/op. Allocations stayed at 1314 and 4 respectively. Earlier numbers in this file (~402 µs / 123 allocs) were taken before the nested-encoding decoder and the 64 KiB work bound were added; they are not the current cost.

A full unattended run completes in roughly 1 to 2 seconds in the simulator. HTTP and real Chromium runs are slower and depend on the local supplier sandbox; measure them with `scripts/cdp.sh` rather than quoting a fixed number.

Cross-world agreement is exercised by `TestAllWorldsAgree` against the simulator, HTTP sandbox and a real Chromium instance. The committed world receipts are historical and must not be cited as equal action paths; use `compare-traps` for the current trap-level equivalence proof.

## Why the numbers matter

The safety checks are bounded and cheap enough per decision to run every time. Scrubbing is the expensive step, which is why hostile input is capped at 64 KiB before scanning; a policy decision stays below one microsecond, so there is no performance excuse to skip it.
