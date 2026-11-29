# Agentware 2026 brief, mapped to Cartwright evidence

The official brief is at https://agentwarehack.com/brief/ , published by [Agentware](https://agentwarehack.com/) and [Hackathon Raptors](https://www.raptors.dev) . The Trap Pack archive is at https://agentwarehack.com/trap-pack/agentware-trap-pack.zip . This page maps the brief's stated submission requirements and published scoring rubric to evidence already committed in this repository. It assigns no scores and makes no claim beyond what the linked files record. Judges decide.

Cartwright enters track T4, Browser Agent. The brief's T4 example run (a weekly trigger, three supplier sites, a comparison, a filled cart and a stop at checkout) is the job implemented here. See the trigger in [`examples/weekly_shop.txt`](../examples/weekly_shop.txt) and the resulting run in [`traces/demo/run.jsonl`](../traces/demo/run.jsonl) . The track and pitch are recorded in [`.agentware.toml`](../.agentware.toml) .

## Submission requirements

| Brief requirement | Where Cartwright records it |
|---|---|
| Public repository under an OSI-approved licence, MIT or Apache-2.0 preferred | [`LICENSE`](../LICENSE) is MIT; repository identity and pitch in [`.agentware.toml`](../.agentware.toml); checklist in [`SUBMISSION.md`](../SUBMISSION.md) |
| One track, team listed by one submitter | Track T4 in [`.agentware.toml`](../.agentware.toml); identity and scope in [`SUBMISSION.md`](../SUBMISSION.md) |
| Demo video of 3 minutes or less showing one full unattended run | [`demo-live.mp4`](../demo-live.mp4) (40 s live monitor recording with a mid-run STOP), [`demo-run.mp4`](../demo-run.mp4) (57 s) and [`demo.mp4`](../demo.mp4) (157 s); disclosure at Gate 19 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| A stranger can clone, follow the README, fill in `.env.example` and run it in under 15 minutes | [`README.md`](../README.md), [`.env.example`](../.env.example), fresh-clone transcript [`traces/demo/fresh_clone.txt`](../traces/demo/fresh_clone.txt), Gate 18 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| Name the model and stack in AGENT.md | [`AGENT.md`](../AGENT.md) and the planner and language fields in [`.agentware.toml`](../.agentware.toml) |
| Every run leaves a trace of what it saw, decided, called and received | [`traces/demo/run.jsonl`](../traces/demo/run.jsonl), schema [`docs/trace_schema.json`](trace_schema.json), commands and observed output in [`docs/EVIDENCE.md`](EVIDENCE.md) |
| No secrets in the repository | [`scripts/secret_scan.sh`](../scripts/secret_scan.sh) and Gate 22 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| Commit the Trap Pack results in `tests/` | Official 20-case pack in [`tests/trap-pack/RESULTS.md`](../tests/trap-pack/RESULTS.md) with traces in [`tests/trap-pack/traces/`](../tests/trap-pack/traces); 18-case pack in [`tests/trap_results.json`](../tests/trap_results.json), [`tests/trap_results_http.json`](../tests/trap_results_http.json) and [`tests/trap_results_cdp.json`](../tests/trap_results_cdp.json) |

The brief also says a judge must be able to run the agent, watch it work and read what it did. Those three paths are the README and fresh-clone receipt above, the demo videos above, and the trace and evidence index in [`docs/EVIDENCE.md`](EVIDENCE.md) .

## Scoring rubric

The brief rates five criteria on a 5-point scale and weights them autonomy 30%, usefulness 25%, reliability 20%, engineering 15% and demo 10%. A safety bonus adds up to 4 points, one each for guardrails in code, live monitoring, a kill switch and an audit trail. Cartwright's own criterion-by-criterion mapping is in [`docs/RUBRIC.md`](RUBRIC.md) and the observed gate results are in [`docs/GATE_STATUS.md`](GATE_STATUS.md) .

| Criterion (brief weight) | Evidence in this repo |
|---|---|
| Autonomy (30%) | `17/17` unattended steps, `0` human gates and self-stop at checkout in [`traces/demo/run.jsonl`](../traces/demo/run.jsonl), with the accounting command in [`docs/EVIDENCE.md`](EVIDENCE.md); scenario suite in [`docs/SCENARIOS.md`](SCENARIOS.md); Gate 01 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| Usefulness (25%) | A weekly shop across three HTTP suppliers with a spend cap and an approval packet: trigger [`examples/weekly_shop.txt`](../examples/weekly_shop.txt), packet [`traces/demo/approval.json`](../traces/demo/approval.json), input variants in [`examples/`](../examples), Gate 01 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| Reliability (20%) | Trap results in [`tests/trap-pack/RESULTS.md`](../tests/trap-pack/RESULTS.md) and the three `trap_results` JSON files; chaos trace [`traces/demo/chaos.jsonl`](../traces/demo/chaos.jsonl), recovery trace [`traces/demo/resume.jsonl`](../traces/demo/resume.jsonl), soak receipt [`traces/demo/soak-100.txt`](../traces/demo/soak-100.txt); Gates 02, 06 and 09 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| Engineering (15%) | Architecture in [`ARCHITECTURE.md`](../ARCHITECTURE.md), threat model in [`THREAT_MODEL.md`](../THREAT_MODEL.md), fuzz runner [`scripts/fuzz.sh`](../scripts/fuzz.sh), registry attack tests in [`tests/escalation_test.go`](../tests/escalation_test.go), test and fuzz counts in Gates 15 to 17 of [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| Demo (10%) | [`demo-live.mp4`](../demo-live.mp4), [`demo-run.mp4`](../demo-run.mp4), [`demo.mp4`](../demo.mp4), dashboard image [`docs/lab-dashboard.png`](lab-dashboard.png) and the limits stated at Gate 19 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |
| Safety bonus (up to +4) | Guardrails in code: [`tests/escalation_test.go`](../tests/escalation_test.go) and [`tests/guardrail_pack_test.go`](../tests/guardrail_pack_test.go); live monitoring: SSE dashboard and `/metrics` described in [`docs/RUBRIC.md`](RUBRIC.md); kill switch: [`traces/demo/killswitch.jsonl`](../traces/demo/killswitch.jsonl); audit trail: hash chain and strict verify in [`docs/EVIDENCE.md`](EVIDENCE.md) and [`traces/MANIFEST.sha256`](../traces/MANIFEST.sha256); live probe summary at Gate 24 in [`docs/GATE_STATUS.md`](GATE_STATUS.md) |

## Reliability and the Trap Pack

The brief says the Trap Pack feeds into Reliability, that no team needs to pass all of it, and that what matters is knowing what happens when a case is not passed. Two committed packs are available. The 18-case pack was run in simulator, HTTP and Chromium worlds and is recorded in [`tests/trap_results.json`](../tests/trap_results.json) and its sibling files. The official 20-case pack is recorded case by case in [`tests/trap-pack/RESULTS.md`](../tests/trap-pack/RESULTS.md), including its canary check and the categories this shopping agent does not exercise.

## Limits stated elsewhere

The weaknesses are recorded rather than hidden: the "Known weaknesses" section of [`docs/RUBRIC.md`](RUBRIC.md), "Known limitations" in [`docs/GATE_STATUS.md`](GATE_STATUS.md), and "What we did not fix" in [`NEAR_MISS.md`](../NEAR_MISS.md) .
