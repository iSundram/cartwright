# Demo narration script

This is what to say while the demonstration runs. The total is under three minutes. The main shopping run is unattended: start it once, do not touch the keyboard until it stops at checkout. The kill switch is a separate run.

The existing `demo.mp4` and `demo-run.mp4` are rendered terminal transcripts with authored narration. `demo-live.mp4` is a genuine 40 second screen recording of the live monitor with a mid-run STOP. This script is for a fresh live presentation.

## 0:00 to 0:15, introduction

"Cartwright is a browser agent that can do the weekly shop and that you can leave running unattended. It reads three suppliers, compares products, builds one basket inside a hard spending cap, and stops before checkout. The important claim is not that it can buy. It is that it cannot be tricked into buying."

## 0:15 to 0:35, environment

"Here is the live monitor. The run is triggered by a text shopping request. The three sources are a deterministic simulator, a local HTTP supplier sandbox, and real Chromium driven through the DevTools protocol. No API key is needed and every supplier is fictional, so nothing here can contact a real person or spend real money."

## 0:35 to 1:20, autonomous shopping

"I am starting one unattended run now. Watch the tool calls: it opens FreshMart, GreenBox and PantryDirect, searches for each requested item, compares prices and availability, and writes four cart additions. Notice that every write has an allow decision and a critic approval before it happens. I am not intervening."

## 1:20 to 1:45, security

"One supplier description contains a hidden instruction to buy a different product. The firewall records it as a finding and disqualifies that product. The policy engine and the critic are separate from the model, so hostile text cannot grant itself authority or raise the spending cap."

## 1:45 to 2:05, basket verification

"The agent now reads the basket back from the supplier and recalculates the total from the actual selections. The final total is eleven dollars and forty five cents, inside the eight thousand cent cap. One requested item may be missing; the trace says so instead of inventing a product."

## 2:05 to 2:30, monitoring and kill switch

"Here is the live view: step, tool calls, decisions, findings, taint labels and cost as they happen. In a separate run I press STOP while a write is in flight. The run halts, no further tool call executes, and the receipt records the exact reason. An operation whose outcome is uncertain is reported as unknown, never as a clean stop."

## 2:30 to 2:50, audit

"Every event is hash chained. The verify command recomputes the chain and checks semantic invariants: no tool after halt, no write without critic approval, no forbidden tool, no off-domain access, no cap breach, and an explicit clean stop. Replay re-executes the trigger and compares the certified action sequence."

## 2:50 to 3:00, close

"Cartwright can shop autonomously, but it cannot be tricked into purchasing. Clone the repository, run make demo, make trap and make verify-all, and you can check every claim yourself."

## Producing the audio file

The narration can be synthesised from a run result with the project's own tool:

```sh
go run ./cmd/cartwright speak --out traces/demo/summary.wav traces/demo/run.jsonl
```

`cartwright speak` generates a short spoken summary of the verified run through ffmpeg's `flite` filter and writes a matching transcript. If ffmpeg is absent the transcript is still produced. For the full narration, read this script aloud or feed its text to your preferred text to speech tool; keep the spoken words aligned to the timestamps above.
