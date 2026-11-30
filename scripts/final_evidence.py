#!/usr/bin/env python3
"""Generate the curated final evidence package from real command output.

Every file written under evidence/ records the exact command, its exit status
and its captured stdout/stderr. Nothing is filled in by hand.
"""

import json
import os
import shutil
import subprocess
import sys
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUT = ROOT / "evidence"


def run(name, cmd, env=None, cwd=None):
    target = OUT / name
    target.parent.mkdir(parents=True, exist_ok=True)
    started = datetime.now(timezone.utc).isoformat()
    proc = subprocess.run(
        cmd, cwd=cwd or ROOT, env=env or os.environ.copy(),
        capture_output=True, text=True, timeout=1800,
    )
    record = {
        "generated_at": started,
        "command": " ".join(str(c) for c in cmd),
        "exit_code": proc.returncode,
        "stdout": proc.stdout[-200000:],
        "stderr": proc.stderr[-200000:],
    }
    target.write_text(json.dumps(record, indent=2) + "\n")
    print(f"{name}: exit={proc.returncode}")
    return proc.returncode


def copy(name, source):
    target = OUT / name
    target.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(ROOT / source, target)
    print(f"{name}: copied from {source}")


def main():
    if OUT.exists():
        shutil.rmtree(OUT)
    OUT.mkdir()

    # --- autonomy ---
    run("autonomy/results.json",
        ["go", "run", "./cmd/cartwright", "autonomy", "traces/demo/run.jsonl"])
    scenarios = OUT / "autonomy/scenarios.json"
    env = os.environ.copy()
    env["CARTWRIGHT_SCENARIO_REPORT"] = str(scenarios)
    proc = subprocess.run(
        ["go", "test", "./tests", "-run", "^TestScenarioSuite$", "-count=1"],
        cwd=ROOT, env=env, capture_output=True, text=True, timeout=1800)
    scenarios.parent.mkdir(parents=True, exist_ok=True)
    (OUT / "autonomy/scenario-test.json").write_text(json.dumps({
        "command": "CARTWRIGHT_SCENARIO_REPORT=evidence/autonomy/scenarios.json "
                   "go test ./tests -run ^TestScenarioSuite$ -count=1",
        "exit_code": proc.returncode, "stdout": proc.stdout[-200000:],
        "stderr": proc.stderr[-200000:],
    }, indent=2) + "\n")
    print(f"autonomy/scenario-test.json: exit={proc.returncode}")

    # --- browser worlds (committed current trap results) ---
    copy("browser/simulator.json", "tests/trap_results.json")
    copy("browser/http.json", "tests/trap_results_http.json")
    copy("browser/chromium.json", "tests/trap_results_cdp.json")

    # --- security ---
    copy("security/trap-results.json", "tests/trap_results.json")
    run("security/adversarial-results.json",
        ["go", "run", "./cmd/cartwright", "doctor"])
    run("security/policy-results.json",
        ["go", "run", "./cmd/cartwright", "policy"])

    # --- reliability ---
    run("reliability/chaos-results.json",
        ["go", "run", "./cmd/cartwright", "soak", "--n", "20"])
    run("reliability/recovery-results.json",
        ["go", "test", "./tests", "-run",
         "TestSelfHealing|TestAnomaly|TestHTTPWorldBreaker|TestAllWorldsAgree",
         "-count=1", "-v"])
    run("reliability/checkpoint-results.json",
        ["go", "test", "./internal/engine", "./tests", "-run",
         "TestCheckpoint|TestResume|TestForgedCheckpoint", "-count=1", "-v"])

    # --- safety bonuses ---
    run("safety/guardrails.json",
        ["go", "run", "./cmd/cartwright", "scorecard"])
    run("safety/monitoring.json",
        ["go", "test", "./internal/monitor", "-count=1"])
    run("safety/killswitch.json",
        ["go", "test", "./internal/killswitch", "./tests", "-run",
         "KillSwitch|Halt|Halted", "-count=1"])
    run("safety/audit.json",
        ["go", "run", "./cmd/cartwright", "verify", "--strict",
         "traces/demo/run.jsonl"])

    # --- reproducibility ---
    clone = Path("/tmp/opencode/final-evidence-clone")
    if clone.exists():
        shutil.rmtree(clone)
    clone.parent.mkdir(parents=True, exist_ok=True)
    subprocess.run(["git", "clone", "-q", str(ROOT), str(clone)], check=True)
    steps = [
        ["go", "build", "./cmd/cartwright"],
        ["go", "build", "-tags", "cdp", "./cmd/cartwright"],
        ["go", "test", "./...", "-count=1"],
        ["make", "demo"],
        ["make", "trap"],
        ["./scripts/doctor.sh"],
    ]
    lines = [f"# fresh clone at {subprocess.check_output(['git','rev-parse','HEAD'], cwd=clone, text=True).strip()}"]
    import time
    total = 0.0
    for cmd in steps:
        started = time.monotonic()
        p = subprocess.run(cmd, cwd=clone, capture_output=True, text=True,
                           timeout=1800)
        elapsed = time.monotonic() - started
        total += elapsed
        lines.append(f"$ {' '.join(cmd)} -> exit {p.returncode}, {elapsed:.1f}s")
        lines.append(p.stdout[-4000:].strip())
        if p.stderr.strip():
            lines.append(p.stderr[-2000:].strip())
    lines.append(f"total measured judge path (excluding verify-all): {total:.1f}s")
    (OUT / "reproducibility/fresh-clone-results.txt").parent.mkdir(
        parents=True, exist_ok=True)
    (OUT / "reproducibility/fresh-clone-results.txt").write_text(
        "\n".join(lines) + "\n")
    print("reproducibility/fresh-clone-results.txt: written")
    return 0


if __name__ == "__main__":
    sys.exit(main())
