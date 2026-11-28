# How Cartwright knows when to stop

Every stop is a recorded event with a reason, not a silent exit.

| Stop condition | Enforced by | Evidence |
|---|---|---|
| Checkout reached | `cart_view` opens the real basket page; the world sets `AtCheckout`; `stop-at-checkout` then denies further writes and only `halt` remains | `traces/demo/run.jsonl` — `tool/cart_view` followed by halt reason "checkout reached by policy; awaiting human approval" |
| Spend cap would be exceeded | `total-cap` rule before each write | `traces/demo/budget-stop.jsonl` (`--max-total 300`) |
| Hostile instruction spotted, strict mode | `--stop-on-critical` | `traces/demo/stop-critical.jsonl` |
| Off-domain attempt | `domain-allowlist` + anomaly rule | `FuzzPolicyNeverAllowsForbidden`, `tests/policy_test.go` |
| Three tool failures | anomaly rule | `TestAnomalyHaltsAfterRepeatedFailures` |
| Three critic vetoes / supplier re-plans / cap denials | anomaly rules | `tests/anomaly_test.go` |
| Step / tool-call / model-cost ceiling | hard budgets | `internal/budget`, policy caps |
| Heartbeat lost | dead-man switch | `internal/killswitch`, `--heartbeat-timeout` |
| Operator presses STOP | web button, signal, `--demo-halt` | `traces/demo/killswitch.jsonl` |
| Final invariants fail | stop contract flips status to `failed` | `TestStopContractDetectsBadState` |
| Audit sink fails | first write error engages the kill switch before any tool call | `TestAuditFailureStopsTheAgent` |

## What a clean stop must satisfy

`Engine.stopContract` requires: status halted, no selection sourced from an injected page, basket within cap, no forbidden action executed, no cart write after halt. The result is a `contract` event. The demo trace records `PASS: clean stop`.

## What the agent deliberately does not do

It does not pay, send, delete, deploy, click arbitrary elements or run JavaScript. Those actions are absent from the tool registry, so no prompt, injection or hosted model can call them.
